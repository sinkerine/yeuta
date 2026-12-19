package fixtures

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/jpeg"
	"os"
	"path/filepath"
	"testing"
)

func TestSyntheticARW(t *testing.T) {
	raw, err := SyntheticARW(7, ValidARW)
	if err != nil {
		t.Fatal(err)
	}
	same, err := SyntheticARW(7, ValidARW)
	if err != nil || !bytes.Equal(raw, same) {
		t.Fatal("same seed produces different bytes")
	}
	different, err := SyntheticARW(8, ValidARW)
	if err != nil || bytes.Equal(raw, different) {
		t.Fatal("new seed does not change bytes")
	}
	if string(raw[:4]) != "II*\x00" {
		t.Fatal("not little-endian TIFF")
	}
	root := binary.LittleEndian.Uint32(raw[4:8])
	preview := testIFDValue(t, raw, root, 513)
	size := testIFDValue(t, raw, root, 514)
	if _, err := jpeg.Decode(bytes.NewReader(raw[preview : preview+size])); err != nil {
		t.Fatal(err)
	}
	rawIFD := testIFDValue(t, raw, root, 330)
	strip := testIFDValue(t, raw, rawIFD, 273)
	end := strip + testIFDValue(t, raw, rawIFD, 279)
	if end != uint32(len(raw)) || raw[end-1] == 0 {
		t.Fatal("RAW strip must extend to a populated EOF")
	}
	for _, tc := range []struct {
		variant ARWVariant
		check   func([]byte) bool
	}{
		{CorruptARW, func(b []byte) bool { return !bytes.Equal(b[:4], raw[:4]) }},
		{TruncatedARW, func(b []byte) bool { return uint32(len(b)) < end && bytes.HasPrefix(raw, b) }},
		{EmptyTailARW, func(b []byte) bool { return len(b) == len(raw) && bytes.Equal(b[end-64:end], make([]byte, 64)) }},
		{NoPreviewARW, func(b []byte) bool { return !bytes.Contains(b, raw[preview:preview+size]) }},
	} {
		b, err := SyntheticARW(7, tc.variant)
		if err != nil || !tc.check(b) {
			t.Errorf("variant %d: unexpected bytes or error: %v", tc.variant, err)
		}
	}
}

func testIFDValue(t *testing.T, b []byte, offset uint32, tag uint16) uint32 {
	t.Helper()
	n := binary.LittleEndian.Uint16(b[offset:])
	offset += 2
	for range n {
		if binary.LittleEndian.Uint16(b[offset:]) == tag {
			return binary.LittleEndian.Uint32(b[offset+8:])
		}
		offset += 12
	}
	t.Fatalf("missing TIFF tag %d", tag)
	return 0
}

func TestGenerateLargeImport(t *testing.T) {
	requirePublicCharts(t)
	a := t.TempDir()
	b := t.TempDir()
	for _, dir := range []string{a, b} {
		if err := GenerateLargeImport(t.Context(), dir, 17, 2); err != nil {
			t.Fatal(err)
		}
	}
	first, err := os.ReadFile(filepath.Join(a, "import-000000.dng"))
	if err != nil {
		t.Fatal(err)
	}
	second, err := os.ReadFile(filepath.Join(a, "import-000001.dng"))
	if err != nil {
		t.Fatal(err)
	}
	same, err := os.ReadFile(filepath.Join(b, "import-000000.dng"))
	if err != nil {
		t.Fatal(err)
	}
	source, err := os.ReadFile("files/chart-5500k.dng")
	if err != nil {
		t.Fatal(err)
	}
	root := binary.LittleEndian.Uint32(source[4:])
	meta := testIFDValue(t, source, root, 305)
	strip := testIFDValue(t, source, root, 273)
	if !bytes.Equal(first, same) || bytes.Equal(first, second) || bytes.Equal(first[meta:meta+16], source[meta:meta+16]) || bytes.Equal(first[strip:], source[strip:]) {
		t.Fatal("expected reproducible imports with changed metadata and pixels")
	}
}

