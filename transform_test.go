package pixelita_test

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/color"
	"image/png"
	"testing"

	"github.com/keshon/pixelita"
	"golang.org/x/image/webp"
)

func TestTransformPublicContract(t *testing.T) {
	source := image.NewNRGBA(image.Rect(0, 0, 40, 20))
	for y := range 20 {
		for x := range 20 {
			source.SetNRGBA(x, y, color.NRGBA{R: 192, G: 48, B: 112, A: 128})
		}
	}
	var input bytes.Buffer
	if err := png.Encode(&input, source); err != nil {
		t.Fatal(err)
	}
	before := bytes.Clone(input.Bytes())
	out, err := pixelita.Transform(t.Context(), input.Bytes(), pixelita.TransformOptions{MaxSide: 20, Lossless: true})
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := webp.Decode(bytes.NewReader(out.WebP))
	if err != nil {
		t.Fatal(err)
	}
	_, _, _, alpha := decoded.At(0, 0).RGBA()
	_, _, _, transparent := decoded.At(19, 0).RGBA()
	if out.Width != 20 || out.Height != 10 || decoded.Bounds().Size() != image.Pt(20, 10) ||
		alpha != 128*257 || transparent != 0 || out.SSIM != 1 || !bytes.Equal(before, input.Bytes()) {
		t.Fatalf("unexpected transform: %dx%d, alpha %d/%d, SSIM %f", out.Width, out.Height, alpha, transparent, out.SSIM)
	}
}

func TestTransformErrors(t *testing.T) {
	var input bytes.Buffer
	if err := png.Encode(&input, image.NewNRGBA(image.Rect(0, 0, 20, 10))); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name    string
		source  []byte
		options pixelita.TransformOptions
		want    error
	}{
		{"bad options", input.Bytes(), pixelita.TransformOptions{Quality: 101}, pixelita.ErrInvalidOptions},
		{"too many pixels", input.Bytes(), pixelita.TransformOptions{MaxInputPixels: 100}, pixelita.ErrImageTooLarge},
		{"truncated PNG", input.Bytes()[:24], pixelita.TransformOptions{}, pixelita.ErrInvalidImage},
		{"GIF", []byte("GIF89a"), pixelita.TransformOptions{}, pixelita.ErrUnsupportedImage},
	} {
		t.Run(test.name, func(t *testing.T) {
			_, err := pixelita.Transform(t.Context(), test.source, test.options)
			if !errors.Is(err, test.want) {
				t.Fatalf("want %v, got %v", test.want, err)
			}
		})
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err := pixelita.Transform(ctx, input.Bytes(), pixelita.TransformOptions{})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("want cancellation, got %v", err)
	}
}
