package e2e

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"image"
	"image/draw"
	"image/png"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

type uiRegion string

const (
	regionFull        uiRegion = "full"
	regionHeader      uiRegion = "header"
	regionStatus      uiRegion = "status"
	regionSidebar     uiRegion = "sidebar"
	regionCenter      uiRegion = "center"
	regionFilterBar   uiRegion = "filter_bar"
	regionBatchPanel  uiRegion = "batch_panel"
	regionUploadPanel uiRegion = "upload_panel"
	regionGridToolbar uiRegion = "grid_toolbar"
	regionDetails     uiRegion = "details"
)

type ocrWord struct {
	Text    string
	X, Y    int
	W, H    int
	LineKey string
}

type ocrResult struct {
	Words    []ocrWord
	Text     string
	Duration time.Duration
}

// regionRect returns the bounded image rectangle for a logical UI region,
// derived from ui/app.go's responsive shell breakpoints.
func regionRect(bounds image.Rectangle, region uiRegion) image.Rectangle {
	w, h := bounds.Dx(), bounds.Dy()
	if w <= 0 || h <= 0 {
		return bounds
	}
	sidebarW := 184
	detailsW := 234
	if w < 940 {
		sidebarW = 152
		detailsW = 158
	}
	centerLeft := max(0, sidebarW-4)
	centerRight := max(centerLeft+1, w-detailsW+4)

	var r image.Rectangle
	switch region {
	case regionHeader:
		r = image.Rect(0, 0, w, min(h, 68))
	case regionStatus:
		r = image.Rect(max(0, w-280), 0, w, min(h, 68))
	case regionSidebar:
		r = image.Rect(0, 44, min(w, sidebarW+16), h)
	case regionDetails:
		r = image.Rect(max(0, w-detailsW-16), 44, w, h)
	case regionCenter:
		r = image.Rect(centerLeft, 44, centerRight, h)
	case regionFilterBar:
		r = image.Rect(centerLeft, 44, centerRight, min(h, 360))
	case regionBatchPanel:
		r = image.Rect(centerLeft, 80, centerRight, min(h, 520))
	case regionUploadPanel:
		r = image.Rect(centerLeft, 80, centerRight, min(h, 500))
	case regionGridToolbar:
		r = image.Rect(centerLeft, 80, centerRight, min(h, 500))
	default:
		r = image.Rect(0, 0, w, h)
	}
	return r.Add(bounds.Min).Intersect(bounds)
}

func cropImage(src image.Image, rect image.Rectangle) image.Image {
	b := src.Bounds()
	r := rect.Intersect(b)
	if r.Empty() {
		return image.NewRGBA(image.Rect(0, 0, 1, 1))
	}
	dst := image.NewRGBA(image.Rect(0, 0, r.Dx(), r.Dy()))
	draw.Draw(dst, dst.Bounds(), src, r.Min, draw.Src)
	return dst
}

func upscaleImage(src image.Image, factor int) *image.RGBA {
	if factor <= 1 {
		b := src.Bounds()
		dst := image.NewRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
		draw.Draw(dst, dst.Bounds(), src, b.Min, draw.Src)
		return dst
	}
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	// Convert to RGBA once for fast direct slice access.
	rgba := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.Draw(rgba, rgba.Bounds(), src, b.Min, draw.Src)
	dst := image.NewRGBA(image.Rect(0, 0, w*factor, h*factor))
	for y := range h {
		srcRow := y * rgba.Stride
		for x := range w {
			si := srcRow + x*4
			r, g, bl, a := rgba.Pix[si], rgba.Pix[si+1], rgba.Pix[si+2], rgba.Pix[si+3]
			for dy := range factor {
				dstRow := (y*factor + dy) * dst.Stride
				for dx := range factor {
					di := dstRow + (x*factor+dx)*4
					dst.Pix[di] = r
					dst.Pix[di+1] = g
					dst.Pix[di+2] = bl
					dst.Pix[di+3] = a
				}
			}
		}
	}
	return dst
}

