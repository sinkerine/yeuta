package e2e

import (
	"embed"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"testing"
)

//go:embed testdata/*.png
var testScreensFS embed.FS

func loadTestPNG(t *testing.T, name string) image.Image {
	t.Helper()
	f, err := testScreensFS.Open(filepath.Join("testdata", name))
	if err != nil {
		t.Fatalf("open testdata/%s: %v", name, err)
	}
	defer func() { _ = f.Close() }()
	img, err := png.Decode(f)
	if err != nil {
		t.Fatalf("decode testdata/%s: %v", name, err)
	}
	return img
}

func TestExactPhraseMatching(t *testing.T) {
	cases := []struct {
		name   string
		text   string
		phrase string
		want   bool
	}{
		{name: "connected_exact", text: "Connected", phrase: "Connected", want: true},
		{name: "connected_rejects_disconnected", text: "Disconnected", phrase: "Connected", want: false},
		{name: "connected_rejects_reconnecting", text: "Reconnecting", phrase: "Connected", want: false},
		{name: "connected_rejects_connecting", text: "Connecting to server...", phrase: "Connected", want: false},
		{name: "reconnecting_exact", text: "Reconnecting", phrase: "Reconnecting", want: true},
		{name: "reconnecting_rejects_connected", text: "Connected", phrase: "Reconnecting", want: false},
		{name: "500_applied_exact", text: "Batch complete: 500 applied, 0 skipped", phrase: "500 applied", want: true},
		{name: "500_applied_rejects_1500", text: "Batch complete: 1500 applied, 0 skipped", phrase: "500 applied", want: false},
		{name: "500_applied_rejects_5000", text: "5000 applied", phrase: "500 applied", want: false},
		{name: "1_photos_exact", text: "Filters 1 photos", phrase: "1 photos", want: true},
		{name: "1_photos_rejects_11", text: "Filters 11 photos", phrase: "1 photos", want: false},
		{name: "1_photos_rejects_1001", text: "Filters 1001 photos", phrase: "1 photos", want: false},
		{name: "1_skipped_exact", text: "499 applied · 1 skipped", phrase: "1 skipped", want: true},
		{name: "1_skipped_rejects_11", text: "489 applied · 11 skipped", phrase: "1 skipped", want: false},
		{name: "500_selected_exact", text: "Hide batch actions 500 selected Undo", phrase: "500 selected", want: true},
		{name: "500_selected_rejects_1500", text: "Hide batch actions 1500 selected Undo", phrase: "500 selected", want: false},
		{name: "add_tag_with_pipe_border", text: "| Add tag | Remove tag", phrase: "Add tag", want: true},
		{name: "add_tag_rejects_add_tagging", text: "Add tagging", phrase: "Add tag", want: false},
		{name: "sidebar_checkmark_folder", text: "✓ library/batch", phrase: "library/batch", want: true},
		{name: "filename_exact", text: "Skipped: batch-0000.arw", phrase: "batch-0000.arw", want: true},
		{name: "filename_rejects_prefix", text: "Skipped: 1batch-0000.arw", phrase: "batch-0000.arw", want: false},
		{name: "cross_line_no_match", text: "Add\ntag", phrase: "Add tag", want: false},
		{name: "hyphen_wrapped_profile_cam", text: "Camera profile: e2e-\nsynthetic-camera", phrase: "e2e-synthetic-camera", want: true},
		{name: "hyphen_wrapped_profile_lens", text: "Lens profile: e2e-synthetic-\nlens", phrase: "e2e-synthetic-lens", want: true},
		{name: "hyphen_wrapped_rejects_wrong_id", text: "Camera profile: e2e-\nsynthetic-camera2", phrase: "e2e-synthetic-camera", want: false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res := ocrResult{Text: tc.text}
			if got := res.hasExactPhrase(tc.phrase); got != tc.want {
				t.Fatalf("hasExactPhrase(%q) on %q = %v, want %v", tc.phrase, tc.text, got, tc.want)
			}
		})
	}
}

