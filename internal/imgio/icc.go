package imgio

import (
	"encoding/binary"
	"fmt"
	"math"
)

type rgbProfile struct {
	toSRGB [3][3]float64
	curves [3]func(float64) float64
}

func fixed(v []byte) float64 { return float64(int32(binary.BigEndian.Uint32(v))) / 65536 }

// ICC matrix colorants already express D50 PCS XYZ; chad must not be applied
// a second time. This inverse Bradford-adapted sRGB matrix maps that PCS to
// linear sRGB. See https://registry.color.org/rgb-registry/icctransform and
// https://registry.color.org/rgb-registry/srgb .
var pcsToSRGB = [3][3]float64{
	{3.1338561, -1.6168667, -.4906146},
	{-.9787684, 1.9161415, .0334540},
	{.0719453, -.2289914, 1.4052427},
}

func parseRGBProfile(raw []byte) (*rgbProfile, error) {
	if len(raw) < 132 || len(raw) > maxICCBytes {
		return nil, fmt.Errorf("invalid ICC profile size")
	}
	n := int(binary.BigEndian.Uint32(raw))
	if n != len(raw) || string(raw[36:40]) != "acsp" || raw[8] != 2 && raw[8] != 4 {
		return nil, fmt.Errorf("invalid or unsupported ICC header")
	}
	if string(raw[16:20]) != "RGB " || string(raw[20:24]) != "XYZ " {
		return nil, fmt.Errorf("ICC normalization supports RGB matrix/TRC profiles with XYZ PCS only")
	}
	if class := string(raw[12:16]); class != "mntr" && class != "scnr" {
		return nil, fmt.Errorf("ICC normalization supports RGB display/input matrix profiles only")
	}
	white := [3]float64{.9642, 1, .8249}
	for row := range 3 {
		if math.Abs(fixed(raw[68+row*4:])-white[row]) > .005 {
			return nil, fmt.Errorf("ICC PCS illuminant must be D50")
		}
	}
	count := int(binary.BigEndian.Uint32(raw[128:]))
	if count > 4096 || count > (len(raw)-132)/12 {
		return nil, fmt.Errorf("invalid ICC tag count")
	}
	tags := map[string][]byte{}
	for i := range count {
		entry := raw[132+i*12:]
		name := string(entry[:4])
		offset := int(binary.BigEndian.Uint32(entry[4:]))
		size := int(binary.BigEndian.Uint32(entry[8:]))
		if offset < 132+count*12 || offset > len(raw) || size < 8 || size > len(raw)-offset || offset%4 != 0 {
			return nil, fmt.Errorf("invalid ICC tag %s bounds", name)
		}
		if _, exists := tags[name]; exists {
			return nil, fmt.Errorf("duplicate ICC tag %s", name)
		}
		tags[name] = raw[offset : offset+size]
		switch name {
		case "A2B0", "A2B1", "A2B2", "B2A0", "B2A1", "B2A2", "D2B0", "D2B1", "D2B2", "D2B3", "B2D0", "B2D1", "B2D2", "B2D3":
			return nil, fmt.Errorf("ICC LUT transforms are unsupported")
		}
	}
	profile := &rgbProfile{}
	var matrix [3][3]float64
	for channel, prefix := range []string{"r", "g", "b"} {
		tag := tags[prefix+"XYZ"]
		if len(tag) != 20 || string(tag[:4]) != "XYZ " {
			return nil, fmt.Errorf("ICC profile lacks matrix colorant %s", prefix)
		}
		for row := range 3 {
			matrix[row][channel] = fixed(tag[8+row*4:])
		}
		curve, err := parseTRC(tags[prefix+"TRC"])
		if err != nil {
			return nil, fmt.Errorf("ICC %sTRC: %w", prefix, err)
		}
		profile.curves[channel] = curve
	}
	det := matrix[0][0]*(matrix[1][1]*matrix[2][2]-matrix[1][2]*matrix[2][1]) - matrix[0][1]*(matrix[1][0]*matrix[2][2]-matrix[1][2]*matrix[2][0]) + matrix[0][2]*(matrix[1][0]*matrix[2][1]-matrix[1][1]*matrix[2][0])
	if math.Abs(det) < 1e-6 {
		return nil, fmt.Errorf("singular ICC RGB matrix")
	}
	for row := range 3 {
		for channel := range 3 {
			for k := range 3 {
				profile.toSRGB[row][channel] += pcsToSRGB[row][k] * matrix[k][channel]
			}
		}
	}
	return profile, nil
}

