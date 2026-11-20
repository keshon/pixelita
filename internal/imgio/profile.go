package imgio

import (
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"fmt"
	"hash/crc32"
	"image"
	"io"
	"math"
)

const maxICCBytes = 4 << 20

// ColorConversion records an explicitly requested pixel transform. The source
// ICC is never removed unless its matrix and curves have been applied.
type ColorConversion struct {
	Source string `json:"source"`
	Target string `json:"target"`
	Method string `json:"method"`
}

func ValidateColorProfile(policy string) error {
	if policy != "" && policy != "preserve" && policy != "srgb" {
		return fmt.Errorf("color-profile must be preserve or srgb")
	}
	return nil
}

// NormalizeColorProfile converts tagged RGB matrix/TRC ICC pixels to sRGB.
// It uses relative colorimetry with channel clipping, without black-point
// compensation. Untagged pixels are unchanged; preserve keeps existing policy.
// Returned metadata bytes are for metadata preservation/restriction checks,
// never for decoding: the compressed pixels still belong to the source space.
func NormalizeColorProfile(img image.Image, raw []byte, policy string) (image.Image, []byte, *ColorConversion, error) {
	if err := ValidateColorProfile(policy); err != nil {
		return nil, nil, nil, err
	}
	if policy != "srgb" {
		return img, raw, nil, nil
	}
	icc, metadata, err := extractICC(raw)
	if err != nil {
		return nil, nil, nil, err
	}
	if icc == nil {
		return img, raw, nil, nil
	}
	profile, err := parseRGBProfile(icc)
	if err != nil {
		return nil, nil, nil, err
	}
	src := ToNRGBA(img)
	out := image.NewNRGBA(src.Rect)
	var curves [3][256]float64
	for channel := range 3 {
		for value := range 256 {
			curves[channel][value] = profile.curves[channel](float64(value) / 255)
		}
	}
	for y := src.Rect.Min.Y; y < src.Rect.Max.Y; y++ {
		for x := src.Rect.Min.X; x < src.Rect.Max.X; x++ {
			i := src.PixOffset(x, y)
			dst := out.PixOffset(x, y)
			rgb := [3]float64{curves[0][src.Pix[i]], curves[1][src.Pix[i+1]], curves[2][src.Pix[i+2]]}
			for c := range 3 {
				linear := profile.toSRGB[c][0]*rgb[0] + profile.toSRGB[c][1]*rgb[1] + profile.toSRGB[c][2]*rgb[2]
				out.Pix[dst+c] = encodeSRGB(linear)
			}
			out.Pix[dst+3] = src.Pix[i+3]
		}
	}
	return out, metadata, &ColorConversion{Source: "RGB ICC", Target: "sRGB", Method: "matrix/TRC, relative colorimetric, channel clipping"}, nil
}

func encodeSRGB(v float64) uint8 {
	v = math.Max(0, math.Min(1, v))
	if v <= .0031308 {
		v *= 12.92
	} else {
		v = 1.055*math.Pow(v, 1/2.4) - .055
	}
	return uint8(math.Round(v * 255))
}

// MarkSRGB adds an explicit PNG sRGB chunk after pixels have been transformed.
// Other encoders emit untagged sRGB pixels and do not copy the old ICC.
func MarkSRGB(encoded []byte) []byte {
	if len(encoded) < 33 || !bytes.Equal(encoded[:8], []byte("\x89PNG\r\n\x1a\n")) {
		return encoded
	}
	chunk := make([]byte, 13)
	binary.BigEndian.PutUint32(chunk, 1)
	copy(chunk[4:8], "sRGB")
	chunk[8] = 1 // relative colorimetric
	binary.BigEndian.PutUint32(chunk[9:], crc32.ChecksumIEEE(chunk[4:9]))
	out := append([]byte(nil), encoded[:33]...)
	out = append(out, chunk...)
	return append(out, encoded[33:]...)
}

func extractICC(raw []byte) ([]byte, []byte, error) {
	if len(raw) >= 8 && bytes.Equal(raw[:8], []byte("\x89PNG\r\n\x1a\n")) {
		return pngICC(raw)
	}
	if len(raw) >= 2 && raw[0] == 255 && raw[1] == 216 {
		return jpegICC(raw)
	}
	return nil, nil, fmt.Errorf("sRGB normalization supports PNG and JPEG containers only")
}