func TestFindPhraseRejectsPartialWordMatches(t *testing.T) {
	res := ocrResult{
		Words: []ocrWord{
			{Text: "Disconnected", X: 900, Y: 10, W: 80, H: 16, LineKey: "1:1:1"},
			{Text: "1500", X: 220, Y: 120, W: 40, H: 16, LineKey: "1:2:1"},
			{Text: "applied", X: 265, Y: 120, W: 50, H: 16, LineKey: "1:2:1"},
			{Text: "|", X: 320, Y: 235, W: 4, H: 16, LineKey: "1:3:1"},
			{Text: "Add", X: 330, Y: 235, W: 28, H: 16, LineKey: "1:3:1"},
			{Text: "tag", X: 362, Y: 235, W: 24, H: 16, LineKey: "1:3:1"},
		},
	}
	if _, _, _, _, ok := res.findPhrase("Connected"); ok {
		t.Fatal("findPhrase('Connected') must not match 'Disconnected'")
	}
	if _, _, _, _, ok := res.findPhrase("500 applied"); ok {
		t.Fatal("findPhrase('500 applied') must not match '1500 applied'")
	}
	x, y, w, h, ok := res.findPhrase("Add tag")
	if !ok {
		t.Fatal("findPhrase('Add tag') should match '| Add tag'")
	}
	if x != 330 || y != 235 || w != 56 || h != 16 {
		t.Fatalf("unexpected bbox (%d,%d,%d,%d)", x, y, w, h)
	}
}

func TestSavedScreenLocatorRegression(t *testing.T) {
	type check struct {
		region uiRegion
		label  string
	}
	screens := []struct {
		file      string
		mustFind  []check
		mustMatch []check
		mustNot   []check
		wantClick []struct {
			region uiRegion
			label  string
			minX   int
			maxX   int
			minY   int
			maxY   int
		}
	}{
		{
			file: "chromium_batch_500.png",
			mustFind: []check{
				{regionStatus, "Connected"},
				{regionFilterBar, "Filters"},
				{regionFilterBar, "500 photos"},
				{regionBatchPanel, "Hide batch actions"},
				{regionBatchPanel, "500 selected"},
				{regionBatchPanel, "Undo"},
				{regionBatchPanel, "Redo"},
				{regionBatchPanel, "Set rating"},
				{regionBatchPanel, "Add tag"},
				{regionBatchPanel, "Remove tag"},
				{regionGridToolbar, "Select all"},
				{regionSidebar, "All photos"},
				{regionSidebar, "library/batch"},
				{regionSidebar, "View equipment"},
				{regionDetails, "Photo"},
			},
			mustNot: []check{
				{regionStatus, "Disconnected"},
				{regionStatus, "Reconnecting"},
				{regionFilterBar, "1500 photos"},
				{regionBatchPanel, "1500 selected"},
				{regionBatchPanel, "12 selected"},
			},
			wantClick: []struct {
				region uiRegion
				label  string
				minX   int
				maxX   int
				minY   int
				maxY   int
			}{
				// Verify Add tag translates back to full-image coordinates inside the visible button.
				{regionBatchPanel, "Add tag", 320, 430, 225, 270},
			},
		},
		{
			file: "desktop_1001.png",
			mustFind: []check{
				{regionStatus, "Connected"},
				{regionFilterBar, "Filters"},
				{regionFilterBar, "1001 photos"},
				{regionBatchPanel, "Batch actions"},
				{regionBatchPanel, "1 selected"},
				{regionBatchPanel, "Undo"},
				{regionGridToolbar, "Select all"},
				{regionSidebar, "All photos"},
				{regionSidebar, "library/batch"},
				{regionSidebar, "View equipment"},
				{regionDetails, "Photo"},
				{regionDetails, "SONY"},
			},
			mustNot: []check{
				{regionStatus, "Reconnecting"},
				{regionFilterBar, "1 photos"},
				{regionFilterBar, "1000 photos"},
			},
		},
		{
			file: "firefox_1001.png",
			mustFind: []check{
				{regionStatus, "Connected"},
				{regionFilterBar, "Filters"},
				{regionFilterBar, "1001 photos"},
				{regionBatchPanel, "Batch actions"},
				{regionBatchPanel, "1 selected"},
				{regionBatchPanel, "Undo"},
				{regionGridToolbar, "Select all"},
				{regionSidebar, "All photos"},
				{regionSidebar, "library/batch"},
				{regionSidebar, "View equipment"},
				{regionDetails, "Photo"},
				{regionDetails, "SONY"},
			},
			mustNot: []check{
				{regionStatus, "Reconnecting"},
				{regionFilterBar, "1 photos"},
				{regionFilterBar, "1000 photos"},
			},
		},
		{
			file: "firefox_batch_12.png",
			mustFind: []check{
				{regionStatus, "Connected"},
				{regionFilterBar, "Filters"},
				{regionFilterBar, "12 photos"},
				{regionBatchPanel, "Hide batch actions"},
				{regionBatchPanel, "12 selected"},
				{regionBatchPanel, "Undo"},
				{regionBatchPanel, "Redo"},
				{regionBatchPanel, "Set rating"},
				{regionBatchPanel, "Add tag"},
				{regionBatchPanel, "Remove tag"},
				{regionGridToolbar, "Select all"},
				{regionSidebar, "All photos"},
				{regionSidebar, "library/batch"},
				{regionSidebar, "View equipment"},
				{regionDetails, "Photo"},
			},
			mustNot: []check{
				{regionStatus, "Disconnected"},
				{regionFilterBar, "112 photos"},
				{regionBatchPanel, "500 selected"},
			},
		},
		{
			file: "chromium_details_profiles.png",
			mustFind: []check{
				{regionStatus, "Connected"},
				{regionFilterBar, "25 photos"},
				{regionSidebar, "mcp-kept"},
				{regionSidebar, "e2e-batch"},
				{regionDetails, "Photo"},
				{regionDetails, "SONY"},
			},
			mustMatch: []check{
				{regionDetails, "e2e-synthetic-camera"},
				{regionDetails, "e2e-synthetic-lens"},
			},
			mustNot: []check{
				{regionStatus, "Disconnected"},
				{regionFilterBar, "125 photos"},
			},
		},
	}

	for _, sc := range screens {
		t.Run(sc.file, func(t *testing.T) {
			t.Parallel()
			img := loadTestPNG(t, sc.file)
			for _, c := range sc.mustFind {
				x, y, w, h, res, ok, err := locatePhraseInRegion(img, c.region, c.label)
				if err != nil {
					t.Fatalf("locate %q in %s: %v", c.label, c.region, err)
				}
				if !ok {
					t.Errorf("failed to locate %q in region %s (last OCR=%q)", c.label, c.region, compactText(res.Text))
					continue
				}
				if w <= 0 || h <= 0 || !image.Pt(x+w/2, y+h/2).In(img.Bounds()) {
					t.Errorf("invalid bbox (%d,%d,%d,%d) for %q in %s", x, y, w, h, c.label, c.region)
				}
			}
			for _, c := range sc.mustMatch {
				res, ok, err := matchTextInRegion(img, c.region, c.label)
				if err != nil {
					t.Fatalf("match %q in %s: %v", c.label, c.region, err)
				}
				if !ok {
					t.Errorf("failed to match %q in region %s (last OCR=%q)", c.label, c.region, compactText(res.Text))
				}
			}
			for _, c := range sc.mustNot {
				_, ok, err := matchTextInRegion(img, c.region, c.label)
				if err != nil {
					t.Fatalf("match %q in %s: %v", c.label, c.region, err)
				}
				if ok {
					t.Errorf("unexpectedly matched %q in region %s", c.label, c.region)
				}
			}
			for _, wc := range sc.wantClick {
				x, y, w, h, _, ok, err := locatePhraseInRegion(img, wc.region, wc.label)
				if err != nil || !ok {
					t.Fatalf("locate %q in %s failed: ok=%v err=%v", wc.label, wc.region, ok, err)
				}
				cx, cy := x+w/2, y+h/2
				if cx < wc.minX || cx > wc.maxX || cy < wc.minY || cy > wc.maxY {
					t.Fatalf("%q click center (%d,%d) outside expected button [%d..%d, %d..%d]",
						wc.label, cx, cy, wc.minX, wc.maxX, wc.minY, wc.maxY)
				}
			}
		})
	}
}