func parseTRC(raw []byte) (func(float64) float64, error) {
	if len(raw) < 12 {
		return nil, fmt.Errorf("missing or truncated curve")
	}
	var curve func(float64) float64
	switch string(raw[:4]) {
	case "curv":
		count := int(binary.BigEndian.Uint32(raw[8:]))
		if count > 65536 || count > (len(raw)-12)/2 {
			return nil, fmt.Errorf("invalid curve sample count")
		}
		switch count {
		case 0:
			curve = func(x float64) float64 { return x }
		case 1:
			gamma := float64(binary.BigEndian.Uint16(raw[12:])) / 256
			if gamma <= 0 || gamma > 16 {
				return nil, fmt.Errorf("invalid curve gamma")
			}
			curve = func(x float64) float64 { return math.Pow(x, gamma) }
		default:
			values := make([]float64, count)
			for i := range count {
				values[i] = float64(binary.BigEndian.Uint16(raw[12+i*2:])) / 65535
				if i > 0 && values[i] < values[i-1] {
					return nil, fmt.Errorf("nonmonotonic curve")
				}
			}
			curve = func(x float64) float64 {
				pos := x * float64(count-1)
				i := int(pos)
				if i >= count-1 {
					return values[count-1]
				}
				return values[i] + (values[i+1]-values[i])*(pos-float64(i))
			}
		}
	case "para":
		kind := int(binary.BigEndian.Uint16(raw[8:]))
		sizes := []int{1, 3, 4, 5, 7}
		if kind > 4 || len(raw) < 12+4*sizes[kind] {
			return nil, fmt.Errorf("invalid parametric curve")
		}
		var p [7]float64
		for i := range sizes[kind] {
			p[i] = fixed(raw[12+i*4:])
		}
		g, a, b, c, d, e, f := p[0], p[1], p[2], p[3], p[4], p[5], p[6]
		if g <= 0 || g > 16 || kind > 0 && a <= 0 || kind >= 3 && (d < 0 || d > 1 || a*d+b < 0 || c < 0) {
			return nil, fmt.Errorf("undefined parametric curve")
		}
		curve = func(x float64) float64 {
			switch kind {
			case 0:
				return math.Pow(x, g)
			case 1:
				if x >= -b/a {
					return math.Pow(a*x+b, g)
				}
				return 0
			case 2:
				if x >= -b/a {
					return math.Pow(a*x+b, g) + c
				}
				return c
			case 3:
				if x >= d {
					return math.Pow(a*x+b, g)
				}
				return c * x
			default:
				if x >= d {
					return math.Pow(a*x+b, g) + e
				}
				return c*x + f
			}
		}
		// Sampling alone can miss a narrow decreasing/invalid branch near d.
		// Both branches are monotone with positive g/a and nonnegative c;
		// validate their join analytically before checking sampled ranges.
		if kind >= 3 && d > 0 {
			lower := c * d
			upper := math.Pow(a*d+b, g)
			if kind == 4 {
				lower += f
				upper += e
			}
			if lower < 0 || upper < lower-1e-6 || lower > 1.001 || upper > 1.001 {
				return nil, fmt.Errorf("invalid parametric curve boundary")
			}
		}
	default:
		return nil, fmt.Errorf("unsupported curve type")
	}
	previous := -1e-6
	for i := 0; i <= 4096; i++ {
		v := curve(float64(i) / 4096)
		if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 || v > 1.001 || v+1e-6 < previous {
			return nil, fmt.Errorf("invalid curve range or monotonicity")
		}
		previous = v
	}
	return curve, nil
}