func runOCR(img image.Image, scale int, psm, whitelist string) (ocrResult, error) {
	start := time.Now()
	if img == nil {
		return ocrResult{}, fmt.Errorf("nil image for OCR")
	}
	scaled := upscaleImage(img, scale)
	var buf bytes.Buffer
	if err := png.Encode(&buf, scaled); err != nil {
		return ocrResult{}, fmt.Errorf("encode OCR PNG: %w", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	args := []string{"stdin", "stdout", "--psm", psm, "-l", "eng"}
	if whitelist != "" {
		args = append(args, "-c", "tessedit_char_whitelist="+whitelist)
	}
	args = append(args, "tsv")
	cmd := exec.CommandContext(ctx, "tesseract", args...)
	cmd.Env = append(os.Environ(), "OMP_THREAD_LIMIT=1")
	cmd.Stdin = &buf
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return ocrResult{}, fmt.Errorf("tesseract failed: %w (%s)", err, strings.TrimSpace(stderr.String()))
	}

	var words []ocrWord
	var lines []string
	var curLineKey string
	var curLineWords []string
	flushLine := func() {
		if len(curLineWords) > 0 {
			lines = append(lines, strings.Join(curLineWords, " "))
			curLineWords = nil
		}
	}

	sc := bufio.NewScanner(&stdout)
	first := true
	for sc.Scan() {
		row := sc.Text()
		if first {
			first = false
			continue
		}
		cols := strings.Split(row, "\t")
		if len(cols) < 12 {
			continue
		}
		text := strings.TrimSpace(cols[11])
		if text == "" {
			continue
		}
		left, _ := strconv.Atoi(cols[6])
		top, _ := strconv.Atoi(cols[7])
		width, _ := strconv.Atoi(cols[8])
		height, _ := strconv.Atoi(cols[9])
		lineKey := cols[2] + ":" + cols[3] + ":" + cols[4]
		if lineKey != curLineKey {
			flushLine()
			curLineKey = lineKey
		}
		curLineWords = append(curLineWords, text)
		words = append(words, ocrWord{
			Text:    text,
			X:       left / scale,
			Y:       top / scale,
			W:       max(1, width/scale),
			H:       max(1, height/scale),
			LineKey: lineKey,
		})
	}
	flushLine()
	return ocrResult{
		Words:    words,
		Text:     strings.Join(lines, "\n"),
		Duration: time.Since(start),
	}, nil
}

func offsetOCRResult(res ocrResult, offset image.Point) ocrResult {
	if offset.X == 0 && offset.Y == 0 {
		return res
	}
	out := ocrResult{
		Words:    make([]ocrWord, len(res.Words)),
		Text:     res.Text,
		Duration: res.Duration,
	}
	for i, w := range res.Words {
		w.X += offset.X
		w.Y += offset.Y
		out.Words[i] = w
	}
	return out
}

const tokenTrimCutset = ".,:;!?()[]{}\"'`<>|✓·•+*~—–"

func normalizeToken(s string) string {
	return strings.ToLower(strings.Trim(s, tokenTrimCutset))
}

func tokenizeExact(s string) []string {
	fields := strings.Fields(s)
	out := make([]string, 0, len(fields))
	for _, f := range fields {
		tok := normalizeToken(f)
		if tok != "" {
			out = append(out, tok)
		}
	}
	return out
}

// hasExactPhrase checks that phrase appears as an exact contiguous sequence of
// whole tokens on a single logical line (rejoining hyphen-wrapped lines such
// as "e2e-\nsynthetic-camera" in narrow panels). Unlike substring matching,
// "Connected" never matches "Disconnected" and "500 applied" never matches
// "1500 applied".
func (r ocrResult) hasExactPhrase(phrase string) bool {
	want := tokenizeExact(phrase)
	if len(want) == 0 {
		return false
	}
	if len(r.Words) > 0 {
		if _, _, _, _, ok := r.findPhrase(phrase); ok {
			return true
		}
	}
	rawLines := strings.Split(r.Text, "\n")
	logicalLines := make([]string, 0, len(rawLines))
	for _, raw := range rawLines {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			continue
		}
		if len(logicalLines) > 0 && strings.HasSuffix(logicalLines[len(logicalLines)-1], "-") {
			logicalLines[len(logicalLines)-1] += trimmed
		} else {
			logicalLines = append(logicalLines, trimmed)
		}
	}
	for _, line := range logicalLines {
		tokens := tokenizeExact(line)
		if matchTokenSequence(tokens, want) {
			return true
		}
	}
	return false
}

