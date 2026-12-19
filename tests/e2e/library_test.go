//go:build e2e

package e2e

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/sinkerine/yeuta/api"
	"github.com/sinkerine/yeuta/tests/fixtures"
)

// TestPhase1SetupTeardown proves stack setup and teardown alone (PostgreSQL,
// yeutad with bundled web client, Xvfb, desktop client, Chromium, Firefox, MCP).
func TestPhase1SetupTeardown(t *testing.T) {
	cfg := loadE2EConfig(t)
	s := startE2EStack(t, cfg)
	desktop := s.startDesktop()
	waitForClientText(s, desktop, regionStatus, "setup-desktop-connected", 25*time.Second, "Connected")

	chrome := s.startBrowser("chromium")
	if err := chrome.navigate(s.origin); err != nil {
		s.failStep("setup-chromium", "navigate to yeutad web client", err.Error())
	}
	chrome.waitCanvasReady(s)
	waitForClientText(s, chrome, regionStatus, "setup-chromium-connected", 25*time.Second, "Connected")

	firefox := s.startBrowser("firefox")
	if err := firefox.navigate(s.origin); err != nil {
		s.failStep("setup-firefox", "navigate to yeutad web client", err.Error())
	}
	firefox.waitCanvasReady(s)
	waitForClientText(s, firefox, regionStatus, "setup-firefox-connected", 25*time.Second, "Connected")

	mcpClient := mcp.NewClient(&mcp.Implementation{Name: "e2e-setup-mcp", Version: "1"}, nil)
	session, err := mcpClient.Connect(s.ctx, &mcp.StreamableClientTransport{Endpoint: s.origin + "/mcp"}, nil)
	if err != nil {
		s.failStep("setup-mcp", "connect MCP client", err.Error())
	}
	defer func() { _ = session.Close() }()

	res, err := session.CallTool(s.ctx, &mcp.CallToolParams{Name: "list_tags", Arguments: map[string]any{}})
	if err != nil || res.IsError {
		s.failStep("setup-mcp-call", "list_tags succeeds", fmt.Sprintf("err=%v isError=%v", err, res != nil && res.IsError))
	}
	s.logStep("setup-teardown", "PostgreSQL, yeutad, Xvfb, desktop, Chromium, Firefox, MCP all Connected", "all connected and OCR-verified")
}

