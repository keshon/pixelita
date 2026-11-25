package pixelita

import (
	"context"
	"errors"
	"fmt"
	"image"
	"net/http"
	"slices"

	"github.com/keshon/pixelita/internal/imgio"
	"github.com/keshon/pixelita/internal/ops"
	"github.com/keshon/pixelita/internal/resize"
)

var (
	ErrInvalidOptions    = errors.New("invalid transform options")
	ErrImageTooLarge     = errors.New("image exceeds decode pixel limit")
	ErrInvalidImage      = errors.New("invalid image")
	ErrUnsupportedImage  = errors.New("unsupported image")
	ErrUnsupportedRender = errors.New("unsupported rendering metadata")
	ErrTransform         = errors.New("image transform failed")
)

// TransformOptions describes one WebP output. Zero quality selects 90.
// Zero MaxSide keeps the original dimensions; positive values never upscale.
// Zero MaxInputPixels selects 64 million pixels. Lossless requires zero Quality.
type TransformOptions struct {
	Quality        int
	MaxSide        int
	MaxInputPixels int
	ConvertToSRGB  bool
	Lossless       bool
}

// TransformedImage owns the encoded bytes. Fidelity compares the result with
// the oriented, colour-normalized and optionally resampled reference.
type TransformedImage struct {
	WebP                  []byte
	Width, Height         int
	PSNR, AlphaPSNR, SSIM float64
}

// Transform converts a single JPEG or PNG to WebP. It applies JPEG orientation,
// retains alpha and refuses rendering metadata it cannot represent. An animated
// PNG is rejected. Cancellation is checked between stages; the codec itself
// runs to completion. The caller retains ownership of source.
func Transform(ctx context.Context, source []byte, options TransformOptions) (TransformedImage, error) {
	if err := ctx.Err(); err != nil {
		return TransformedImage{}, err
	}
	if options.Quality < 0 || options.Quality > 100 || options.MaxSide < 0 || options.MaxInputPixels < 0 || options.MaxInputPixels > imgio.MaxDecodePixels || (options.Lossless && options.Quality != 0) {
		return TransformedImage{}, ErrInvalidOptions
	}
	switch http.DetectContentType(source) {
	case "image/jpeg", "image/png":
	default:
		return TransformedImage{}, ErrUnsupportedImage
	}
	pixelLimit := options.MaxInputPixels
	if pixelLimit == 0 {
		pixelLimit = imgio.MaxDecodePixels
	}
	img, _, err := imgio.DecodeLimit(source, pixelLimit)
	if errors.Is(err, imgio.ErrPixelLimit) {
		return TransformedImage{}, fmt.Errorf("%w: %d pixels", ErrImageTooLarge, pixelLimit)
	}
	if err != nil {
		return TransformedImage{}, fmt.Errorf("%w: %v", ErrInvalidImage, err)
	}
	img, err = prepareReference(img, source, options)
	if err != nil {
		return TransformedImage{}, err
	}
	if err = ctx.Err(); err != nil {
		return TransformedImage{}, err
	}

	encoding := ops.DefaultWebP()
	if options.Quality > 0 {
		encoding.Quality = options.Quality
	}
	if options.Lossless {
		encoding.Mode = "lossless"
	}
	codec, err := encoding.EncoderOptions()
	if err != nil {
		return TransformedImage{}, fmt.Errorf("%w: %v", ErrInvalidOptions, err)
	}
	candidate, err := ops.EvaluateWebPCandidate(img, int64(len(source)), codec, ops.CandidatePolicy{})
	if cancelErr := ctx.Err(); cancelErr != nil {
		return TransformedImage{}, cancelErr
	}
	if err != nil {
		return TransformedImage{}, fmt.Errorf("%w: %v", ErrTransform, err)
	}
	bounds := img.Bounds()
	return TransformedImage{
		WebP: candidate.Encoded, Width: bounds.Dx(), Height: bounds.Dy(),
		PSNR: candidate.Candidate.PSNR, AlphaPSNR: candidate.Candidate.PSNRAlpha,
		SSIM: candidate.Candidate.SSIM,
	}, nil
}

func prepareReference(img image.Image, source []byte, options TransformOptions) (image.Image, error) {
	profile := "preserve"
	if options.ConvertToSRGB {
		profile = "srgb"
	}
	img, metadata, conversion, err := imgio.NormalizeColorProfile(img, source, profile)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrUnsupportedRender, err)
	}
	err = imgio.ReencodeRestriction(metadata)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrUnsupportedRender, err)
	}

	header, err := imgio.ReadHeader(metadata)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidImage, err)
	}
	if header.Format == "png" && unsupportedPNGColor(header.Chunks, conversion != nil) {
		return nil, fmt.Errorf("%w: PNG color signaling", ErrUnsupportedRender)
	}

	bounds := img.Bounds()
	if options.MaxSide > 0 && max(bounds.Dx(), bounds.Dy()) > options.MaxSide {
		width, height := resize.Fit(bounds.Dx(), bounds.Dy(), options.MaxSide, options.MaxSide, "inside")
		img = resize.Resize(imgio.ToNRGBA(img), width, height, resize.CatmullRom)
	}
	return img, nil
}

func unsupportedPNGColor(chunks []string, normalized bool) bool {
	if slices.Contains(chunks, "cICP") {
		return true
	}
	hasSRGB := normalized || slices.Contains(chunks, "sRGB")
	return !hasSRGB && (slices.Contains(chunks, "gAMA") || slices.Contains(chunks, "cHRM"))
}
