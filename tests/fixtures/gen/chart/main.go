// Command chart generates the color target fixtures: one Bayer DNG per light
// and chart.json with the exact color of every patch.
//
// Light, patch reflectance and camera response are simulated as spectra. The
// simulated camera does not see color exactly as a person does, so a profile
// has a real error to minimize.
//
// Run from the repository root: go run ./tests/fixtures/gen/chart/main.go
package main

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"log"
	"math"
	"os"
	"path/filepath"
)

const (
	cols, rows = 6, 4
	cell       = 256
	gap        = 24 // border inside each cell
	width      = cols * cell
	height     = rows * cell
	black      = 512
	white      = 16380
	surround   = 0.05 // reflectance between patches
)

type (
	vec  [3]float64
	mat  [3]vec
	spec func(nm float64) float64
)

func lobe(nm, mu, lo, hi float64) float64 {
	s := hi
	if nm < mu {
		s = lo
	}
	d := (nm - mu) / s
	return math.Exp(-d * d / 2)
}

// observer approximates the CIE 1931 2-degree observer with the multi-lobe fit
// of Wyman, Sloan and Shirley (JCGT 2013).
func observer(nm float64) vec {
	return vec{
		1.056*lobe(nm, 599.8, 37.9, 31.0) + 0.362*lobe(nm, 442.0, 16.0, 26.7) - 0.065*lobe(nm, 501.1, 20.4, 26.2),
		0.821*lobe(nm, 568.8, 46.9, 40.5) + 0.286*lobe(nm, 530.9, 16.3, 31.1),
		1.217*lobe(nm, 437.0, 11.8, 36.0) + 0.681*lobe(nm, 459.0, 26.0, 13.8),
	}
}

// camera is the invented sensor response.
func camera(nm float64) vec {
	return vec{
		lobe(nm, 600, 30, 35) + 0.04*lobe(nm, 450, 20, 30),
		lobe(nm, 537, 36, 40),
		lobe(nm, 455, 24, 32),
	}
}

func blackbody(kelvin float64) spec {
	return func(nm float64) float64 {
		return math.Pow(nm/560, -5) / (math.Exp(1.4388e7/(nm*kelvin)) - 1)
	}
}

func flat(r float64) spec { return func(float64) float64 { return r } }
func band(base, amp, mu, s float64) spec {
	return func(nm float64) float64 { return base + amp*lobe(nm, mu, s, s) }
}
func edge(base, amp, mu, w float64) spec { // negative w reflects short wavelengths
	return func(nm float64) float64 { return base + amp/(1+math.Exp(-(nm-mu)/w)) }
}

var patches = []struct {
	name string
	r    spec
}{
	{"dark skin", edge(0.06, 0.15, 595, 30)}, {"light skin", edge(0.22, 0.40, 585, 28)},
	{"sky", band(0.14, 0.20, 460, 50)}, {"foliage", band(0.05, 0.12, 550, 32)},
	{"violet", band(0.20, 0.25, 440, 40)}, {"aqua", band(0.15, 0.42, 505, 48)},
	{"orange", edge(0.05, 0.55, 585, 14)}, {"deep blue", band(0.06, 0.28, 450, 35)},
	{"coral", edge(0.10, 0.45, 605, 14)}, {"plum", band(0.05, 0.14, 435, 28)},
	{"lime", band(0.08, 0.45, 560, 42)}, {"amber", edge(0.06, 0.62, 560, 16)},
	{"blue", band(0.04, 0.25, 445, 26)}, {"green", band(0.05, 0.28, 530, 34)},
	{"red", edge(0.04, 0.50, 615, 12)}, {"yellow", edge(0.06, 0.72, 520, 15)},
	{"magenta", func(nm float64) float64 { return 0.55 - 0.42*lobe(nm, 540, 48, 48) }},
	{"cyan", edge(0.06, 0.32, 560, -20)},
	{"white", flat(0.90)}, {"grey 1", flat(0.59)}, {"grey 2", flat(0.36)},
	{"grey 3", flat(0.19)}, {"grey 4", flat(0.09)}, {"black", flat(0.03)},
}

func integrate(light, r spec, f func(float64) vec) (v vec) {
	for nm := 380.0; nm <= 780; nm++ {
		e, s := light(nm)*r(nm), f(nm)
		for i := range v {
			v[i] += e * s[i]
		}
	}
	return v
}

func (m mat) apply(v vec) (o vec) {
	for i := range o {
		for j := range v {
			o[i] += m[i][j] * v[j]
		}
	}
	return o
}

func (m mat) mul(n mat) (o mat) {
	for i := range o {
		for j := range o {
			for k := range o {
				o[i][j] += m[i][k] * n[k][j]
			}
		}
	}
	return o
}

