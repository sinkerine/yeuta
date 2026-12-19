package fixtures

import (
	"context"
	"embed"
	"fmt"
	"image"
	"os"
	"path/filepath"
)

// Only the manifest-listed, single-strip chart DNGs are inputs. The two large
// Sony fixtures are intentionally not linked into test binaries.
//
//go:embed files/chart-2856k.dng files/chart-5500k.dng
var publicCharts embed.FS

var chartNames = [...]string{"files/chart-5500k.dng", "files/chart-2856k.dng"}

type chart struct {
	data                           []byte
	width, height, strip, software int
}

func readChart(name string) (chart, error) {
	b, err := publicCharts.ReadFile(name)
	if err != nil {
		return chart{}, err
	}
	if len(b) < 8 || string(b[:4]) != "II*\x00" {
		return chart{}, fmt.Errorf("%s: no chart TIFF; run just fixtures", name)
	}
	offset := int(little.Uint32(b[4:]))
	if offset > len(b)-2 {
		return chart{}, fmt.Errorf("%s: bad chart IFD", name)
	}
	n := int(little.Uint16(b[offset:]))
	offset += 2
	if n > (len(b)-offset)/12 {
		return chart{}, fmt.Errorf("%s: truncated chart IFD", name)
	}
	c := chart{data: b}
	for i := range n {
		entry := b[offset+12*i:][:12]
		value := int(little.Uint32(entry[8:]))
		switch little.Uint16(entry) {
		case 256:
			c.width = value
		case 257:
			c.height = value
		case 273:
			c.strip = value
		case 305:
			c.software = value
		}
	}
	if c.width < rawSize*4+64 || c.width > 8192 || c.height < rawSize*4 || c.height > 8192 || c.strip < 8 || c.strip > len(b)-2*c.width*c.height || c.software < 8 || c.software > c.strip-22 {
		return chart{}, fmt.Errorf("%s: unexpected chart layout", name)
	}
	return c, nil
}

// GenerateLargeImport writes count distinct, valid DNGs to an existing scratch
// directory. Each copy changes the source's Software field and Bayer samples.
// It reuses the two source buffers and never overwrites an existing file.
func GenerateLargeImport(ctx context.Context, dir string, seed uint64, count int) error {
	if count < 0 || count > 1<<20 {
		return fmt.Errorf("import count out of range: %d", count)
	}
	const importBits = 20 + 64
	var inputs [len(chartNames)]chart
	var sourcePixels [len(chartNames)][2 * (importBits + 1)]byte
	for i, name := range chartNames {
		c, err := readChart(name)
		if err != nil {
			return err
		}
		inputs[i] = c
		copy(sourcePixels[i][:], c.data[c.strip:])
	}
	for i := range count {
		if err := ctx.Err(); err != nil {
			return err
		}
		source := i % len(inputs)
		c := inputs[source]
		b := c.data
		copy(b[c.software:], fmt.Sprintf("%016x%05x", seed, i))
		// Vary only the low bit of real samples so the image remains a chart.
		for bit := range importBits {
			value := uint64(i) >> bit
			if bit >= 20 {
				value = seed >> (bit - 20)
			}
			sample := c.strip + 2*bit
			b[sample] = sourcePixels[source][2*bit] ^ byte(value&1)
		}
		// Even the zero seed and zero index must change a RAW sample.
		b[c.strip+2*importBits] = sourcePixels[source][2*importBits] ^ 1
		if err := writeNew(filepath.Join(dir, fmt.Sprintf("import-%06d.dng", i)), b); err != nil {
			return err
		}
	}
	return nil
}

// SequenceKind distinguishes equal-exposure bursts from exposure brackets.
type SequenceKind string

const (
	Burst   SequenceKind = "burst"
	Bracket SequenceKind = "bracket"
)

// SequenceFrame records exact ground truth for one generated image. Shift is
// the background displacement in pixels; MovingPatch moves independently.
type SequenceFrame struct {
	Path           string
	EV             int
	ShutterSeconds float64
	Shift          image.Point
	MovingPatch    image.Rectangle
	Tags           []string
}

// GenerateSequence writes three frames derived from a public chart to an
// existing scratch directory. The bracket has -2/0/+2 EV, encoded in EXIF and
// applied to the Bayer values; the burst has a fixed exposure.
func GenerateSequence(dir string, seed uint64, kind SequenceKind) ([]SequenceFrame, error) {
	if kind != Burst && kind != Bracket {
		return nil, fmt.Errorf("unknown sequence kind %q", kind)
	}
	source, err := readChart(chartNames[seed%uint64(len(chartNames))])
	if err != nil {
		return nil, err
	}
	xOrigin := int((seed>>1)%32) * 2
	frames := make([]SequenceFrame, 0, 3)
	for i := range 3 {
		ev, denominator := 0, uint32(100)
		if kind == Bracket {
			ev = 2 * (i - 1)
			denominator = [3]uint32{400, 100, 25}[i]
		}
		shift := image.Pt(2*(i-1), 2*(1-i))
		patch := image.Rect(24+6*i, 24, 36+6*i, 36)
		f := SequenceFrame{Path: filepath.Join(dir, fmt.Sprintf("%s-%02d.arw", kind, i)), EV: ev,
			ShutterSeconds: 1 / float64(denominator), Shift: shift, MovingPatch: patch, Tags: []string{string(kind), "public-chart"}}
		pixels := make([]uint16, rawSize*rawSize)
		for y := range rawSize {
			for x := range rawSize {
				// Subsample the chart while preserving RGGB parity, applying a circular shift.
				sx, sy := (x-shift.X+rawSize)%rawSize, (y-shift.Y+rawSize)%rawSize
				sx, sy = xOrigin+sx*4+sx%2, sy*4+sy%2
				offset := source.strip + 2*(sy*source.width+sx)
				sample := int(little.Uint16(source.data[offset:])) / 4
				if image.Pt(x, y).In(patch) {
					sample = 3800
				}
				pixels[y*rawSize+x] = uint16(max(1, min(16383, sample*100/int(denominator))))
			}
		}
		b, err := encodeARW(pixels, denominator, i, ValidARW)
		if err != nil {
			return nil, err
		}
		if err := writeNew(f.Path, b); err != nil {
			return nil, err
		}
		frames = append(frames, f)
	}
	return frames, nil
}

func writeNew(path string, b []byte) error {
	// Publish a complete file without replacing an existing fixture.
	f, err := os.CreateTemp(filepath.Dir(path), ".fixture-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(f.Name()) }()
	_, writeErr := f.Write(b)
	closeErr := f.Close()
	if writeErr != nil {
		return writeErr
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Link(f.Name(), path)
}