// TestLocatorAllClientsSelectedLabels verifies that every label used by the
// journey is located inside its bounded region on all three real clients
// (desktop, Chromium, Firefox) with cfg.batchCount (12 small / 500 full)
// photos selected and the batch panel open.
func TestLocatorAllClientsSelectedLabels(t *testing.T) {
	cfg := loadE2EConfig(t)
	s := startE2EStack(t, cfg)

	desktop := s.startDesktop()
	chrome := s.startBrowser("chromium")
	if err := chrome.navigate(s.origin); err != nil {
		s.failStep("locator-chromium", "navigate to web client", err.Error())
	}
	chrome.waitCanvasReady(s)

	firefox := s.startBrowser("firefox")
	if err := firefox.navigate(s.origin); err != nil {
		s.failStep("locator-firefox", "navigate to web client", err.Error())
	}
	firefox.waitCanvasReady(s)

	waitForClientText(s, desktop, regionStatus, "locator-desktop-connected", 25*time.Second, "Connected")
	waitForClientText(s, chrome, regionStatus, "locator-chrome-connected", 25*time.Second, "Connected")
	waitForClientText(s, firefox, regionStatus, "locator-firefox-connected", 25*time.Second, "Connected")

	batchDir := filepath.Join(s.photosDir, "batch")
	if err := os.MkdirAll(batchDir, 0700); err != nil {
		t.Fatal(err)
	}
	for i := range cfg.batchCount {
		data, err := fixtures.SyntheticARW(uint64(i+1), fixtures.ValidARW)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(batchDir, fmt.Sprintf("batch-%04d.arw", i)), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	s.waitUntil("locator-seed", 60*time.Second, func() (bool, error) {
		ids, err := s.searchPhotoIDs(api.Filter{
			Version: api.FilterVersion,
			Source:  &api.FilterSource{Folder: &api.FolderRef{Root: "library", Path: "batch"}},
		})
		return len(ids) == cfg.batchCount, err
	})

	clients := []uiClient{desktop, chrome, firefox}
	labels := []struct {
		region uiRegion
		label  string
	}{
		{regionStatus, "Connected"},
		{regionFilterBar, "Filters"},
		{regionFilterBar, fmt.Sprintf("%d photos", cfg.batchCount)},
		{regionBatchPanel, "Hide batch actions"},
		{regionBatchPanel, fmt.Sprintf("%d selected", cfg.batchCount)},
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
	}

	for _, c := range clients {
		name := c.clientName()
		clickClientLabel(s, c, regionSidebar, "locator-"+name+"-folder", "library/batch")
		waitForClientText(s, c, regionFilterBar, "locator-"+name+"-count", 15*time.Second, fmt.Sprintf("%d photos", cfg.batchCount))
		clickClientLabel(s, c, regionGridToolbar, "locator-"+name+"-select-all", "Select all")
		waitForClientText(s, c, regionBatchPanel, "locator-"+name+"-selected", 15*time.Second, fmt.Sprintf("%d selected", cfg.batchCount))
		clickClientLabel(s, c, regionBatchPanel, "locator-"+name+"-open-batch", "Batch actions")
		clickClientLabel(s, c, regionBatchPanel, "locator-"+name+"-tag-input", "Tag name")
		if err := c.typeText("e2e-batch"); err != nil {
			s.failStep("locator-"+name+"-type", "type e2e-batch", err.Error())
		}
		img, err := c.capturePNG()
		if err != nil {
			s.failStep("locator-"+name+"-capture", "capture PNG", err.Error())
		}
		for _, want := range labels {
			_, _, _, _, res, ok, err := locatePhraseInRegion(img, want.region, want.label)
			if err != nil || !ok {
				s.failStep("locator-"+name+"-"+want.label,
					fmt.Sprintf("locate %q in %s on %s (%d selected)", want.label, want.region, name, cfg.batchCount),
					fmt.Sprintf("ok=%v err=%v OCR=%q", ok, err, compactText(res.Text)))
			}
		}
	}
	s.logStep("locator-all-clients",
		fmt.Sprintf("all %d journey labels located on desktop, Chromium, Firefox with %d selected", len(labels), cfg.batchCount),
		"all labels located in bounded regions on all 3 clients")
}

// TestPhase1LibraryJourney runs the complete Phase 1 E2E journey across
// quickstart scenarios 1-8, SC-007 original checksums, yeutad restart,
// 5 GB streaming web drop, and SC-016 MCP parity.
func TestPhase1LibraryJourney(t *testing.T) {
	cfg := loadE2EConfig(t)
	s := startE2EStack(t, cfg)

	desktop := s.startDesktop()
	chrome := s.startBrowser("chromium")
	if err := chrome.navigate(s.origin); err != nil {
		s.failStep("init-chromium", "navigate to web client", err.Error())
	}
	chrome.waitCanvasReady(s)

	firefox := s.startBrowser("firefox")
	if err := firefox.navigate(s.origin); err != nil {
		s.failStep("init-firefox", "navigate to web client", err.Error())
	}
	firefox.waitCanvasReady(s)

	waitForClientText(s, desktop, regionStatus, "init-desktop", 25*time.Second, "Connected")
	waitForClientText(s, chrome, regionStatus, "init-chromium", 25*time.Second, "Connected")
	waitForClientText(s, firefox, regionStatus, "init-firefox", 25*time.Second, "Connected")

	// Track every original file (ingested + uploaded) for SC-007 at the very end.
	originalChecksums := make(map[string]string)

	// Helper to seed photos when running an isolated diagnostic step.
	ensureSeeded := func(minPhotos int, withBatchFolder bool) []int64 {
		ids, err := s.searchPhotoIDs(api.Filter{Version: api.FilterVersion})
		if err != nil {
			s.failStep("seed-check", "search photos", err.Error())
		}
		batchDir := filepath.Join(s.photosDir, "batch")
		if withBatchFolder {
			if err := os.MkdirAll(batchDir, 0700); err != nil {
				s.t.Fatal(err)
			}
		}
		if len(ids) >= minPhotos {
			return ids
		}
		for i := len(ids); i < minPhotos; i++ {
			data, err := fixtures.SyntheticARW(uint64(i+1), fixtures.ValidARW)
			if err != nil {
				s.t.Fatal(err)
			}
			var rel string
			if withBatchFolder && i < cfg.batchCount {
				rel = filepath.Join("photos", "batch", fmt.Sprintf("batch-%04d.arw", i))
			} else {
				rel = filepath.Join("photos", fmt.Sprintf("seed-%04d.arw", i))
			}
			if err := os.WriteFile(filepath.Join(s.run, rel), data, 0600); err != nil {
				s.t.Fatal(err)
			}
			sum := sha256.Sum256(data)
			originalChecksums[rel] = hex.EncodeToString(sum[:])
		}
		s.waitUntil("seed photos ingested", 60*time.Second, func() (bool, error) {
			got, err := s.searchPhotoIDs(api.Filter{Version: api.FilterVersion})
			return len(got) >= minPhotos, err
		})
		ids, err = s.searchPhotoIDs(api.Filter{Version: api.FilterVersion})
		if err != nil {
			s.t.Fatal(err)
		}
		return ids
	}

	// =========================================================================
	// Scenario 1: Copy generated ARWs into watched folder; partial file stays
	// absent while incomplete, then completes and appears; open client shows
	// exact counts on screen.
	// =========================================================================
	s.runScenario("scenario1_ingest", func() {
		staging := filepath.Join(s.run, "ingest-staging")
		batchDir := filepath.Join(s.photosDir, "batch")
		if err := os.MkdirAll(staging, 0700); err != nil {
			s.t.Fatal(err)
		}
		if err := os.MkdirAll(batchDir, 0700); err != nil {
			s.t.Fatal(err)
		}

		// Write an incomplete (truncated) ARW file first; keep full bytes ready for completion.
		fullPartial, err := fixtures.SyntheticARW(999999, fixtures.ValidARW)
		if err != nil {
			s.t.Fatal(err)
		}
		partialRel := filepath.Join("photos", "partial-copy.arw")
		partialPath := filepath.Join(s.run, partialRel)
		if err := os.WriteFile(partialPath, fullPartial[:len(fullPartial)-64], 0600); err != nil {
			s.t.Fatal(err)
		}

		type stagedFile struct {
			stagingName string
			destRel     string
			fileName    string
		}
		staged := make([]stagedFile, cfg.ingestCount)
		wantNamesBefore := make([]string, 0, cfg.ingestCount)
		for i := range cfg.ingestCount {
			data, err := fixtures.SyntheticARW(uint64(i+1), fixtures.ValidARW)
			if err != nil {
				s.t.Fatal(err)
			}
			name := fmt.Sprintf("ingest-%04d.arw", i)
			if err := os.WriteFile(filepath.Join(staging, name), data, 0600); err != nil {
				s.t.Fatal(err)
			}
			destRel := filepath.Join("photos", name)
			fileName := name
			if i < cfg.batchCount {
				fileName = fmt.Sprintf("batch-%04d.arw", i)
				destRel = filepath.Join("photos", "batch", fileName)
			}
			staged[i] = stagedFile{stagingName: name, destRel: destRel, fileName: fileName}
			wantNamesBefore = append(wantNamesBefore, fileName)
			sum := sha256.Sum256(data)
			originalChecksums[destRel] = hex.EncodeToString(sum[:])
		}

		start := time.Now()
		for _, sf := range staged {
			data, err := s.root.ReadFile(filepath.Join("ingest-staging", sf.stagingName))
			if err != nil {
				s.t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(s.run, sf.destRel), data, 0600); err != nil {
				s.t.Fatal(err)
			}
		}

		// Wait for all complete files to be cataloged AND shown in the open client.
		var beforeIDs []int64
		s.waitUntil("scenario1_ingest_api", 60*time.Second, func() (bool, error) {
			ids, err := s.searchPhotoIDs(api.Filter{Version: api.FilterVersion})
			if err != nil {
				return false, err
			}
			partialIDs, err := s.searchPhotoIDs(api.Filter{
				Version: api.FilterVersion,
				Text:    &api.TextFilter{Query: "partial-copy.arw", In: []api.TextField{api.TextFileName}},
			})
			if err != nil {
				return false, err
			}
			if len(partialIDs) > 0 {
				s.failStep("scenario1_partial_absent", "0 photos matching partial-copy.arw while incomplete", fmt.Sprintf("incomplete partial-copy.arw was cataloged (ids=%v)", partialIDs))
			}
			if len(ids) == cfg.ingestCount {
				beforeIDs = ids
				return true, nil
			}
			return false, nil
		})
		elapsed := time.Since(start)

		// Verify exact set of cataloged filenames matches all staged files (and not partial-copy.arw).
		beforeSummaries := s.fetchAllSummaries("scenario1_before_summaries", beforeIDs)
		gotNamesBefore := make([]string, 0, len(beforeSummaries))
		for _, p := range beforeSummaries {
			gotNamesBefore = append(gotNamesBefore, p.FileName)
		}
		slices.Sort(wantNamesBefore)
		slices.Sort(gotNamesBefore)
		if !slices.Equal(wantNamesBefore, gotNamesBefore) {
			s.failStep("scenario1_before_filenames", fmt.Sprintf("exact %d staged filenames", len(wantNamesBefore)), fmt.Sprintf("mismatch (got %d)", len(gotNamesBefore)))
		}

		wantLabel := fmt.Sprintf("%d photos", cfg.ingestCount)
		waitForClientText(s, chrome, regionFilterBar, "scenario1_visible_before_complete", 20*time.Second, wantLabel)

		// Double-check partial-copy.arw is still absent in API before completion.
		partialBefore, err := s.searchPhotoIDs(api.Filter{
			Version: api.FilterVersion,
			Text:    &api.TextFilter{Query: "partial-copy.arw", In: []api.TextField{api.TextFileName}},
		})
		if err != nil || len(partialBefore) != 0 {
			s.failStep("scenario1_partial_absent", "0 photos matching partial-copy.arw while incomplete", fmt.Sprintf("got %v (err=%v)", partialBefore, err))
		}

		// Now complete the partial file and verify it appears in both API and open client UI.
		if err := os.WriteFile(partialPath, fullPartial, 0600); err != nil {
			s.t.Fatal(err)
		}
		partialSum := sha256.Sum256(fullPartial)
		originalChecksums[partialRel] = hex.EncodeToString(partialSum[:])

		wantAfter := cfg.ingestCount + 1
		var afterIDs []int64
		s.waitUntil("scenario1_partial_completed_api", 30*time.Second, func() (bool, error) {
			ids, err := s.searchPhotoIDs(api.Filter{Version: api.FilterVersion})
			if err != nil {
				return false, err
			}
			if len(ids) == wantAfter {
				afterIDs = ids
				return true, nil
			}
			return false, nil
		})
		afterSummaries := s.fetchAllSummaries("scenario1_after_summaries", afterIDs)
		wantNamesAfter := append(slices.Clone(wantNamesBefore), "partial-copy.arw")
		gotNamesAfter := make([]string, 0, len(afterSummaries))
		for _, p := range afterSummaries {
			gotNamesAfter = append(gotNamesAfter, p.FileName)
		}
		slices.Sort(wantNamesAfter)
		slices.Sort(gotNamesAfter)
		if !slices.Equal(wantNamesAfter, gotNamesAfter) {
			s.failStep("scenario1_after_filenames", fmt.Sprintf("exact %d filenames including partial-copy.arw", len(wantNamesAfter)), fmt.Sprintf("mismatch (got %d)", len(gotNamesAfter)))
		}
		waitForClientText(s, chrome, regionFilterBar, "scenario1_visible_after_complete", 20*time.Second, fmt.Sprintf("%d photos", wantAfter))
		_ = os.RemoveAll(staging)

		s.logStep("scenario1_ingest",
			fmt.Sprintf("%d ARWs cataloged <=60s with partial absent, then %d photos shown after partial completed", cfg.ingestCount, wantAfter),
			fmt.Sprintf("%d cataloged in %s (Chromium showed %q), then completed partial -> Chromium showed \"%d photos\" with exact filename set verified", cfg.ingestCount, elapsed.Round(time.Millisecond), wantLabel, wantAfter))
	})

	// =========================================================================
	// Scenario 2: Rate, flag AND filter with keyboard in real desktop client;
	// prove OCR distinguishes 3★ from 4★; stop yeutad -> all clients show lost
	// connection -> start yeutad -> change photo 2 in Firefox -> all 3 clients
	// show Connected, kept values, and new value.
	// =========================================================================
	s.runScenario("scenario2_cull_restart", func() {
		ids := ensureSeeded(max(cfg.ingestCount, 5), false)
		firstID := ids[0]
		secondID := ids[1]

		deskCell0 := locateGridCell(s, desktop, "scenario2_desk_cell0", 0)
		deskCell1 := locateGridCell(s, desktop, "scenario2_desk_cell1", 1)
		chromeCell0 := locateGridCell(s, chrome, "scenario2_chrome_cell0", 0)
		chromeCell1 := locateGridCell(s, chrome, "scenario2_chrome_cell1", 1)
		ffCell0 := locateGridCell(s, firefox, "scenario2_ff_cell0", 0)
		ffCell1 := locateGridCell(s, firefox, "scenario2_ff_cell1", 1)

		// Click cell 0 on desktop, rate 3 first (proving OCR distinguishes 3 from 4), then rate 4 + pick.
		if err := desktop.clickAt(deskCell0.ClickX, deskCell0.ClickY); err != nil {
			s.failStep("scenario2_desktop_click", "click cell 0 on desktop", err.Error())
		}
		if err := desktop.pressKey("3"); err != nil {
			s.failStep("scenario2_key3", "press 3 on desktop", err.Error())
		}
		raw3, ocr3 := waitForCell(s, desktop, "scenario2_ocr_proof_3star", deskCell0, 10*time.Second, 3, "")
		if err := desktop.pressKey("4"); err != nil {
			s.failStep("scenario2_key4", "press 4 on desktop", err.Error())
		}
		if err := desktop.pressKey("p"); err != nil {
			s.failStep("scenario2_keyp", "press p on desktop", err.Error())
		}
		raw4, ocr4 := waitForCell(s, desktop, "scenario2_ocr_proof_4star_pick", deskCell0, 10*time.Second, 4, "pick")

		// Verify stored state via API.
		s.waitUntil("scenario2_cull_saved", 10*time.Second, func() (bool, error) {
			res, err := s.apiClient.GetPhotoSummaries(s.ctx, api.GetPhotoSummariesRequest{PhotoIDs: []int64{firstID}})
			return err == nil && len(res.Photos) == 1 && res.Photos[0].Rating == 4 && res.Photos[0].Flag == api.FlagPick, nil
		})

		// Filter in the real desktop client using keyboard input (search text filter on photo #1's filename).
		firstMeta := s.fetchAllSummaries("scenario2_first_filename", []int64{firstID})[firstID]
		if firstMeta.FileName == "" {
			s.failStep("scenario2_first_filename", "non-empty photo #1 filename", "empty filename")
		}
		filteredIDs, err := s.searchPhotoIDs(api.Filter{
			Version: api.FilterVersion,
			Text:    &api.TextFilter{Query: firstMeta.FileName, In: []api.TextField{api.TextFileName}},
		})
		if err != nil {
			s.failStep("scenario2_filter_api", "search by filename", err.Error())
		}
		s.assertExactIDSet("scenario2_filter_exact_id", []int64{firstID}, filteredIDs)

		clickClientLabel(s, desktop, regionFilterBar, "scenario2_open_filters", "Filters")
		clickClientLabel(s, desktop, regionFilterBar, "scenario2_focus_search", "Search photos")
		if err := desktop.typeText(firstMeta.FileName); err != nil {
			s.failStep("scenario2_type_filter", "type filename filter on desktop", err.Error())
		}
		waitForClientText(s, desktop, regionFilterBar, "scenario2_filtered_count", 15*time.Second, "1 photos")
		// Clear filters so all photos return before restart.
		clickClientLabel(s, desktop, regionFilterBar, "scenario2_clear_filters", "Clear filters")
		waitForClientText(s, desktop, regionFilterBar, "scenario2_unfiltered_count", 15*time.Second, fmt.Sprintf("%d photos", len(ids)))

		// Stop yeutad and verify all 3 real clients visibly show lost connection ("Reconnecting").
		s.stopServer()
		waitForClientText(s, desktop, regionStatus, "scenario2_desktop_reconnecting", 20*time.Second, "Reconnecting")
		waitForClientText(s, chrome, regionStatus, "scenario2_chrome_reconnecting", 20*time.Second, "Reconnecting")
		waitForClientText(s, firefox, regionStatus, "scenario2_firefox_reconnecting", 20*time.Second, "Reconnecting")

		// Start yeutad and verify all 3 real clients visibly reconnect ("Connected").
		s.startServer()
		waitForClientText(s, desktop, regionStatus, "scenario2_desktop_reconnected", 25*time.Second, "Connected")
		waitForClientText(s, chrome, regionStatus, "scenario2_chrome_reconnected", 25*time.Second, "Connected")
		waitForClientText(s, firefox, regionStatus, "scenario2_firefox_reconnected", 25*time.Second, "Connected")

		// Change photo #2 (cell 1) to rating 5 in Firefox via real pointer + keyboard input.
		if err := firefox.clickAt(ffCell1.ClickX, ffCell1.ClickY); err != nil {
			s.failStep("scenario2_ff_click_cell1", "click cell 1 in Firefox", err.Error())
		}
		if err := firefox.pressKey("5"); err != nil {
			s.failStep("scenario2_ff_rate5", "press 5 in Firefox", err.Error())
		}

		// Verify all 3 real clients show kept photo #1 (4★ pick) AND new photo #2 (5★) on screen!
		waitForCell(s, desktop, "scenario2_desktop_kept_p1", deskCell0, 15*time.Second, 4, "pick")
		waitForCell(s, desktop, "scenario2_desktop_new_p2", deskCell1, 15*time.Second, 5, "")
		waitForCell(s, chrome, "scenario2_chrome_kept_p1", chromeCell0, 15*time.Second, 4, "pick")
		waitForCell(s, chrome, "scenario2_chrome_new_p2", chromeCell1, 15*time.Second, 5, "")
		waitForCell(s, firefox, "scenario2_firefox_kept_p1", ffCell0, 15*time.Second, 4, "pick")
		waitForCell(s, firefox, "scenario2_firefox_new_p2", ffCell1, 15*time.Second, 5, "")

		// Confirm stored state via API with complete summary coverage.
		check := s.fetchAllSummaries("scenario2_restart_api", []int64{firstID, secondID})
		if check[firstID].Rating != 4 || check[firstID].Flag != api.FlagPick || check[secondID].Rating != 5 {
			s.failStep("scenario2_restart_api", "photo 1=4/pick, photo 2=5", fmt.Sprintf("got p1=%+v p2=%+v", check[firstID], check[secondID]))
		}
		s.logStep("scenario2_cull_restart",
			fmt.Sprintf("OCR distinguishes 3 vs 4; desktop keyboard cull+filter; Reconnecting->Connected on all 3 clients; photo %d=4/pick kept & photo %d=5 shown on all 3", firstID, secondID),
			fmt.Sprintf("OCR read 3★=%q (%s) vs 4★+pick=%q (%s); filter->1 photos; all 3 showed Reconnecting->Connected and cell0=4/pick, cell1=5", raw3, ocr3.Round(time.Millisecond), raw4, ocr4.Round(time.Millisecond)))
	})

	// =========================================================================
	// Scenario 3: Cross-client live sync <= 1s measured on a single monotonic
	// timeline from input sent until the start of the first capture showing the
	// new value, polling both receiving clients independently for fanout, with
	// driver, capture, and OCR durations reported separately.
	// =========================================================================
	s.runScenario("scenario3_cross_client_sync", func() {
		ids := ensureSeeded(max(cfg.ingestCount, 5), false)
		firstID := ids[0]

		deskCell0 := locateGridCell(s, desktop, "scenario3_desk_cell0", 0)
		chromeCell0 := locateGridCell(s, chrome, "scenario3_chrome_cell0", 0)
		ffCell0 := locateGridCell(s, firefox, "scenario3_ff_cell0", 0)

		// Establish known starting rating 4 on all 3 clients before timing.
		if err := desktop.clickAt(deskCell0.ClickX, deskCell0.ClickY); err != nil {
			s.t.Fatal(err)
		}
		if err := desktop.pressKey("4"); err != nil {
			s.t.Fatal(err)
		}
		waitForCell(s, desktop, "scenario3_init_desktop_4", deskCell0, 10*time.Second, 4, "")
		waitForCell(s, chrome, "scenario3_init_chrome_4", chromeCell0, 10*time.Second, 4, "")
		waitForCell(s, firefox, "scenario3_init_firefox_4", ffCell0, 10*time.Second, 4, "")

		// 1. Desktop -> Chromium & Firefox (4 -> 3), polling both recipients independently.
		d2wSent := time.Now()
		if err := desktop.pressKey("3"); err != nil {
			s.failStep("scenario3_d2w_key", "press 3 on desktop", err.Error())
		}
		d2wAck := time.Now()

		var d2cRes, d2fRes syncPollResult
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			d2cRes = pollCellForSync(s.ctx, chrome, chromeCell0, 5*time.Second, 3, "", d2wSent)
			d2cRes.InputAck = d2wAck
		}()
		go func() {
			defer wg.Done()
			d2fRes = pollCellForSync(s.ctx, firefox, ffCell0, 5*time.Second, 3, "", d2wSent)
			d2fRes.InputAck = d2wAck
		}()
		wg.Wait()

		if !d2cRes.Matched {
			s.failStep("scenario3_desktop_to_chromium", "Chromium shows rating 3", fmt.Sprintf("not matched (%s, lastErr=%v)", d2cRes.summary(), d2cRes.LastErr))
		}
		if !d2fRes.Matched {
			s.failStep("scenario3_desktop_to_firefox", "Firefox shows rating 3", fmt.Sprintf("not matched (%s, lastErr=%v)", d2fRes.summary(), d2fRes.LastErr))
		}
		var timingViolations []string
		if d2cRes.deliveryToCaptureStart() > time.Second {
			timingViolations = append(timingViolations, fmt.Sprintf("d->C[%s]", d2cRes.summary()))
		}
		if d2fRes.deliveryToCaptureStart() > time.Second {
			timingViolations = append(timingViolations, fmt.Sprintf("d->F[%s]", d2fRes.summary()))
		}

		// 2. Chromium -> Desktop (3 -> 5).
		if err := chrome.clickAt(chromeCell0.ClickX, chromeCell0.ClickY); err != nil {
			s.failStep("scenario3_c2d_click", "click cell 0 in Chromium", err.Error())
		}
		c2dSent := time.Now()
		if err := chrome.pressKey("5"); err != nil {
			s.failStep("scenario3_c2d_key", "press 5 in Chromium", err.Error())
		}
		c2dAck := time.Now()
		c2dRes := pollCellForSync(s.ctx, desktop, deskCell0, 5*time.Second, 5, "", c2dSent)
		c2dRes.InputAck = c2dAck
		if !c2dRes.Matched {
			s.failStep("scenario3_chromium_to_desktop", "desktop shows rating 5", fmt.Sprintf("not matched (%s, lastErr=%v)", c2dRes.summary(), c2dRes.LastErr))
		}
		if c2dRes.deliveryToCaptureStart() > time.Second {
			timingViolations = append(timingViolations, fmt.Sprintf("C->d[%s]", c2dRes.summary()))
		}

		// 3. Firefox -> Desktop (5 -> 2).
		waitForCell(s, firefox, "scenario3_ff_saw_5", ffCell0, 5*time.Second, 5, "")
		if err := firefox.clickAt(ffCell0.ClickX, ffCell0.ClickY); err != nil {
			s.failStep("scenario3_f2d_click", "click cell 0 in Firefox", err.Error())
		}
		f2dSent := time.Now()
		if err := firefox.pressKey("2"); err != nil {
			s.failStep("scenario3_f2d_key", "press 2 in Firefox", err.Error())
		}
		f2dAck := time.Now()
		f2dRes := pollCellForSync(s.ctx, desktop, deskCell0, 5*time.Second, 2, "", f2dSent)
		f2dRes.InputAck = f2dAck
		if !f2dRes.Matched {
			s.failStep("scenario3_firefox_to_desktop", "desktop shows rating 2", fmt.Sprintf("not matched (%s, lastErr=%v)", f2dRes.summary(), f2dRes.LastErr))
		}
		if f2dRes.deliveryToCaptureStart() > time.Second {
			timingViolations = append(timingViolations, fmt.Sprintf("F->d[%s]", f2dRes.summary()))
		}

		if len(timingViolations) > 0 {
			s.failStep("scenario3_delivery_limit",
				"all receiving clients delivery_to_capture <= 1s",
				strings.Join(timingViolations, " | "))
		}

		// Confirm final stored rating 2 via API.
		finalCheck := s.fetchAllSummaries("scenario3_api_final", []int64{firstID})
		if finalCheck[firstID].Rating != 2 {
			s.failStep("scenario3_api_final", "photo 1 rating=2", fmt.Sprintf("got %+v", finalCheck[firstID]))
		}
		s.logStep("scenario3_cross_client_sync",
			fmt.Sprintf("desktop->Chromium, desktop->Firefox, Chromium->desktop, Firefox->desktop all delivery_to_capture <= 1s on monotonic timeline (measuring resolution=%s)", syncCaptureInterval),
			fmt.Sprintf("d->C[%s] | d->F[%s] | C->d[%s] | F->d[%s]",
				d2cRes.summary(), d2fRes.summary(), c2dRes.summary(), f2dRes.summary()))
	})

	// =========================================================================
	// Scenario 4: In the real UI, select batchCount (500 full / 12 small) photos
	// in library/batch, batch rate + batch tag + undo twice; then repeat
	// with a conflicting edit from desktop client -> Undo in Chromium keeps the
	// conflicting photo, lists it on screen by file name, and reverses all others.
	// =========================================================================
	s.runScenario("scenario4_batch_undo_conflict", func() {
		_ = ensureSeeded(cfg.batchCount, true)

		// Filter to library/batch in Chromium via sidebar click.
		clickClientLabel(s, chrome, regionSidebar, "scenario4_chrome_folder", "library/batch")
		waitForClientText(s, chrome, regionFilterBar, "scenario4_chrome_folder_count", 15*time.Second, fmt.Sprintf("%d photos", cfg.batchCount))

		// Read exact batch photo IDs and baseline ratings via API for verification.
		folderFilter := api.Filter{
			Version: api.FilterVersion,
			Source:  &api.FilterSource{Folder: &api.FolderRef{Root: "library", Path: "batch"}},
		}
		batchIDs, err := s.searchPhotoIDs(folderFilter)
		if err != nil || len(batchIDs) != cfg.batchCount {
			s.failStep("scenario4_batch_ids", fmt.Sprintf("%d photos in batch-folder", cfg.batchCount), fmt.Sprintf("got %d err=%v", len(batchIDs), err))
		}
		// Seed a known non-zero baseline rating (3) outside the test action so batch rating to 0 (default select) changes every photo.
		r3 := 3
		if _, err := s.apiClient.UpdatePhotos(s.ctx, api.UpdatePhotosRequest{
			TargetWriteRequest: api.TargetWriteRequest{Target: api.Target{PhotoIDs: batchIDs}},
			Rating:             &r3,
		}, 0); err != nil {
			s.t.Fatal(err)
		}
		firstSummary := s.fetchAllSummaries("scenario4_conflict_filename", []int64{batchIDs[0]})[batchIDs[0]]
		if firstSummary.FileName == "" {
			s.failStep("scenario4_conflict_filename", "non-empty conflict photo filename", "empty filename")
		}
		conflictID := batchIDs[0]
		conflictFileName := firstSummary.FileName

		// Select all in Chromium UI and open Batch actions.
		clickClientLabel(s, chrome, regionGridToolbar, "scenario4_select_all", "Select all")
		waitForClientText(s, chrome, regionBatchPanel, "scenario4_selected_label", 15*time.Second, fmt.Sprintf("%d selected", cfg.batchCount))
		clickClientLabel(s, chrome, regionBatchPanel, "scenario4_open_batch", "Batch actions")
		waitForClientText(s, chrome, regionBatchPanel, "scenario4_batch_open", 10*time.Second, "Set rating")

		// 1. Batch rate to 0 in Chromium UI.
		clickClientLabel(s, chrome, regionBatchPanel, "scenario4_set_rating", "Set rating")
		waitForClientText(s, chrome, regionBatchPanel, "scenario4_rate_applied", 20*time.Second, fmt.Sprintf("%d applied", cfg.batchCount))

		// Verify ALL batchIDs (complete ID set + summaries) have rating 0 in API.
		ratedSummaries := s.fetchAllSummaries("scenario4_verify_rate", batchIDs)
		for _, id := range batchIDs {
			if p := ratedSummaries[id]; p.Rating != 0 {
				s.failStep("scenario4_verify_rate", "all batch photos rating=0", fmt.Sprintf("photo %d rating=%d", id, p.Rating))
			}
		}

		// 2. Batch tag "e2e-batch" in Chromium UI.
		clickClientLabel(s, chrome, regionBatchPanel, "scenario4_dismiss_rate", "Dismiss batch results")
		clickClientLabel(s, chrome, regionBatchPanel, "scenario4_tag_input", "Tag name")
		if err := chrome.typeText("e2e-batch"); err != nil {
			s.failStep("scenario4_type_tag", "type e2e-batch", err.Error())
		}
		clickClientLabel(s, chrome, regionBatchPanel, "scenario4_add_tag", "Add tag")
		waitForClientText(s, chrome, regionBatchPanel, "scenario4_tag_applied", 20*time.Second, fmt.Sprintf("%d applied", cfg.batchCount))

		taggedIDs, err := s.searchPhotoIDs(api.Filter{Version: api.FilterVersion, Tag: []string{"e2e-batch"}})
		if err != nil {
			s.failStep("scenario4_verify_tag", "search photos tagged e2e-batch", err.Error())
		}
		s.assertExactIDSet("scenario4_verify_tag", batchIDs, taggedIDs)

		// 3. Undo twice in Chromium UI (first undoes tag, second undoes rating).
		clickClientLabel(s, chrome, regionBatchPanel, "scenario4_dismiss_tag", "Dismiss batch results")
		clickClientLabel(s, chrome, regionBatchPanel, "scenario4_undo_1", "Undo")
		waitForClientText(s, chrome, regionBatchPanel, "scenario4_undo_1_done", 20*time.Second, fmt.Sprintf("%d applied", cfg.batchCount))
		s.waitUntil("scenario4_verify_undo_tag", 10*time.Second, func() (bool, error) {
			got, err := s.searchPhotoIDs(api.Filter{Version: api.FilterVersion, Tag: []string{"e2e-batch"}})
			return len(got) == 0, err
		})
		afterUndoTagSummaries := s.fetchAllSummaries("scenario4_verify_undo_tag_ratings", batchIDs)
		for _, id := range batchIDs {
			if p := afterUndoTagSummaries[id]; p.Rating != 0 {
				s.failStep("scenario4_verify_undo_tag_ratings", "all batch photos remain rating=0 after tag undo", fmt.Sprintf("photo %d rating=%d", id, p.Rating))
			}
		}

		clickClientLabel(s, chrome, regionBatchPanel, "scenario4_dismiss_undo1", "Dismiss batch results")
		clickClientLabel(s, chrome, regionBatchPanel, "scenario4_undo_2", "Undo")
		waitForClientText(s, chrome, regionBatchPanel, "scenario4_undo_2_done", 20*time.Second, fmt.Sprintf("%d applied", cfg.batchCount))
		afterUndoRateSummaries := s.fetchAllSummaries("scenario4_verify_undo_rate", batchIDs)
		for _, id := range batchIDs {
			if p := afterUndoRateSummaries[id]; p.Rating != 3 {
				s.failStep("scenario4_verify_undo_rate", "all batch photos restored to rating=3", fmt.Sprintf("photo %d rating=%d", id, p.Rating))
			}
		}

		// 4. Conflict case: batch rate again in Chromium, then edit photo 0 in desktop client, then Undo in Chromium!
		clickClientLabel(s, chrome, regionBatchPanel, "scenario4_dismiss_undo2", "Dismiss batch results")
		clickClientLabel(s, chrome, regionBatchPanel, "scenario4_conflict_rate", "Set rating")
		waitForClientText(s, chrome, regionBatchPanel, "scenario4_conflict_rate_done", 20*time.Second, fmt.Sprintf("%d applied", cfg.batchCount))

		// Second real client (desktop): navigate to library/batch, click cell 0, press key 5.
		clickClientLabel(s, desktop, regionSidebar, "scenario4_desktop_folder", "library/batch")
		waitForClientText(s, desktop, regionFilterBar, "scenario4_desktop_folder_count", 15*time.Second, fmt.Sprintf("%d photos", cfg.batchCount))
		deskBatchCell0 := locateGridCell(s, desktop, "scenario4_desktop_cell0", 0)
		if err := desktop.clickAt(deskBatchCell0.ClickX, deskBatchCell0.ClickY); err != nil {
			s.failStep("scenario4_desktop_click", "click cell 0 on desktop", err.Error())
		}
		if err := desktop.pressKey("5"); err != nil {
			s.failStep("scenario4_desktop_rate5", "press 5 on desktop", err.Error())
		}
		waitForCell(s, desktop, "scenario4_desktop_shows_5", deskBatchCell0, 10*time.Second, 5, "")
		s.waitUntil("scenario4_conflict_saved", 10*time.Second, func() (bool, error) {
			res, err := s.apiClient.GetPhotoSummaries(s.ctx, api.GetPhotoSummariesRequest{PhotoIDs: []int64{conflictID}})
			return err == nil && len(res.Photos) == 1 && res.Photos[0].Rating == 5, nil
		})

		// Undo in Chromium -> must skip the conflicting photo, show 1 skipped AND list conflictFileName on screen!
		clickClientLabel(s, chrome, regionBatchPanel, "scenario4_dismiss_before_conflict_undo", "Dismiss batch results")
		clickClientLabel(s, chrome, regionBatchPanel, "scenario4_conflict_undo", "Undo")
		waitForClientText(s, chrome, regionBatchPanel, "scenario4_conflict_skipped_visible", 20*time.Second, "1 skipped")
		waitForClientText(s, chrome, regionBatchPanel, "scenario4_conflict_filename_visible", 15*time.Second, conflictFileName)

		// Verify exact stored state for ALL batchCount photos (complete ID set + summaries):
		// conflictID kept 5, all others restored to 3.
		conflictSummaries := s.fetchAllSummaries("scenario4_conflict_exact_state", batchIDs)
		for _, id := range batchIDs {
			want := 3
			if id == conflictID {
				want = 5
			}
			if p := conflictSummaries[id]; p.Rating != want {
				s.failStep("scenario4_conflict_exact_state", fmt.Sprintf("photo %d rating=%d", id, want), fmt.Sprintf("got rating=%d", p.Rating))
			}
		}

		// Return both clients to All photos.
		clickClientLabel(s, chrome, regionSidebar, "scenario4_chrome_all", "All photos")
		clickClientLabel(s, desktop, regionSidebar, "scenario4_desktop_all", "All photos")

		s.logStep("scenario4_batch_undo_conflict",
			fmt.Sprintf("UI batch rate+tag+2x undo on %d photos; desktop conflict kept=5 & listed as %q on screen, others restored=3", cfg.batchCount, conflictFileName),
			fmt.Sprintf("all %d IDs + summaries reversed cleanly; conflict showed '1 skipped' and %q on screen; exact stored ratings verified", cfg.batchCount, conflictFileName))
	})

	// =========================================================================
	// Scenario 5: Real browser drop of >= 5 GB (200 MiB small scale) with real
	// File objects; verify visible upload results, cataloged count on screen,
	// exact SHA-256, zero temp/unexpected files under photos/ or data/, and
	// tight non-growing wasm/JS memory bounds.
	// =========================================================================
	s.runScenario("scenario5_web_drop_5gb", func() {
		beforeIDs, err := s.searchPhotoIDs(api.Filter{Version: api.FilterVersion})
		if err != nil {
			s.t.Fatal(err)
		}
		beforeSet := make(map[int64]bool, len(beforeIDs))
		for _, id := range beforeIDs {
			beforeSet[id] = true
		}
		beforeCount := len(beforeIDs)

		dropDir := filepath.Join(s.run, "drop-staging")
		defer func() { _ = os.RemoveAll(dropDir) }()

		paths := make([]string, cfg.dropFileCount)
		expectedSums := make(map[string]string, cfg.dropFileCount)
		wantUploadNames := make([]string, 0, cfg.dropFileCount)
		block := make([]byte, 1<<20)
		_, _ = rand.NewChaCha8([32]byte{53}).Read(block)

		for i := range cfg.dropFileCount {
			header, err := fixtures.SyntheticARW(uint64(50000+i), fixtures.ValidARW)
			if err != nil {
				s.t.Fatal(err)
			}
			name := fmt.Sprintf("web-drop-%02d.arw", i)
			fullPath := filepath.Join(dropDir, name)
			f, err := os.Create(fullPath)
			if err != nil {
				s.t.Fatal(err)
			}
			h := sha256.New()
			if _, err := f.Write(header); err != nil {
				_ = f.Close()
				s.t.Fatal(err)
			}
			_, _ = h.Write(header)
			remaining := cfg.dropFileBytes - int64(len(header))
			for remaining > 0 {
				chunk := block[:min(remaining, int64(len(block)))]
				if _, err := f.Write(chunk); err != nil {
					_ = f.Close()
					s.t.Fatal(err)
				}
				_, _ = h.Write(chunk)
				remaining -= int64(len(chunk))
			}
			if err := f.Close(); err != nil {
				s.t.Fatal(err)
			}
			paths[i] = fullPath
			expectedSums[name] = hex.EncodeToString(h.Sum(nil))
			wantUploadNames = append(wantUploadNames, name)
		}

		// Locate grid drop point via OCR so we never drop on a guessed coordinate.
		gridCell := locateGridCell(s, chrome, "scenario5_drop_target", 0)
		totalBytes := int64(cfg.dropFileCount) * cfg.dropFileBytes
		dropTimeout := 20 * time.Minute
		if cfg.smallScale {
			dropTimeout = 3 * time.Minute
		}
		report := chrome.dropFiles(s, gridCell.ClickX, gridCell.ClickY, paths, dropTimeout)

		for idx, code := range report.Replies {
			if code != http.StatusOK {
				s.failStep("scenario5_upload_status", "all uploads HTTP 200", fmt.Sprintf("file %d returned HTTP %d (all=%v)", idx, code, report.Replies))
			}
		}
		if report.ArrayBufferCalls != 0 {
			s.failStep("scenario5_streaming", "0 Blob.arrayBuffer calls", fmt.Sprintf("got %d calls", report.ArrayBufferCalls))
		}

		// Verify justified memory ceiling AND non-growing early-vs-late trend.
		wasmLimitBytes := cfg.wasmLimitMiB << 20
		heapLimitBytes := cfg.heapLimitMiB << 20
		growthCapBytes := cfg.growthCapMiB << 20
		if len(report.WasmSamples) < 4 {
			s.failStep("scenario5_memory", "at least 4 wasm memory samples during transfer", fmt.Sprintf("got %d", len(report.WasmSamples)))
		}
		if report.PeakWasmBytes > wasmLimitBytes {
			s.failStep("scenario5_memory", fmt.Sprintf("peak wasm <= %d MiB", cfg.wasmLimitMiB), fmt.Sprintf("peak=%d MiB", report.PeakWasmBytes>>20))
		}
		if report.PeakJSHeapBytes > heapLimitBytes {
			s.failStep("scenario5_memory", fmt.Sprintf("peak JS heap <= %d MiB", cfg.heapLimitMiB), fmt.Sprintf("peak=%d MiB", report.PeakJSHeapBytes>>20))
		}
		q := max(1, len(report.WasmSamples)/4)
		earlyWasm := maxSlice(report.WasmSamples[:q])
		lateWasm := maxSlice(report.WasmSamples[len(report.WasmSamples)-q:])
		if lateWasm-earlyWasm > growthCapBytes {
			s.failStep("scenario5_memory_growth",
				fmt.Sprintf("late-early wasm growth <= %d MiB", cfg.growthCapMiB),
				fmt.Sprintf("early=%d MiB late=%d MiB delta=%d MiB", earlyWasm>>20, lateWasm>>20, (lateWasm-earlyWasm)>>20))
		}

		// Verify visible upload results AND updated catalog count on screen in Chromium.
		waitForClientText(s, chrome, regionUploadPanel, "scenario5_upload_ui_result", 15*time.Second, "Upload finished")
		waitForClientText(s, chrome, regionUploadPanel, "scenario5_upload_ui_count", 15*time.Second, fmt.Sprintf("%d files", cfg.dropFileCount))
		wantTotal := beforeCount + cfg.dropFileCount
		var afterIDs []int64
		s.waitUntil("scenario5_cataloged_api", 30*time.Second, func() (bool, error) {
			ids, err := s.searchPhotoIDs(api.Filter{Version: api.FilterVersion})
			if err != nil {
				return false, err
			}
			if len(ids) == wantTotal {
				afterIDs = ids
				return true, nil
			}
			return false, nil
		})
		var newIDs []int64
		for _, id := range afterIDs {
			if !beforeSet[id] {
				newIDs = append(newIDs, id)
			}
		}
		if len(newIDs) != cfg.dropFileCount {
			s.failStep("scenario5_new_ids", fmt.Sprintf("%d newly cataloged IDs", cfg.dropFileCount), fmt.Sprintf("got %d", len(newIDs)))
		}
		newSummaries := s.fetchAllSummaries("scenario5_new_summaries", newIDs)
		gotUploadNames := make([]string, 0, len(newSummaries))
		for _, p := range newSummaries {
			gotUploadNames = append(gotUploadNames, p.FileName)
		}
		slices.Sort(wantUploadNames)
		slices.Sort(gotUploadNames)
		if !slices.Equal(wantUploadNames, gotUploadNames) {
			s.failStep("scenario5_uploaded_filenames", fmt.Sprintf("exact uploaded filenames %v", wantUploadNames), fmt.Sprintf("got %v", gotUploadNames))
		}
		waitForClientText(s, chrome, regionFilterBar, "scenario5_cataloged_ui", 20*time.Second, fmt.Sprintf("%d photos", wantTotal))

		// Verify every uploaded file stored with exact SHA-256 and record in originalChecksums for SC-007.
		storedTree, err := s.checksumTree("photos")
		if err != nil {
			s.failStep("scenario5_checksums", "walk photos directory", err.Error())
		}
		for name, wantSum := range expectedSums {
			matched := false
			for rel, gotSum := range storedTree {
				if filepath.Base(rel) == name {
					if gotSum != wantSum {
						s.failStep("scenario5_checksums", fmt.Sprintf("%s sha256=%s", name, wantSum), fmt.Sprintf("got %s", gotSum))
					}
					originalChecksums[rel] = wantSum
					matched = true
					break
				}
			}
			if !matched {
				s.failStep("scenario5_checksums", fmt.Sprintf("%s stored in library root", name), "file not found")
			}
		}

		// Account for EVERY file path under photos/: no missing, no unexpected (not even a visible extra .arw).
		s.assertLibraryPaths("scenario5_library_inventory", originalChecksums)

		dataTree, err := s.checksumTree("data")
		if err != nil {
			s.failStep("scenario5_data_walk", "walk data directory", err.Error())
		}
		for rel := range dataTree {
			base := filepath.Base(rel)
			if strings.Contains(base, "upload") || strings.Contains(base, "tmp") || strings.Contains(base, "part") {
				s.failStep("scenario5_no_temp_data", "no leftover upload temp files under data/", fmt.Sprintf("found %s", rel))
			}
		}

		s.logStep("scenario5_web_drop_5gb",
			fmt.Sprintf("%d files (%d MiB) streamed with matching SHA-256, UI shows Upload finished + %d photos, wasm<=%d MiB (growth<=%d MiB), exact library inventory",
				cfg.dropFileCount, totalBytes>>20, wantTotal, cfg.wasmLimitMiB, cfg.growthCapMiB),
			fmt.Sprintf("all %d HTTP 200, checksums & exact inventory matched, earlyWasm=%d MiB -> lateWasm=%d MiB (peak=%d MiB, %d samples), peakHeap=%d MiB, zero temp files",
				len(report.Replies), earlyWasm>>20, lateWasm>>20, report.PeakWasmBytes>>20, len(report.WasmSamples), report.PeakJSHeapBytes>>20))
	})

	// =========================================================================
	// Scenario 6 (SC-016): Close ALL UI clients first; repeat UI change via
	// official MCP SDK alone (search, tag, undo, and a kept change), then open
	// a fresh real client and verify the exact same photos and values on screen.
	// =========================================================================
	s.runScenario("scenario6_mcp_parity", func() {
		ids := ensureSeeded(6, false)
		uiPhoto := ids[0]
		mcpPhoto := ids[2]

		// Make a known change in the real desktop UI on uiPhoto (rating 4, flag pick) so comparison comes from the UI.
		deskCell0 := locateGridCell(s, desktop, "scenario6_desk_cell0", 0)
		if err := desktop.clickAt(deskCell0.ClickX, deskCell0.ClickY); err != nil {
			s.t.Fatal(err)
		}
		if err := desktop.pressKey("4"); err != nil {
			s.t.Fatal(err)
		}
		if err := desktop.pressKey("p"); err != nil {
			s.t.Fatal(err)
		}
		waitForCell(s, desktop, "scenario6_ui_baseline", deskCell0, 10*time.Second, 4, "pick")
		s.waitUntil("scenario6_ui_saved", 10*time.Second, func() (bool, error) {
			p, err := s.apiClient.GetPhoto(s.ctx, api.GetPhotoRequest{PhotoID: uiPhoto})
			return err == nil && p.Rating == 4 && p.Flag == api.FlagPick, nil
		})
		uiBaseline, err := s.apiClient.GetPhoto(s.ctx, api.GetPhotoRequest{PhotoID: uiPhoto})
		if err != nil {
			s.t.Fatal(err)
		}
		beforeMCP, err := s.apiClient.GetPhoto(s.ctx, api.GetPhotoRequest{PhotoID: mcpPhoto})
		if err != nil {
			s.t.Fatal(err)
		}

		// Close ALL UI clients before running MCP (Quickstart 6: "With no UI open").
		if desktop != nil {
			desktop.stop()
			s.desktop = nil
			desktop = nil
		}
		if chrome != nil {
			chrome.close()
			s.chrome = nil
			chrome = nil
		}
		if firefox != nil {
			firefox.close()
			s.firefox = nil
			firefox = nil
		}

		mcpClient := mcp.NewClient(&mcp.Implementation{Name: "e2e-mcp-agent", Version: "1"}, nil)
		mcpSession, err := mcpClient.Connect(s.ctx, &mcp.StreamableClientTransport{Endpoint: s.origin + "/mcp"}, nil)
		if err != nil {
			s.failStep("scenario6_mcp_connect", "connect MCP client with no UI open", err.Error())
		}
		defer func() { _ = mcpSession.Close() }()

		// 1. Tag + rate + flag mcpPhoto via MCP, search via MCP, then undo via MCP.
		mcpRes, err := mcpSession.CallTool(s.ctx, &mcp.CallToolParams{
			Name: "update_photos",
			Arguments: map[string]any{
				"client_name": "e2e-mcp-agent",
				"target":      map[string]any{"photo_ids": []int64{mcpPhoto}},
				"rating":      uiBaseline.Rating,
				"flag":        string(uiBaseline.Flag),
				"add_tags":    []string{"mcp-temp-tag"},
			},
		})
		if err != nil || mcpRes.IsError {
			s.failStep("scenario6_mcp_update", "MCP update_photos succeeds", fmt.Sprintf("err=%v res=%+v", err, mcpRes))
		}
		searchRes, err := mcpSession.CallTool(s.ctx, &mcp.CallToolParams{
			Name: "search_photos",
			Arguments: map[string]any{
				"filter": map[string]any{"version": 1, "tag": []string{"mcp-temp-tag"}},
			},
		})
		if err != nil || searchRes.IsError {
			s.failStep("scenario6_mcp_search", "MCP search_photos succeeds", fmt.Sprintf("err=%v res=%+v", err, searchRes))
		}
		var mcpSearchPayload struct {
			PhotoIDs []int64 `json:"photo_ids"`
		}
		if len(searchRes.Content) > 0 {
			if tc, ok := searchRes.Content[0].(*mcp.TextContent); ok {
				if err := json.Unmarshal([]byte(tc.Text), &mcpSearchPayload); err != nil {
					s.failStep("scenario6_mcp_search_parse", "valid JSON photo_ids from MCP search_photos", fmt.Sprintf("err=%v raw=%q", err, tc.Text))
				}
			}
		}
		s.assertExactIDSet("scenario6_mcp_search_ids", []int64{mcpPhoto}, mcpSearchPayload.PhotoIDs)

		// Undo the MCP operation via MCP undo_operation.
		opsRes, err := s.apiClient.ListOperations(s.ctx, 0, 10)
		if err != nil {
			s.t.Fatal(err)
		}
		var mcpOpID int64
		for _, op := range opsRes.Operations {
			if op.Source == "mcp" && op.ClientName == "e2e-mcp-agent" && op.State == "applied" {
				mcpOpID = op.ID
				break
			}
		}
		if mcpOpID == 0 {
			s.failStep("scenario6_find_mcp_op", "MCP operation recorded", fmt.Sprintf("ops=%+v", opsRes.Operations))
		}
		undoRes, err := mcpSession.CallTool(s.ctx, &mcp.CallToolParams{
			Name: "undo_operation",
			Arguments: map[string]any{
				"client_name": "e2e-mcp-agent",
				"id":          mcpOpID,
			},
		})
		if err != nil || undoRes.IsError {
			s.failStep("scenario6_mcp_undo", "MCP undo_operation succeeds", fmt.Sprintf("err=%v res=%+v", err, undoRes))
		}
		afterUndo, err := s.apiClient.GetPhoto(s.ctx, api.GetPhotoRequest{PhotoID: mcpPhoto})
		if err != nil || slices.Contains(afterUndo.Tags, "mcp-temp-tag") || afterUndo.Rating != beforeMCP.Rating || afterUndo.Flag != beforeMCP.Flag {
			s.failStep("scenario6_mcp_undo_verify",
				fmt.Sprintf("mcp-temp-tag removed and rating=%d flag=%s restored by MCP undo", beforeMCP.Rating, beforeMCP.Flag),
				fmt.Sprintf("rating=%d flag=%s tags=%v err=%v", afterUndo.Rating, afterUndo.Flag, afterUndo.Tags, err))
		}

		// 2. Apply the parity state (matching UI's rating=4, flag=pick + tag "mcp-kept") via MCP alone.
		mcpRes2, err := mcpSession.CallTool(s.ctx, &mcp.CallToolParams{
			Name: "update_photos",
			Arguments: map[string]any{
				"client_name": "e2e-mcp-agent",
				"target":      map[string]any{"photo_ids": []int64{mcpPhoto}},
				"rating":      uiBaseline.Rating,
				"flag":        string(uiBaseline.Flag),
				"add_tags":    []string{"mcp-kept"},
			},
		})
		if err != nil || mcpRes2.IsError {
			s.failStep("scenario6_mcp_apply_kept", "MCP apply kept parity state", fmt.Sprintf("err=%v res=%+v", err, mcpRes2))
		}
		gotMCP, err := s.apiClient.GetPhoto(s.ctx, api.GetPhotoRequest{PhotoID: mcpPhoto})
		if err != nil {
			s.t.Fatal(err)
		}
		if gotMCP.Rating != uiBaseline.Rating || gotMCP.Flag != uiBaseline.Flag || !slices.Contains(gotMCP.Tags, "mcp-kept") {
			s.failStep("scenario6_mcp_parity",
				fmt.Sprintf("MCP photo matches UI (rating=%d flag=%s tag=mcp-kept)", uiBaseline.Rating, uiBaseline.Flag),
				fmt.Sprintf("got rating=%d flag=%s tags=%v", gotMCP.Rating, gotMCP.Flag, gotMCP.Tags))
		}

		// Re-open a real client (Chromium) and verify the MCP-updated photo and tag appear on screen!
		chrome = s.startBrowser("chromium")
		if err := chrome.navigate(s.origin); err != nil {
			s.failStep("scenario6_reopen_chrome", "open fresh Chromium after MCP", err.Error())
		}
		chrome.waitCanvasReady(s)
		waitForClientText(s, chrome, regionStatus, "scenario6_chrome_connected", 25*time.Second, "Connected")
		waitForClientText(s, chrome, regionSidebar, "scenario6_chrome_tag_visible", 15*time.Second, "mcp-kept")
		chromeCell2 := locateGridCell(s, chrome, "scenario6_chrome_cell2", 2)
		waitForCell(s, chrome, "scenario6_chrome_cell2_matches_ui", chromeCell2, 15*time.Second, uiBaseline.Rating, string(uiBaseline.Flag))

		s.logStep("scenario6_mcp_parity",
			"all UI closed -> MCP search/tag/undo/apply -> fresh Chromium shows same rating/flag/tag as UI",
			fmt.Sprintf("UI photo #%d=(%d/%s) matched MCP photo #%d=(%d/%s, mcp-kept) in API and fresh Chromium OCR", uiPhoto, uiBaseline.Rating, uiBaseline.Flag, mcpPhoto, gotMCP.Rating, gotMCP.Flag))
	})

	// =========================================================================
	// Scenario 7: Foreign Origin and foreign Host return 403 on API, /mcp, static.
	// =========================================================================
	s.runScenario("scenario7_origin_host_403", func() {
		checks := []struct {
			name    string
			method  string
			path    string
			headers map[string]string
			body    []byte
		}{
			{"api-foreign-origin", http.MethodGet, "/api/v1/tags", map[string]string{"Origin": "https://foreign.example"}, nil},
			{"api-foreign-host", http.MethodGet, "/api/v1/tags", map[string]string{"Host": "foreign.example"}, nil},
			{"mcp-foreign-origin", http.MethodPost, "/mcp", map[string]string{"Origin": "https://foreign.example", "Content-Type": "application/json"}, []byte(`{}`)},
			{"mcp-foreign-host", http.MethodPost, "/mcp", map[string]string{"Host": "foreign.example", "Content-Type": "application/json"}, []byte(`{}`)},
			{"static-foreign-origin", http.MethodGet, "/", map[string]string{"Origin": "https://foreign.example"}, nil},
			{"static-foreign-host", http.MethodGet, "/", map[string]string{"Host": "foreign.example"}, nil},
		}
		for _, tc := range checks {
			code, _, err := s.rawHTTP(tc.method, tc.path, tc.headers, tc.body)
			if err != nil {
				s.failStep("scenario7_"+tc.name, "HTTP 403", err.Error())
			}
			if code != http.StatusForbidden {
				s.failStep("scenario7_"+tc.name, "HTTP 403", fmt.Sprintf("HTTP %d", code))
			}
		}
		s.logStep("scenario7_origin_host_403", "all 6 foreign Origin/Host requests return HTTP 403", "all 6 returned HTTP 403")
	})

	// =========================================================================
	// Scenario 8: Verify photo is unmatched before adding profiles (API + UI
	// Details panel), add synthetic camera & lens profiles, reload in the UI,
	// and verify the photo matches both profiles in API and UI Details panel.
	// =========================================================================
	s.runScenario("scenario8_equipment_reload", func() {
		ids := ensureSeeded(5, false)
		photoID := ids[0]

		// Ensure Chromium is open (it may have been reopened in scenario 6).
		if s.chrome == nil {
			chrome = s.startBrowser("chromium")
			if err := chrome.navigate(s.origin); err != nil {
				s.t.Fatal(err)
			}
			chrome.waitCanvasReady(s)
			waitForClientText(s, chrome, regionStatus, "scenario8_chrome_ready", 25*time.Second, "Connected")
		}

		// Click cell 0 and verify photo is UNMATCHED before adding profiles (API + Details panel).
		cell0 := locateGridCell(s, chrome, "scenario8_cell0_before", 0)
		if err := chrome.clickAt(cell0.ClickX, cell0.ClickY); err != nil {
			s.t.Fatal(err)
		}
		beforeOCR := waitForClientText(s, chrome, regionDetails, "scenario8_details_before", 15*time.Second, "SONY")
		if beforeOCR.hasExactPhrase("e2e-synthetic-camera") || beforeOCR.hasExactPhrase("e2e-synthetic-lens") {
			s.failStep("scenario8_unmatched_before_ui", "Details panel has no synthetic profiles before reload", compactText(beforeOCR.Text))
		}
		beforePhoto, err := s.apiClient.GetPhoto(s.ctx, api.GetPhotoRequest{PhotoID: photoID})
		if err != nil {
			s.t.Fatal(err)
		}
		if beforePhoto.CameraProfileID != "" || beforePhoto.LensProfileID != "" {
			s.failStep("scenario8_unmatched_before_api", "CameraProfileID and LensProfileID empty before reload", fmt.Sprintf("cam=%q lens=%q", beforePhoto.CameraProfileID, beforePhoto.LensProfileID))
		}

		// Write synthetic camera & lens profile TOMLs without rebuilding or restarting yeutad.
		camTOML := `id = "e2e-synthetic-camera"
version = 1
enabled = true
raw_extensions = ["arw"]
[match]
make = "SONY"
model = "ILCE-7CM2"
`
		lensTOML := `id = "e2e-synthetic-lens"
version = 1
enabled = true
[match]
lens_name = "Synthetic 35mm"
`
		if err := os.WriteFile(filepath.Join(s.equipmentDir, "cameras", "e2e-cam.toml"), []byte(camTOML), 0600); err != nil {
			s.t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(s.equipmentDir, "lenses", "e2e-lens.toml"), []byte(lensTOML), 0600); err != nil {
			s.t.Fatal(err)
		}

		// Trigger reload through the real UI (View equipment -> Reload equipment), then return to Photo details.
		clickClientLabel(s, chrome, regionSidebar, "scenario8_view_equipment", "View equipment")
		clickClientLabel(s, chrome, regionDetails, "scenario8_reload_button", "Reload equipment")

		s.waitUntil("scenario8_matched_api", 20*time.Second, func() (bool, error) {
			p, err := s.apiClient.GetPhoto(s.ctx, api.GetPhotoRequest{PhotoID: photoID})
			if err != nil {
				return false, err
			}
			return p.CameraProfileID == "e2e-synthetic-camera" && p.LensProfileID == "e2e-synthetic-lens", nil
		})

		clickClientLabel(s, chrome, regionDetails, "scenario8_return_photo_details", "Photo")
		waitForClientText(s, chrome, regionDetails, "scenario8_details_cam_matched", 15*time.Second, "e2e-synthetic-camera")
		waitForClientText(s, chrome, regionDetails, "scenario8_details_lens_matched", 15*time.Second, "e2e-synthetic-lens")

		s.logStep("scenario8_equipment_reload",
			fmt.Sprintf("photo #%d unmatched before -> matched e2e-synthetic-camera & e2e-synthetic-lens in API and Details panel after UI reload", photoID),
			"unmatched before; both profiles verified in API and Chromium Details panel OCR after Reload equipment")
	})

	// =========================================================================
	// SC-007: Originals unchanged + complete library inventory — verify SHA-256
	// of EVERY original file (all ingested files including completed partial AND
	// all uploaded files) AND verify zero missing and zero unexpected files
	// under photos/ (not even a visible extra .arw) at the very end.
	// =========================================================================
	s.runScenario("sc007_originals_unchanged", func() {
		if len(originalChecksums) == 0 {
			_ = ensureSeeded(5, false)
		}
		s.assertLibraryInventory("sc007_originals_unchanged", originalChecksums)
		s.logStep("sc007_originals_unchanged",
			fmt.Sprintf("all %d original files (ingested + uploaded) bit-for-bit unchanged and zero unexpected files under photos/", len(originalChecksums)),
			fmt.Sprintf("all %d SHA-256 checksums and complete photos/ inventory matched at end of journey", len(originalChecksums)))
	})
}