func matchTokenSequence(haystack, needle []string) bool {
	if len(needle) == 0 || len(haystack) < len(needle) {
		return false
	}
	for i := 0; i <= len(haystack)-len(needle); i++ {
		matched := true
		for j, wt := range needle {
			if haystack[i+j] != wt {
				matched = false
				break
			}
		}
		if matched {
			return true
		}
	}
	return false
}

// findPhrase locates a multi-word phrase as exact whole tokens on a single OCR
// line and returns its bounding box in image coordinates.
func (r ocrResult) findPhrase(phrase string) (x, y, w, h int, ok bool) {
	want := tokenizeExact(phrase)
	if len(want) == 0 {
		return 0, 0, 0, 0, false
	}
	// Group words by LineKey preserving order, skipping pure-punctuation words
	// (such as a standalone "✓" or "|" button glyph) so "✓ library/batch"
	// matches "library/batch" cleanly without allowing partial-word matches.
	type indexedWord struct {
		tok  string
		word ocrWord
	}
	var lineWords []indexedWord
	var curLine string
	checkLine := func() (int, int, int, int, bool) {
		if len(lineWords) < len(want) {
			return 0, 0, 0, 0, false
		}
		for i := 0; i <= len(lineWords)-len(want); i++ {
			matched := true
			for j, wt := range want {
				if lineWords[i+j].tok != wt {
					matched = false
					break
				}
			}
			if matched {
				minX, minY := lineWords[i].word.X, lineWords[i].word.Y
				maxX, maxY := minX+lineWords[i].word.W, minY+lineWords[i].word.H
				for j := 1; j < len(want); j++ {
					wObj := lineWords[i+j].word
					minX = min(minX, wObj.X)
					minY = min(minY, wObj.Y)
					maxX = max(maxX, wObj.X+wObj.W)
					maxY = max(maxY, wObj.Y+wObj.H)
				}
				return minX, minY, maxX - minX, maxY - minY, true
			}
		}
		return 0, 0, 0, 0, false
	}
	for _, wObj := range r.Words {
		if wObj.LineKey != curLine {
			if x, y, w, h, ok := checkLine(); ok {
				return x, y, w, h, true
			}
			lineWords = lineWords[:0]
			curLine = wObj.LineKey
		}
		tok := normalizeToken(wObj.Text)
		if tok == "" {
			continue
		}
		lineWords = append(lineWords, indexedWord{tok: tok, word: wObj})
	}
	return checkLine()
}

// runRegionOCR runs OCR on a bounded rectangle of img and translates word
// coordinates back into img's coordinate space.
func runRegionOCR(img image.Image, rect image.Rectangle, scale int, psm string) (ocrResult, error) {
	r := rect.Intersect(img.Bounds())
	if r.Empty() {
		return ocrResult{}, fmt.Errorf("empty OCR crop rect %v for bounds %v", rect, img.Bounds())
	}
	res, err := runOCR(cropImage(img, r), scale, psm, "")
	if err != nil {
		return ocrResult{}, err
	}
	return offsetOCRResult(res, r.Min), nil
}