func TestGenerateSequence(t *testing.T) {
	requirePublicCharts(t)
	for _, tc := range []struct {
		kind SequenceKind
		ev   [3]int
	}{{Burst, [3]int{0, 0, 0}}, {Bracket, [3]int{-2, 0, 2}}} {
		seq, err := GenerateSequence(t.TempDir(), 42, tc.kind)
		if err != nil {
			t.Fatal(err)
		}
		other, err := GenerateSequence(t.TempDir(), 42, tc.kind)
		if err != nil {
			t.Fatal(err)
		}
		if len(seq) != 3 || len(other) != 3 {
			t.Fatal("expected three frames")
		}
		for i, f := range seq {
			if f.EV != tc.ev[i] || f.Shift.X != 2*(i-1) || f.MovingPatch.Min.X != 24+6*i || f.Tags[0] != string(tc.kind) || f.ShutterSeconds != other[i].ShutterSeconds {
				t.Fatalf("unexpected frame truth: %+v", f)
			}
		}
	}
}

func TestSequenceExposureAndMotionInFile(t *testing.T) {
	requirePublicCharts(t)
	dir := t.TempDir()
	seq, err := GenerateSequence(dir, 42, Bracket)
	if err != nil {
		t.Fatal(err)
	}
	first, err := os.ReadFile(filepath.Join(dir, "bracket-00.arw"))
	if err != nil {
		t.Fatal(err)
	}
	middle, err := os.ReadFile(filepath.Join(dir, "bracket-01.arw"))
	if err != nil {
		t.Fatal(err)
	}
	last, err := os.ReadFile(filepath.Join(dir, "bracket-02.arw"))
	if err != nil {
		t.Fatal(err)
	}
	for i, b := range [][]byte{first, middle, last} {
		root := binary.LittleEndian.Uint32(b[4:])
		exif := testIFDValue(t, b, root, 34665)
		shutter := testIFDValue(t, b, exif, 33434)
		num := binary.LittleEndian.Uint32(b[shutter:])
		den := binary.LittleEndian.Uint32(b[shutter+4:])
		if float64(num)/float64(den) != seq[i].ShutterSeconds {
			t.Fatalf("frame %d EXIF exposure differs from ground truth", i)
		}
		if got, want := sequencePixel(t, b, seq[i].MovingPatch.Min), 3800*100/int(den); got != want {
			t.Fatalf("frame %d patch sample=%d want %d", i, got, want)
		}
	}
	for _, point := range []image.Point{{X: 10, Y: 10}, {X: 60, Y: 60}, {X: 52, Y: 14}} {
		reference := sequencePixel(t, middle, point)
		if got := sequencePixel(t, first, point.Add(seq[0].Shift)); got != max(1, reference/4) {
			t.Errorf("low exposure / shift at %v: got %d for baseline %d", point, got, reference)
		}
		if got := sequencePixel(t, last, point.Add(seq[2].Shift)); got != min(16383, reference*4) {
			t.Errorf("high exposure / shift at %v: got %d for baseline %d", point, got, reference)
		}
	}
}

func sequencePixel(t *testing.T, b []byte, p image.Point) int {
	t.Helper()
	ifd := testIFDValue(t, b, binary.LittleEndian.Uint32(b[4:]), 330)
	strip := testIFDValue(t, b, ifd, 273)
	width := int(testIFDValue(t, b, ifd, 256))
	return int(binary.LittleEndian.Uint16(b[int(strip)+2*(p.Y*width+p.X):]))
}

func requirePublicCharts(t *testing.T) {
	t.Helper()
	if os.Getenv("YEUTA_CHECK_QUICK") != "1" {
		return
	}
	for _, name := range chartNames {
		data, err := publicCharts.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		if bytes.HasPrefix(data, []byte("version https://git-lfs.github.com/spec/v1\n")) {
			t.Skip("run just fixtures to fetch public charts")
		}
	}
}
