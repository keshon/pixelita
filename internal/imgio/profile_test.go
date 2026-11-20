package imgio

import (
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"hash/crc32"
	"image"
	"image/color"
	"image/png"
	"math"
	"testing"
)

func profileFixed(b []byte, v float64) {
	binary.BigEndian.PutUint32(b, uint32(int32(math.Round(v*65536))))
}
func testRGBICC(matrix [3][3]float64, trc []byte) []byte {
	tags := make([][]byte, 6)
	for c := range 3 {
		xyz := make([]byte, 20)
		copy(xyz, "XYZ ")
		for row := range 3 {
			profileFixed(xyz[8+4*row:], matrix[row][c])
		}
		tags[c] = xyz
		tags[c+3] = trc
	}
	raw := make([]byte, 132+12*len(tags))
	raw[8] = 4
	for i, v := range []float64{.9642, 1, .8249} {
		profileFixed(raw[68+i*4:], v)
	}
	copy(raw[12:], "mntrRGB XYZ ")
	copy(raw[36:], "acsp")
	binary.BigEndian.PutUint32(raw[128:], uint32(len(tags)))
	for i, name := range []string{"rXYZ", "gXYZ", "bXYZ", "rTRC", "gTRC", "bTRC"} {
		for len(raw)%4 != 0 {
			raw = append(raw, 0)
		}
		entry := raw[132+12*i:]
		copy(entry, name)
		binary.BigEndian.PutUint32(entry[4:], uint32(len(raw)))
		binary.BigEndian.PutUint32(entry[8:], uint32(len(tags[i])))
		raw = append(raw, tags[i]...)
	}
	binary.BigEndian.PutUint32(raw, uint32(len(raw)))
	return raw
}
func profileGamma(gamma uint16) []byte {
	b := make([]byte, 14)
	copy(b, "curv")
	binary.BigEndian.PutUint32(b[8:], 1)
	binary.BigEndian.PutUint16(b[12:], gamma)
	return b
}
func profilePNG(t *testing.T, img image.Image, icc []byte) []byte {
	t.Helper()
	var encoded, compressed bytes.Buffer
	if err := png.Encode(&encoded, img); err != nil {
		t.Fatal(err)
	}
	z := zlib.NewWriter(&compressed)
	if _, err := z.Write(icc); err != nil {
		t.Fatal(err)
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	payload := append([]byte("test\x00\x00"), compressed.Bytes()...)
	chunk := make([]byte, 12+len(payload))
	binary.BigEndian.PutUint32(chunk, uint32(len(payload)))
	copy(chunk[4:], "iCCP")
	copy(chunk[8:], payload)
	binary.BigEndian.PutUint32(chunk[len(chunk)-4:], crc32.ChecksumIEEE(chunk[4:len(chunk)-4]))
	raw := encoded.Bytes()
	out := append([]byte(nil), raw[:33]...)
	out = append(out, chunk...)
	return append(out, raw[33:]...)
}
func TestNormalizeAdobeRGBGolden(t *testing.T) {
	matrix := [3][3]float64{{.6097559, .2052401, .149224}, {.3111242, .625656, .0632197}, {.0194811, .0608902, .7448387}}
	icc := testRGBICC(matrix, profileGamma(563))
	// Independent Adobe RGB (1998) D65-to-linear-sRGB matrix and gamma 563/256,
	// followed by the sRGB encoding curve; allow one code value for ICC rounding.
	cases := []struct{ src, want color.NRGBA }{{color.NRGBA{128, 64, 32, 127}, color.NRGBA{146, 62, 23, 127}}, {color.NRGBA{64, 128, 192, 255}, color.NRGBA{0, 129, 196, 255}}, {color.NRGBA{180, 150, 100, 255}, color.NRGBA{192, 151, 97, 255}}}
	for _, tt := range cases {
		img := image.NewNRGBA(image.Rect(0, 0, 1, 1))
		img.SetNRGBA(0, 0, tt.src)
		out, metadata, conversion, err := NormalizeColorProfile(img, profilePNG(t, img, icc), "srgb")
		if err != nil {
			t.Fatal(err)
		}
		got := color.NRGBAModel.Convert(out.At(0, 0)).(color.NRGBA)
		for _, pair := range [][2]uint8{{got.R, tt.want.R}, {got.G, tt.want.G}, {got.B, tt.want.B}, {got.A, tt.want.A}} {
			if math.Abs(float64(pair[0])-float64(pair[1])) > 1 {
				t.Fatalf("%v -> %v, want %v", tt.src, got, tt.want)
			}
		}
		if conversion == nil || bytes.Contains(metadata, []byte("iCCP")) || !bytes.Contains(metadata, []byte("sRGB")) {
			t.Fatal("missing conversion metadata")
		}
	}
}
func TestSRGBParametricIdentity(t *testing.T) {
	trc := make([]byte, 32)
	copy(trc, "para")
	binary.BigEndian.PutUint16(trc[8:], 3)
	for i, v := range []float64{2.4, 1 / 1.055, .055 / 1.055, 1 / 12.92, .04045} {
		profileFixed(trc[12+4*i:], v)
	}
	matrix := [3][3]float64{{.4360747, .3850649, .1430804}, {.2225045, .7168786, .0606169}, {.0139322, .0971045, .7141733}}
	profile, err := parseRGBProfile(testRGBICC(matrix, trc))
	if err != nil {
		t.Fatal(err)
	}
	for v := 0; v < 256; v++ {
		for c := range 3 {
			linear := 0.
			for k := range 3 {
				linear += profile.toSRGB[c][k] * profile.curves[k](float64(v)/255)
			}
			if got := encodeSRGB(linear); math.Abs(float64(got)-float64(v)) > 1 {
				t.Fatalf("value=%d got=%d", v, got)
			}
		}
	}
}
func TestICCCurvesAndInvalidProfiles(t *testing.T) {
	for _, curve := range [][]byte{make([]byte, 1), []byte("curv00000000"), append([]byte("para0000"), 255, 255, 0, 0)} {
		if _, err := parseTRC(curve); err == nil {
			t.Fatalf("accepted invalid curve %x", curve)
		}
	}
	sampled := make([]byte, 18)
	copy(sampled, "curv")
	binary.BigEndian.PutUint32(sampled[8:], 3)
	binary.BigEndian.PutUint16(sampled[14:], 32768)
	binary.BigEndian.PutUint16(sampled[16:], 65535)
	curve, err := parseTRC(sampled)
	if err != nil {
		t.Fatal(err)
	}
	if math.Abs(curve(.5)-.5) > .00002 {
		t.Fatal("sample interpolation")
	}
	matrix := [3][3]float64{{1, 0, 0}, {0, 1, 0}, {0, 0, 1}}
	base := testRGBICC(matrix, profileGamma(256))
	for _, mutate := range []func([]byte){func(b []byte) { copy(b[16:], "CMYK") }, func(b []byte) { copy(b[132:], "A2B0") }, func(b []byte) { binary.BigEndian.PutUint32(b[136:], 1) }, func(b []byte) { b[36] = 0 }} {
		raw := append([]byte(nil), base...)
		mutate(raw)
		if _, err := parseRGBProfile(raw); err == nil {
			t.Fatal("accepted invalid profile")
		}
	}
}
func TestJPEGICCParts(t *testing.T) {
	icc := testRGBICC([3][3]float64{{1, 0, 0}, {0, 1, 0}, {0, 0, 1}}, profileGamma(256))
	raw := []byte{255, 216}
	for i, part := range [][]byte{icc[:100], icc[100:]} {
		payload := append([]byte("ICC_PROFILE\x00"), byte(i+1), 2)
		payload = append(payload, part...)
		segment := []byte{255, 226, 0, 0}
		binary.BigEndian.PutUint16(segment[2:], uint16(len(payload)+2))
		raw = append(raw, segment...)
		raw = append(raw, payload...)
	}
	raw = append(raw, 255, 217)
	got, metadata, err := extractICC(raw)
	if err != nil || !bytes.Equal(got, icc) || !bytes.Equal(metadata, []byte{255, 216, 255, 217}) {
		t.Fatalf("extract err=%v", err)
	}
	raw[17] = 3
	if _, _, err := extractICC(raw); err == nil {
		t.Fatal("accepted incomplete ICC sequence")
	}
}

func TestNormalizePaddedStride(t *testing.T) {
	parent := image.NewNRGBA(image.Rect(0, 0, 9, 5))
	parent.SetNRGBA(0, 0, color.NRGBA{128, 64, 32, 123})
	parent.SetNRGBA(1, 1, color.NRGBA{180, 150, 100, 255})
	sub := parent.SubImage(image.Rect(0, 0, 2, 2)).(*image.NRGBA)
	icc := testRGBICC([3][3]float64{{.6097559, .2052401, .149224}, {.3111242, .625656, .0632197}, {.0194811, .0608902, .7448387}}, profileGamma(563))
	out, _, _, err := NormalizeColorProfile(sub, profilePNG(t, sub, icc), "srgb")
	if err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		x, y int
		want color.NRGBA
	}{{0, 0, color.NRGBA{146, 62, 23, 123}}, {1, 1, color.NRGBA{192, 151, 97, 255}}} {
		got := color.NRGBAModel.Convert(out.At(tt.x, tt.y)).(color.NRGBA)
		for _, pair := range [][2]uint8{{got.R, tt.want.R}, {got.G, tt.want.G}, {got.B, tt.want.B}, {got.A, tt.want.A}} {
			if math.Abs(float64(pair[0])-float64(pair[1])) > 1 {
				t.Fatalf("padded pixel %d,%d =%v want%v", tt.x, tt.y, got, tt.want)
			}
		}
	}
}
func TestParametricNarrowNegativeBranchRejected(t *testing.T) {
	trc := make([]byte, 40)
	copy(trc, "para")
	binary.BigEndian.PutUint16(trc[8:], 4)
	for i, v := range []float64{1, 1, 0, -1, 7.0 / 65536, 0, 7.0 / 65536} {
		profileFixed(trc[12+i*4:], v)
	}
	if _, err := parseTRC(trc); err == nil {
		t.Fatal("accepted narrow decreasing branch between validation samples")
	}
}
func TestPNGICCOrderingAndInflateLimit(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 1, 1))
	icc := testRGBICC([3][3]float64{{1, 0, 0}, {0, 1, 0}, {0, 0, 1}}, profileGamma(256))
	raw := profilePNG(t, img, icc)
	n := int(binary.BigEndian.Uint32(raw[33:]))
	chunk := append([]byte(nil), raw[33:33+n+12]...)
	without := append([]byte(nil), raw[:33]...)
	without = append(without, raw[33+n+12:]...)
	postIDAT := append([]byte(nil), without[:len(without)-12]...)
	postIDAT = append(postIDAT, chunk...)
	postIDAT = append(postIDAT, without[len(without)-12:]...)
	for name, data := range map[string][]byte{"trailing": append(append([]byte(nil), raw...), 0), "post IDAT": postIDAT, "inflate limit": profilePNG(t, img, make([]byte, maxICCBytes+1))} {
		t.Run(name, func(t *testing.T) {
			if _, _, err := extractICC(data); err == nil {
				t.Fatal("accepted invalid ICC container")
			}
		})
	}
}
func TestJPEGICCDuplicateAndMissingParts(t *testing.T) {
	segment := func(seq, total byte) []byte {
		payload := append([]byte("ICC_PROFILE\x00"), seq, total)
		payload = append(payload, 1, 2, 3)
		out := []byte{255, 226, 0, 0}
		binary.BigEndian.PutUint16(out[2:], uint16(len(payload)+2))
		return append(out, payload...)
	}
	for name, segments := range map[string][]byte{"missing": segment(1, 2), "duplicate": append(segment(1, 2), segment(1, 2)...)} {
		t.Run(name, func(t *testing.T) {
			raw := append([]byte{255, 216}, segments...)
			raw = append(raw, 255, 217)
			if _, _, err := extractICC(raw); err == nil {
				t.Fatal("accepted incomplete/duplicate profile")
			}
		})
	}
}