func (m mat) inverse() (o mat) {
	det := 0.0
	for i := range 3 {
		det += m[0][i] * (m[1][(i+1)%3]*m[2][(i+2)%3] - m[1][(i+2)%3]*m[2][(i+1)%3])
	}
	for i := range 3 {
		for j := range 3 {
			a, b, c, d := (j+1)%3, (j+2)%3, (i+1)%3, (i+2)%3
			o[i][j] = (m[a][c]*m[b][d] - m[a][d]*m[b][c]) / det
		}
	}
	return o
}

// fit returns the least-squares camera-to-XYZ matrix, weighted toward relative
// error, that maps camWhite exactly to xyzWhite.
func fit(cam, xyz []vec, camWhite, xyzWhite vec) (m mat) {
	var n mat
	var rhs [3]vec
	for p := range cam {
		w := 1 / (xyz[p][1] * xyz[p][1])
		for i := range 3 {
			for j := range 3 {
				n[i][j] += w * cam[p][i] * cam[p][j]
				rhs[i][j] += w * xyz[p][i] * cam[p][j]
			}
		}
	}
	inv := n.inverse()
	nw := inv.apply(camWhite)
	wnw := 0.0
	for i := range 3 {
		wnw += camWhite[i] * nw[i]
	}
	for i := range 3 {
		row := inv.apply(rhs[i])
		miss := xyzWhite[i]
		for j := range 3 {
			miss -= row[j] * camWhite[j]
		}
		for j := range 3 {
			m[i][j] = row[j] + nw[j]*miss/wnw
		}
	}
	return m
}

var (
	d50      = vec{0.9642, 1, 0.8249}
	bradford = mat{{0.8951, 0.2664, -0.1614}, {-0.7502, 1.7135, 0.0367}, {0.0389, -0.0685, 1.0296}}
)

func toD50(from vec) mat {
	a, b := bradford.apply(from), bradford.apply(d50)
	return bradford.inverse().mul(mat{{b[0] / a[0]}, {0, b[1] / a[1]}, {0, 0, b[2] / a[2]}}).mul(bradford)
}

func lab(xyz vec) vec {
	var f vec
	for i := range f {
		t := xyz[i] / d50[i]
		if t > 216.0/24389 {
			f[i] = math.Cbrt(t)
		} else {
			f[i] = (24389.0/27*t + 16) / 116
		}
	}
	return vec{116*f[1] - 16, 500 * (f[0] - f[1]), 200 * (f[1] - f[2])}
}

type shot struct {
	file    string
	kelvin  float64
	neutral vec   // camera response to a perfect white, largest channel 1
	camera  []vec // response per patch
	border  vec
	matrix  mat // XYZ to camera, the DNG ColorMatrix
	lab     []vec
}

func simulate(file string, kelvin float64) shot {
	light := blackbody(kelvin)
	w := integrate(light, flat(1), observer)
	c := integrate(light, flat(1), camera)
	top := max(c[0], c[1], c[2])
	scale := func(v vec, s float64) vec { return vec{v[0] / s, v[1] / s, v[2] / s} }
	s := shot{file: file, kelvin: kelvin, neutral: scale(c, top)}
	whiteXYZ := scale(w, w[1])
	adapt := toD50(whiteXYZ)
	var xyz []vec
	for _, p := range patches {
		v := scale(integrate(light, p.r, observer), w[1])
		xyz = append(xyz, v)
		s.camera = append(s.camera, scale(integrate(light, p.r, camera), top))
		s.lab = append(s.lab, lab(adapt.apply(v)))
	}
	s.border = scale(s.neutral, 1/surround)
	s.matrix = fit(s.camera, xyz, s.neutral, whiteXYZ).inverse()
	return s
}

func (s shot) pixels() []byte {
	out := make([]byte, 0, width*height*2)
	for y := range height {
		for x := range width {
			v := s.border
			if cx, cy := x%cell, y%cell; cx >= gap && cx < cell-gap && cy >= gap && cy < cell-gap {
				v = s.camera[y/cell*cols+x/cell]
			}
			c := v[x%2+y%2] // RGGB
			out = binary.LittleEndian.AppendUint16(out, uint16(math.Round(black+c*(white-black))))
		}
	}
	return out
}

