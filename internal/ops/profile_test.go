package ops

import (
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"hash/crc32"
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"testing"

	"github.com/keshon/pixelita/internal/imgio"
)

func taggedPNG(t *testing.T) (string, []byte) {
	t.Helper()
	profile := make([]byte, 204)
	profile[8] = 4
	copy(profile[12:], "mntrRGB XYZ ")
	copy(profile[36:], "acsp")
	putFixed := func(dst []byte, v float64) { binary.BigEndian.PutUint32(dst, uint32(int32(math.Round(v*65536)))) }
	for i, v := range []float64{.9642, 1, .8249} {
		putFixed(profile[68+4*i:], v)
	}
	binary.BigEndian.PutUint32(profile[128:], 6)
	matrix := [3][3]float64{{.6097559, .2052401, .149224}, {.3111242, .625656, .0632197}, {.0194811, .0608902, .7448387}}
	for i, name := range []string{"rXYZ", "gXYZ", "bXYZ", "rTRC", "gTRC", "bTRC"} {
		for len(profile)%4 != 0 {
			profile = append(profile, 0)
		}
		tag := make([]byte, 20)
		if i < 3 {
			copy(tag, "XYZ ")
			for row := range 3 {
				putFixed(tag[8+row*4:], matrix[row][i])
			}
		} else {
			tag = tag[:14]
			copy(tag, "curv")
			binary.BigEndian.PutUint32(tag[8:], 1)
			binary.BigEndian.PutUint16(tag[12:], 563)
		}
		entry := profile[132+i*12:]
		copy(entry, name)
		binary.BigEndian.PutUint32(entry[4:], uint32(len(profile)))
		binary.BigEndian.PutUint32(entry[8:], uint32(len(tag)))
		profile = append(profile, tag...)
	}
	binary.BigEndian.PutUint32(profile, uint32(len(profile)))
	img := image.NewNRGBA(image.Rect(0, 0, 64, 64))
	for y := range 64 {
		for x := range 64 {
			img.SetNRGBA(x, y, color.NRGBA{uint8(60 + x/16*40), uint8(60 + y/16*40), 100, 255})
		}
	}
	var encoded, compressed bytes.Buffer
	enc := png.Encoder{CompressionLevel: png.NoCompression}
	if err := enc.Encode(&encoded, img); err != nil {
		t.Fatal(err)
	}
	z := zlib.NewWriter(&compressed)
	z.Write(profile)
	z.Close()
	payload := append([]byte("test\x00\x00"), compressed.Bytes()...)
	chunk := make([]byte, len(payload)+12)
	binary.BigEndian.PutUint32(chunk, uint32(len(payload)))
	copy(chunk[4:], "iCCP")
	copy(chunk[8:], payload)
	binary.BigEndian.PutUint32(chunk[len(chunk)-4:], crc32.ChecksumIEEE(chunk[4:len(chunk)-4]))
	raw := append([]byte(nil), encoded.Bytes()[:33]...)
	raw = append(raw, chunk...)
	raw = append(raw, encoded.Bytes()[33:]...)
	path := filepath.Join(t.TempDir(), "tagged.png")
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	return path, raw
}

func TestProfileNormalizationBeforeQuantizationAndResampling(t *testing.T) {
	path, raw := taggedPNG(t)
	source, _, err := imgio.Decode(raw)
	if err != nil {
		t.Fatal(err)
	}
	reference, _, conversion, err := imgio.NormalizeColorProfile(source, raw, "srgb")
	if err != nil || conversion == nil {
		t.Fatal(conversion, err)
	}
	quant := DefaultQuant()
	quant.ColorProfile = "srgb"
	quant.MinGain = 0
	quant.MinPSNR = 0
	result, _, err := QuantBytes(path, quant)
	if err != nil {
		t.Fatal(err)
	}
	decoded, _, err := imgio.Decode(result.Encoded)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(imgio.ToNRGBA(reference).Pix, imgio.ToNRGBA(decoded).Pix) {
		t.Fatal("quantization did not preserve normalized reference")
	}
	if result.ColorConversion == nil || bytes.Contains(result.Encoded, []byte("iCCP")) || !bytes.Contains(result.Encoded, []byte("sRGB")) {
		t.Fatal("incorrect quantized profile metadata")
	}
	resize := DefaultResize()
	resize.Width = 64
	resize.ColorProfile = "srgb"
	resize.OutDir = t.TempDir()
	items := Resize(path, resize)
	if len(items) != 1 || !items[0].Written {
		t.Fatalf("resize: %+v", items)
	}
	out, err := os.ReadFile(items[0].Output)
	if err != nil {
		t.Fatal(err)
	}
	decoded, _, err = imgio.Decode(out)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(imgio.ToNRGBA(reference).Pix, imgio.ToNRGBA(decoded).Pix) {
		t.Fatal("same-size resize differs from normalized reference")
	}
	if bytes.Contains(out, []byte("iCCP")) || !bytes.Contains(out, []byte("sRGB")) {
		t.Fatal("incorrect resized profile metadata")
	}
	after, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(raw, after) {
		t.Fatal("source changed", err)
	}
}

func TestProfileNormalizationWebPUsesConvertedReference(t *testing.T) {
	path, _ := taggedPNG(t)
	options := DefaultWebP()
	options.ColorProfile = "srgb"
	options.Mode = "lossless"
	options.MinGain = 0
	options.MinPSNR = 80
	options.OutDir = t.TempDir()
	item := WebP(path, options)
	if !item.Written || item.Metrics["colorConversion"] == nil {
		t.Fatalf("WebP: %+v", item)
	}
	// Lossless encoding has infinite PSNR against the converted reference.
	// Comparing against original Adobe RGB bytes would fail this threshold.
	if _, finite := item.Metrics["psnr"]; finite {
		t.Fatalf("lossless reference mismatch: %+v", item)
	}
}

func TestWebPBytesHonorsColorProfilePolicy(t *testing.T) {
	path, raw := taggedPNG(t)
	options := DefaultWebP()
	if _, _, _, err := WebPBytes(path, options); err == nil {
		t.Fatal("byte helper stripped preserved ICC")
	}
	options.ColorProfile = "srgb"
	options.Mode = "lossless"
	encoded, _, _, err := WebPBytes(path, options)
	if err != nil {
		t.Fatal(err)
	}
	source, _, err := imgio.Decode(raw)
	if err != nil {
		t.Fatal(err)
	}
	reference, _, _, err := imgio.NormalizeColorProfile(source, raw, "srgb")
	if err != nil {
		t.Fatal(err)
	}
	decoded, _, err := imgio.Decode(encoded)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(imgio.ToNRGBA(reference).Pix, imgio.ToNRGBA(decoded).Pix) {
		t.Fatal("byte helper encoded source-space pixels")
	}
}