func TestParseCellSummary(t *testing.T) {
	cases := []struct {
		raw        string
		wantRating int
		wantFlag   string
		wantOK     bool
	}{
		{"3 *", 3, "", true},
		{"4 * · pick", 4, "pick", true},
		{"0 * · reject", 0, "reject", true},
		{"no rating", -1, "", false},
	}
	for _, tc := range cases {
		r, f, ok := parseCellSummary(tc.raw)
		if ok != tc.wantOK || r != tc.wantRating || f != tc.wantFlag {
			t.Fatalf("parseCellSummary(%q) = (%d, %q, %v), want (%d, %q, %v)",
				tc.raw, r, f, ok, tc.wantRating, tc.wantFlag, tc.wantOK)
		}
	}
}

func TestResourceMonitorSamplesMemoryAndDisk(t *testing.T) {
	dir := t.TempDir()
	extraDir := t.TempDir()
	data := make([]byte, 2<<20)
	for i := range data {
		data[i] = byte(i)
	}
	if err := os.WriteFile(filepath.Join(dir, "sample.bin"), data, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(extraDir, "extra.bin"), data[:1<<20], 0600); err != nil {
		t.Fatal(err)
	}
	mon := startResourceMonitor(dir)
	mon.addDir(extraDir)
	snap := mon.stopAndReport(t)
	if snap.TreeRSSBytes <= 0 || snap.TreeProcCount < 1 {
		t.Fatalf("expected positive tree RSS and proc count, got %+v", snap)
	}
	if snap.RunLogicalBytes < 3<<20 || snap.RunDiskBytes <= 0 {
		t.Fatalf("expected >= 3 MiB logical and > 0 disk bytes, got %+v", snap)
	}
}