func pngICC(raw []byte) ([]byte, []byte, error) {
	var profile []byte
	metadata := append([]byte(nil), raw[:8]...)
	seenPixels := false
	for off := 8; off < len(raw); {
		if len(raw)-off < 12 {
			return nil, nil, fmt.Errorf("truncated PNG chunk")
		}
		n := int(binary.BigEndian.Uint32(raw[off:]))
		if n > len(raw)-off-12 {
			return nil, nil, fmt.Errorf("truncated PNG chunk")
		}
		chunk := raw[off : off+n+12]
		name := string(chunk[4:8])
		if name == "IDAT" || name == "PLTE" {
			seenPixels = true
		}
		if name == "iCCP" {
			if seenPixels {
				return nil, nil, fmt.Errorf("PNG ICC profile must precede palette and image data")
			}
			if profile != nil || crc32.ChecksumIEEE(chunk[4:n+8]) != binary.BigEndian.Uint32(chunk[n+8:]) {
				return nil, nil, fmt.Errorf("invalid or duplicate PNG ICC chunk")
			}
			payload := chunk[8 : n+8]
			end := bytes.IndexByte(payload, 0)
			if end < 1 || end > 79 || end+2 > len(payload) || payload[end+1] != 0 {
				return nil, nil, fmt.Errorf("invalid PNG ICC header")
			}
			reader, err := zlib.NewReader(bytes.NewReader(payload[end+2:]))
			if err != nil {
				return nil, nil, err
			}
			profile, err = io.ReadAll(io.LimitReader(reader, maxICCBytes+1))
			closeErr := reader.Close()
			if err != nil || closeErr != nil || len(profile) > maxICCBytes {
				return nil, nil, fmt.Errorf("invalid or oversized compressed ICC profile")
			}
		} else if name != "sRGB" && name != "gAMA" && name != "cHRM" {
			metadata = append(metadata, chunk...)
		}
		off += n + 12
		if name == "IEND" {
			if n != 0 || off != len(raw) {
				return nil, nil, fmt.Errorf("invalid PNG end or trailing data")
			}
			break
		}
	}
	if profile == nil {
		return nil, raw, nil
	}
	return profile, MarkSRGB(metadata), nil
}

func jpegICC(raw []byte) ([]byte, []byte, error) {
	parts := map[int][]byte{}
	count := 0
	metadata := append([]byte(nil), raw[:2]...)
	for off := 2; off < len(raw); {
		start := off
		if raw[off] != 255 {
			return nil, nil, fmt.Errorf("invalid JPEG marker")
		}
		for off < len(raw) && raw[off] == 255 {
			off++
		}
		if off >= len(raw) {
			return nil, nil, fmt.Errorf("truncated JPEG marker")
		}
		marker := raw[off]
		off++
		if marker == 0xda || marker == 0xd9 {
			metadata = append(metadata, raw[start:]...)
			break
		}
		if marker == 0x01 || marker >= 0xd0 && marker <= 0xd8 {
			metadata = append(metadata, raw[start:off]...)
			continue
		}
		if len(raw)-off < 2 {
			return nil, nil, fmt.Errorf("truncated JPEG segment")
		}
		n := int(binary.BigEndian.Uint16(raw[off:]))
		if n < 2 || n > len(raw)-off {
			return nil, nil, fmt.Errorf("invalid JPEG segment")
		}
		payload := raw[off+2 : off+n]
		if marker == 0xe2 && bytes.HasPrefix(payload, []byte("ICC_PROFILE\x00")) {
			if len(payload) < 14 {
				return nil, nil, fmt.Errorf("truncated JPEG ICC segment")
			}
			seq, total := int(payload[12]), int(payload[13])
			if seq < 1 || total < 1 || seq > total || count != 0 && count != total || parts[seq] != nil {
				return nil, nil, fmt.Errorf("invalid JPEG ICC sequence")
			}
			count = total
			parts[seq] = payload[14:]
		} else {
			metadata = append(metadata, raw[start:off+n]...)
		}
		off += n
	}
	if count == 0 {
		return nil, raw, nil
	}
	var profile []byte
	for seq := 1; seq <= count; seq++ {
		part, ok := parts[seq]
		if !ok || len(part) > maxICCBytes-len(profile) {
			return nil, nil, fmt.Errorf("incomplete or oversized JPEG ICC profile")
		}
		profile = append(profile, part...)
	}
	return profile, metadata, nil
}