// locatePhraseInRegion finds phrase inside a bounded UI region using multiple
// page segmentation modes and overlapping horizontal bands when needed.
// Returned coordinates are in full-image coordinates.
func locatePhraseInRegion(img image.Image, region uiRegion, phrase string) (x, y, w, h int, res ocrResult, ok bool, err error) {
	rect := regionRect(img.Bounds(), region)
	var totalDur time.Duration
	var lastRes ocrResult

	tryRect := func(r image.Rectangle, scale int, psm string) (int, int, int, int, ocrResult, bool, error) {
		got, err := runRegionOCR(img, r, scale, psm)
		if err != nil {
			return 0, 0, 0, 0, ocrResult{}, false, err
		}
		totalDur += got.Duration
		lastRes = got
		if x, y, w, h, found := got.findPhrase(phrase); found {
			got.Duration = totalDur
			return x, y, w, h, got, true, nil
		}
		return 0, 0, 0, 0, got, false, nil
	}

	// Pass 1 & 2: bounded region at 3x with PSM 6 (block) then PSM 11 (sparse).
	for _, psm := range []string{"6", "11"} {
		if x, y, w, h, got, found, err := tryRect(rect, 3, psm); err != nil {
			return 0, 0, 0, 0, ocrResult{}, false, err
		} else if found {
			return x, y, w, h, got, true, nil
		}
	}

	// Pass 3: overlapping tight horizontal bands inside the region isolate
	// single UI control rows (such as "[e2e-batch] [Add tag] [Remove tag]")
	// without mixing adjacent rows or noisy photo thumbnails.
	const bandH = 48
	const stepY = 28
	if rect.Dy() > bandH {
		for y0 := rect.Min.Y; y0 < rect.Max.Y; y0 += stepY {
			y1 := min(rect.Max.Y, y0+bandH)
			band := image.Rect(rect.Min.X, y0, rect.Max.X, y1)
			if x, y, w, h, got, found, err := tryRect(band, 3, "6"); err != nil {
				return 0, 0, 0, 0, ocrResult{}, false, err
			} else if found {
				return x, y, w, h, got, true, nil
			}
			if y1 == rect.Max.Y {
				break
			}
		}
	}

	lastRes.Duration = totalDur
	return 0, 0, 0, 0, lastRes, false, nil
}

// matchTextInRegion verifies that phrase appears as an exact token sequence
// inside the specified bounded UI region.
func matchTextInRegion(img image.Image, region uiRegion, phrase string) (ocrResult, bool, error) {
	rect := regionRect(img.Bounds(), region)
	var totalDur time.Duration
	var lastRes ocrResult

	tryRect := func(r image.Rectangle, scale int, psm string) (ocrResult, bool, error) {
		got, err := runRegionOCR(img, r, scale, psm)
		if err != nil {
			return ocrResult{}, false, err
		}
		totalDur += got.Duration
		lastRes = got
		if got.hasExactPhrase(phrase) {
			got.Duration = totalDur
			return got, true, nil
		}
		return got, false, nil
	}

	for _, psm := range []string{"6", "11"} {
		if got, ok, err := tryRect(rect, 3, psm); err != nil {
			return ocrResult{}, false, err
		} else if ok {
			return got, true, nil
		}
	}

	const bandH = 88
	const stepY = 52
	if rect.Dy() > bandH && region != regionStatus && region != regionHeader {
		for y0 := rect.Min.Y; y0 < rect.Max.Y; y0 += stepY {
			y1 := min(rect.Max.Y, y0+bandH)
			band := image.Rect(rect.Min.X, y0, rect.Max.X, y1)
			if got, ok, err := tryRect(band, 3, "6"); err != nil {
				return ocrResult{}, false, err
			} else if ok {
				return got, true, nil
			}
			if y1 == rect.Max.Y {
				break
			}
		}
	}

	lastRes.Duration = totalDur
	return lastRes, false, nil
}

// parseCellSummary extracts the rating digit (0..5) and optional flag
// ("pick"/"reject") from the OCR output of a grid cell's summary strip.
func parseCellSummary(raw string) (rating int, flag string, ok bool) {
	tokens := tokenizeExact(raw)
	for _, tok := range tokens {
		switch tok {
		case "pick":
			flag = "pick"
		case "reject":
			flag = "reject"
		}
	}
	for _, tok := range tokens {
		if len(tok) == 1 && tok[0] >= '0' && tok[0] <= '5' {
			return int(tok[0] - '0'), flag, true
		}
	}
	// Fallback for OCR joining digit and star glyph without a space (e.g. "4★").
	for _, tok := range strings.Fields(strings.ToLower(raw)) {
		for _, ch := range tok {
			if ch >= '0' && ch <= '5' {
				return int(ch - '0'), flag, true
			}
		}
	}
	return -1, flag, false
}

func compactText(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > 220 {
		return s[:220] + "..."
	}
	return s
}