// dng wraps the pixels in a single-strip, uncompressed DNG.
func (s shot) dng(m1, m2 mat) []byte {
	const (
		tByte, tASCII, tShort, tLong, tRational, tSRational = 1, 2, 3, 4, 5, 10
	)
	type entry struct {
		tag, typ uint16
		n        uint32
		data     []byte
	}
	le := binary.LittleEndian
	short := func(tag uint16, v ...uint16) entry {
		var b []byte
		for _, x := range v {
			b = le.AppendUint16(b, x)
		}
		return entry{tag, tShort, uint32(len(v)), b}
	}
	long := func(tag uint16, v uint32) entry { return entry{tag, tLong, 1, le.AppendUint32(nil, v)} }
	raw := func(tag uint16, b ...byte) entry { return entry{tag, tByte, uint32(len(b)), b} }
	text := func(tag uint16, t string) entry { return entry{tag, tASCII, uint32(len(t) + 1), append([]byte(t), 0)} }
	ratio := func(tag, typ uint16, v ...float64) entry {
		var b []byte
		for _, x := range v {
			b = le.AppendUint32(b, uint32(int32(math.Round(x*1e6))))
			b = le.AppendUint32(b, 1e6)
		}
		return entry{tag, typ, uint32(len(v)), b}
	}
	matrix := func(tag uint16, m mat) entry {
		return ratio(tag, tSRational, m[0][0], m[0][1], m[0][2], m[1][0], m[1][1], m[1][2], m[2][0], m[2][1], m[2][2])
	}
	px := s.pixels()
	const stripTag = 273
	entries := []entry{
		long(254, 0), long(256, width), long(257, height), short(258, 16), short(259, 1), short(262, 32803),
		text(271, "Yeuta"), text(272, "Synthetic Camera"), long(stripTag, 0), short(274, 1), short(277, 1),
		long(278, height), long(279, uint32(len(px))), short(284, 1), text(305, "yeuta chart generator"),
		short(33421, 2, 2), raw(33422, 0, 1, 1, 2),
		raw(50706, 1, 4, 0, 0), raw(50707, 1, 1, 0, 0), text(50708, "Yeuta Synthetic Camera"),
		raw(50710, 0, 1, 2), short(50711, 1), short(50714, black), short(50717, white),
		matrix(50721, m1), matrix(50722, m2), ratio(50728, tRational, s.neutral[:]...),
		short(50778, 17), short(50779, 20), // nearest DNG codes: standard light A and D55
	}
	offset := uint32(8 + 2 + 12*len(entries) + 4)
	start := offset
	for _, e := range entries {
		if len(e.data) > 4 {
			start += uint32(len(e.data)+1) &^ 1
		}
	}
	var dir, extra bytes.Buffer
	dir.WriteString("II*\x00")
	binary.Write(&dir, le, uint32(8))
	binary.Write(&dir, le, uint16(len(entries)))
	for _, e := range entries {
		if e.tag == stripTag {
			e.data = le.AppendUint32(nil, start)
		}
		binary.Write(&dir, le, e.tag)
		binary.Write(&dir, le, e.typ)
		binary.Write(&dir, le, e.n)
		if len(e.data) <= 4 {
			dir.Write(append(e.data, 0, 0, 0, 0)[:4])
			continue
		}
		binary.Write(&dir, le, offset+uint32(extra.Len()))
		extra.Write(e.data)
		if extra.Len()%2 == 1 {
			extra.WriteByte(0)
		}
	}
	binary.Write(&dir, le, uint32(0))
	return append(append(dir.Bytes(), extra.Bytes()...), px...)
}

func main() {
	log.SetFlags(0)
	const dir = "tests/fixtures"
	warm := simulate("files/chart-2856k.dng", 2856)
	day := simulate("files/chart-5500k.dng", 5500)

	type patch struct {
		Name string     `json:"name"`
		Rect [4]int     `json:"rect"`
		Lab  [3]float64 `json:"lab"`
	}
	type chart struct {
		File    string  `json:"file"`
		Kelvin  float64 `json:"kelvin"`
		Patches []patch `json:"patches"`
	}
	doc := struct {
		Note   string  `json:"note"`
		Charts []chart `json:"charts"`
	}{Note: "Generated by gen/chart. rect is x, y, width, height. lab is CIE L*a*b* relative to D50, adapted with Bradford, with a perfect white at L* 100."}
	for _, s := range []shot{warm, day} {
		if err := os.WriteFile(filepath.Join(dir, s.file), s.dng(warm.matrix, day.matrix), 0o644); err != nil {
			log.Fatal(err)
		}
		c := chart{File: s.file, Kelvin: s.kelvin}
		for i, p := range patches {
			v := s.lab[i]
			for k := range v {
				v[k] = math.Round(v[k]*1e4) / 1e4
			}
			c.Patches = append(c.Patches, patch{p.name, [4]int{i%cols*cell + gap, i/cols*cell + gap, cell - 2*gap, cell - 2*gap}, v})
		}
		doc.Charts = append(doc.Charts, c)
	}
	b, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		log.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "chart.json"), append(b, '\n'), 0o644); err != nil {
		log.Fatal(err)
	}
}
