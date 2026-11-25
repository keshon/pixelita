# Go API

Import `github.com/keshon/pixelita`. The root package is the supported Go entry
point. Use `github.com/keshon/pixelita/result` for named report fields and status
values. Build with `CGO_ENABLED=0`. The API does not run external processes.

## In-memory conversion

```go
output, err := pixelita.Transform(ctx, source, pixelita.TransformOptions{
    MaxInputPixels: 2_000_000,
    MaxSide:        1600,
})
```

`source` is an encoded JPEG or static PNG. The caller owns the input and must keep
it unchanged during the call. The result owns its WebP bytes. Transform does not
read or write files. GIF, AVIF and WebP input are unsupported.

Zero options select lossy WebP at quality 90, original dimensions and a maximum
of 64 million decoded pixels. `Lossless` selects lossless encoding and requires
zero `Quality`. An explicit lossy quality is in the range 1–100. `MaxSide` caps
the longest oriented side, preserves aspect ratio and never enlarges the input.
Callers set their own input byte limit and concurrency budget. The pixel limit
is applied before decoding. Cancellation is checked before work and between
stages. An active codec call runs to completion.

JPEG EXIF orientation is applied to pixels. Transparency is retained. Animation
and unsupported PNG color signaling are rejected. Embedded ICC profiles require
explicit `ConvertToSRGB`. It supports RGB matrix/TRC profiles. Metadata is not
copied into the output. Lossless encoding applies to the prepared pixels after
orientation, color conversion and optional resizing.

Output includes final dimensions, PSNR, alpha-aware PSNR and SSIM. Fidelity is
measured against the prepared reference. Perfect PSNR is positive infinity.
Transform returns the encoded result regardless of size gain. The application
sets any acceptance thresholds. Output bytes can change as the encoder evolves.
Version the transformation profile when using output as a cache.

Use `errors.Is` with `ErrInvalidOptions`, `ErrInvalidImage`,
`ErrUnsupportedImage`, `ErrImageTooLarge`, `ErrUnsupportedRender`,
`ErrTransform` and the standard context errors. Error text is diagnostic.

## Files and batches

- `Inspect` reads file metadata and optionally measures candidates.
- `Compare` compares two files. It resamples differing dimensions unless
  `StrictSize` is set.
- `Optimize` plans and verifies batches. Preview is the default. Set `Apply`
  to write. Source replacement and deletion require separate flags. Review item
  outcomes even when the operation itself returns a nil error.
- `Capabilities` describes file strategies. Its result is a snapshot.

The batch report uses schema 2. Read typed status and accounting fields for
decisions. Strategy-specific metrics remain extensible. File callers own
filesystem confinement, authorization, and publication into their workspace.
