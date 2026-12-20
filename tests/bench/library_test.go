//go:build ingestbench

package bench

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/sinkerine/yeuta/api"
	"github.com/sinkerine/yeuta/client"
	"github.com/sinkerine/yeuta/tests/fixtures"
	"github.com/sinkerine/yeuta/ui/uitest"
)

func TestLibrarySC005(t *testing.T) {
	base, _, env := catalogBenchmark(t, false)
	origin := strings.TrimSuffix(base, "/api/v1")

	clientA, err := client.New(origin, "Bench Client A", "desktop", nil)
	benchMust(t, err)
	clientB, err := client.New(origin, "Bench Client B", "desktop", nil)
	benchMust(t, err)

	viewA := uitest.NewMountedClient(t.Context(), clientA)
	defer viewA.Close()
	viewB := uitest.NewMountedClient(t.Context(), clientB)
	defer viewB.Close()

	waitReady := func(name string, v *uitest.MountedClient) int64 {
		t.Helper()
		err := v.Wait(30*time.Second, func() bool {
			s := v.State()
			if s.Connection != client.Connected || !s.Loaded || len(s.OrderedIDs) != fixtures.CatalogPhotoCount {
				return false
			}
			text, ok := v.CellText(s.OrderedIDs[0])
			return ok && text != ""
		})
		if err != nil {
			t.Fatalf("%s did not load catalog: %v (state=%+v)", name, err, v.State().Connection)
		}
		return v.State().OrderedIDs[0]
	}

	photoA := waitReady("client A", viewA)
	photoB := waitReady("client B", viewB)
	if photoA != photoB {
		t.Fatalf("client A first photo %d != client B first photo %d", photoA, photoB)
	}
	photoID := photoA

	benchMust(t, viewA.Click(fmt.Sprintf("Photo %d", photoID)))
	benchMust(t, viewA.Focus("Photo grid"))

	initial, err := clientA.GetPhotoSummaries(t.Context(), api.GetPhotoSummariesRequest{PhotoIDs: []int64{photoID}})
	benchMust(t, err)
	if len(initial.Photos) != 1 {
		t.Fatalf("expected 1 initial summary, got %d", len(initial.Photos))
	}
	currentRating := initial.Photos[0].Rating
	currentRev := initial.Photos[0].Revision

	const minSamples = 100
	samples := make([]time.Duration, 0, minSamples)
	stateOK := true
	stateErr := ""

	for i := range minSamples {
		nextRating := (currentRating + 1) % 6
		wantPrefix := fmt.Sprintf("%d ★", nextRating)

		start := time.Now()
		benchMust(t, viewA.PressKey(strconv.Itoa(nextRating)))
		err := viewB.Wait(5*time.Second, func() bool {
			viewA.Drain()
			text, ok := viewB.CellText(photoID)
			return ok && strings.HasPrefix(text, wantPrefix)
		})
		elapsed := time.Since(start)
		if err != nil {
			gotB, _ := viewB.CellText(photoID)
			gotA, _ := viewA.CellText(photoID)
			srv, _ := clientB.GetPhotoSummaries(t.Context(), api.GetPhotoSummariesRequest{PhotoIDs: []int64{photoID}})
			stateOK = false
			stateErr = fmt.Sprintf("sample %d: photo %d cellB=%q cellA=%q want=%q server=%+v connB=%v invB=%d (%v)",
				i, photoID, gotB, gotA, wantPrefix, srv.Photos, viewB.State().Connection, viewB.State().Invalidation, err)
			break
		}
		// Wait for client A's own cell and the server revision to settle without needing CullingPending.
		var nextRev int64
		benchMust(t, viewA.Wait(5*time.Second, func() bool {
			textA, ok := viewA.CellText(photoID)
			if !ok || !strings.HasPrefix(textA, wantPrefix) {
				return false
			}
			srv, err := clientA.GetPhotoSummaries(t.Context(), api.GetPhotoSummariesRequest{PhotoIDs: []int64{photoID}})
			if err != nil || len(srv.Photos) != 1 || srv.Photos[0].Revision <= currentRev {
				return false
			}
			nextRev = srv.Photos[0].Revision
			return true
		}))
		samples = append(samples, elapsed)
		currentRating = nextRating
		currentRev = nextRev
	}

	if stateOK {
		final, err := clientB.GetPhotoSummaries(t.Context(), api.GetPhotoSummariesRequest{PhotoIDs: []int64{photoID}})
		benchMust(t, err)
		if len(final.Photos) != 1 || final.Photos[0].Rating != currentRating {
			stateOK = false
			stateErr = fmt.Sprintf("server summary mismatch after SC-005: got %+v, want rating %d", final.Photos, currentRating)
		}
	}

	report, evalErr := EvaluateUIBenchmark(
		"SC-005",
		env,
		time.Second,
		[]string{
			"keyboard rating action in mounted source ui.Shell",
			"HTTP POST /api/v1/photos/update to real yeutad and PostgreSQL commit",
			"SSE /api/v1/events delivery to a separate connected client",
			"mounted target ui.Shell invalidation, POST /api/v1/photos/summaries, and mygo layout/frame paint until the changed cell text renders",
		},
		[]string{
			"OS compositor / display vsync delay and GPU pixel presentation (headless mygo ui.Tester)",
			"remote WAN/LAN network latency (loopback 127.0.0.1)",
		},
		map[string]SeriesSpec{
			"cross_client_rating": {
				Samples:    samples,
				MinSamples: minSamples,
				StateOK:    stateOK,
				StateError: stateErr,
			},
		},
	)
	path, raw, writeErr := WriteUIBenchmarkReport(os.Getenv("YEUTA_BENCH_REPORT_DIR"), report)
	benchMust(t, writeErr)
	t.Logf("SC-005 report: %s\n%s", path, raw)
	if evalErr != nil {
		t.Fatal(evalErr)
	}
}

func TestLibrarySC013(t *testing.T) {
	base, _, env := catalogBenchmark(t, false)
	origin := strings.TrimSuffix(base, "/api/v1")

	setupClient, err := client.New(origin, "Bench Setup", "desktop", nil)
	benchMust(t, err)
	uiClient, err := client.New(origin, "Bench UI", "desktop", nil)
	benchMust(t, err)

	colRes, err := setupClient.UpdateCollection(t.Context(), api.UpdateCollectionRequest{
		Action: api.CollectionActionCreate,
		Name:   "Drop target",
		Kind:   api.CollectionKindManual,
	}, 0)
	benchMust(t, err)
	if colRes.Collection == nil || colRes.Collection.Collection == nil {
		t.Fatal("failed to create Drop target collection")
	}
	dropColID := colRes.Collection.Collection.ID

	// Create the drop-tag on photo 100000 (outside the 20*1000 benchmark slices) so it appears in the sidebar.
	_, err = setupClient.UpdatePhotos(t.Context(), api.UpdatePhotosRequest{
		TargetWriteRequest: api.TargetWriteRequest{Target: api.Target{PhotoIDs: []int64{fixtures.CatalogPhotoCount}}},
		AddTags:            []string{"drop-tag"},
	}, 0)
	benchMust(t, err)

	view := uitest.NewMountedClient(t.Context(), uiClient)
	defer view.Close()

	benchMust(t, view.Wait(30*time.Second, func() bool {
		s := view.State()
		return s.Connection == client.Connected &&
			s.Loaded &&
			len(s.OrderedIDs) == fixtures.CatalogPhotoCount &&
			view.Find("Drop target") &&
			view.Find("drop-tag")
	}))

	benchMust(t, view.Click("Batch actions"))
	benchMust(t, view.Wait(5*time.Second, func() bool {
		return view.Find("Set rating") && view.Find("Add tag")
	}))

	const (
		minSamples = 20
		batchSize  = 1000
	)
	ordered := view.State().OrderedIDs
	anchorID := ordered[0]
	anchorLabel := fmt.Sprintf("Photo %d", anchorID)

	series := map[string]*SeriesSpec{
		"rating":          {MinSamples: minSamples, StateOK: true},
		"tagging":         {MinSamples: minSamples, StateOK: true},
		"collection_drop": {MinSamples: minSamples, StateOK: true},
		"tag_drop":        {MinSamples: minSamples, StateOK: true},
	}

	dismissResults := func() {
		t.Helper()
		if view.Find("Dismiss batch results") {
			benchMust(t, view.Click("Dismiss batch results"))
			benchMust(t, view.Wait(5*time.Second, func() bool {
				return !view.HasExactText("1000 applied · 0 skipped · 0 failed")
			}))
		}
	}

	seedRating := 1
	for i := range minSamples {
		ids := make([]int64, batchSize)
		ids[0] = anchorID
		copy(ids[1:], ordered[1+i*(batchSize-1):1+(i+1)*(batchSize-1)])

		// Prepare distinct targets outside the timer so every action applies to all 1,000 photos.
		_, err := setupClient.UpdatePhotos(t.Context(), api.UpdatePhotosRequest{
			TargetWriteRequest: api.TargetWriteRequest{Target: api.Target{PhotoIDs: ids}},
			Rating:             &seedRating,
		}, 0)
		benchMust(t, err)
		if i > 0 {
			cols, err := setupClient.ListCollections(t.Context())
			benchMust(t, err)
			var rev int64
			for _, c := range cols.Collections {
				if c.ID == dropColID {
					rev = c.Revision
					break
				}
			}
			_, err = setupClient.UpdateCollection(t.Context(), api.UpdateCollectionRequest{
				Action:       api.CollectionActionRemove,
				CollectionID: &dropColID,
				BaseRevision: &rev,
				PhotoIDs:     []int64{anchorID},
			}, 0)
			benchMust(t, err)
			_, err = setupClient.UpdatePhotos(t.Context(), api.UpdatePhotosRequest{
				TargetWriteRequest: api.TargetWriteRequest{Target: api.Target{PhotoIDs: []int64{anchorID}}},
				RemoveTags:         []string{"drop-tag"},
			}, 0)
			benchMust(t, err)
		}

		sel := make(map[int64]bool, batchSize)
		for _, id := range ids {
			sel[id] = true
		}
		view.SetSelection(sel, anchorID)
		benchMust(t, view.Wait(5*time.Second, func() bool {
			return view.HasExactText("1000 selected") && view.Find(anchorLabel)
		}))

		// 1. Batch rating (Batch rating select defaults to "0").
		dismissResults()
		start := time.Now()
		benchMust(t, view.Click("Set rating"))
		if err := view.Wait(10*time.Second, func() bool {
			return view.HasExactText("1000 applied · 0 skipped · 0 failed")
		}); err != nil {
			series["rating"].StateOK = false
			series["rating"].StateError = fmt.Sprintf("sample %d: %v", i, err)
			break
		}
		series["rating"].Samples = append(series["rating"].Samples, time.Since(start))
		dismissResults()

		// 2. Batch tagging.
		benchMust(t, view.ReplaceText("Tag name", fmt.Sprintf("sc013-%02d", i)))
		start = time.Now()
		benchMust(t, view.Click("Add tag"))
		if err := view.Wait(10*time.Second, func() bool {
			return view.HasExactText("1000 applied · 0 skipped · 0 failed")
		}); err != nil {
			series["tagging"].StateOK = false
			series["tagging"].StateError = fmt.Sprintf("sample %d: %v", i, err)
			break
		}
		series["tagging"].Samples = append(series["tagging"].Samples, time.Since(start))
		dismissResults()

		// 3. Drag-and-drop onto manual collection.
		start = time.Now()
		benchMust(t, view.Drag(anchorLabel, "Drop target"))
		if err := view.Wait(10*time.Second, func() bool {
			return view.HasExactText("1000 applied · 0 skipped · 0 failed")
		}); err != nil {
			series["collection_drop"].StateOK = false
			series["collection_drop"].StateError = fmt.Sprintf("sample %d: %v", i, err)
			break
		}
		series["collection_drop"].Samples = append(series["collection_drop"].Samples, time.Since(start))
		dismissResults()

		// 4. Drag-and-drop onto sidebar tag.
		start = time.Now()
		benchMust(t, view.Drag(anchorLabel, "drop-tag"))
		if err := view.Wait(10*time.Second, func() bool {
			return view.HasExactText("1000 applied · 0 skipped · 0 failed")
		}); err != nil {
			series["tag_drop"].StateOK = false
			series["tag_drop"].StateError = fmt.Sprintf("sample %d: %v", i, err)
			break
		}
		series["tag_drop"].Samples = append(series["tag_drop"].Samples, time.Since(start))
		dismissResults()
	}

	specs := make(map[string]SeriesSpec, len(series))
	for k, v := range series {
		specs[k] = *v
	}
	report, evalErr := EvaluateUIBenchmark(
		"SC-013-UI",
		env,
		2*time.Second,
		[]string{
			"user button click or grid-to-sidebar drag in mounted ui.Shell for 1,000 selected photos",
			"HTTP batch write to real yeutad and PostgreSQL transaction commit",
			"UI response handling and mygo layout/frame paint until '1000 applied · 0 skipped · 0 failed' renders",
		},
		[]string{
			"OS compositor / display vsync delay and GPU pixel presentation (headless mygo ui.Tester)",
			"remote WAN/LAN network latency (loopback 127.0.0.1)",
		},
		specs,
	)
	path, raw, writeErr := WriteUIBenchmarkReport(os.Getenv("YEUTA_BENCH_REPORT_DIR"), report)
	benchMust(t, writeErr)
	t.Logf("SC-013-UI report: %s\n%s", path, raw)
	if evalErr != nil {
		t.Fatal(evalErr)
	}
}

func TestLibrarySC015(t *testing.T) {
	base, _, env := catalogBenchmark(t, false)
	origin := strings.TrimSuffix(base, "/api/v1")

	uiClient, err := client.New(origin, "Bench Select All", "desktop", nil)
	benchMust(t, err)

	view := uitest.NewMountedClient(t.Context(), uiClient)
	defer view.Close()

	benchMust(t, view.Wait(30*time.Second, func() bool {
		s := view.State()
		return s.Connection == client.Connected &&
			s.Loaded &&
			len(s.OrderedIDs) == fixtures.CatalogPhotoCount &&
			view.HasExactText("0 selected")
	}))

	firstID := view.State().OrderedIDs[0]
	unselectedBG, ok := view.CellBackground(firstID)
	if !ok {
		t.Fatalf("first cell Photo %d not painted", firstID)
	}

	const minSamples = 25
	samples := make([]time.Duration, 0, minSamples)
	stateOK := true
	stateErr := ""

	for i := range minSamples {
		benchMust(t, view.Click("Clear selection"))
		if !view.HasExactText("0 selected") || len(view.State().Selection) != 0 {
			stateOK = false
			stateErr = fmt.Sprintf("sample %d: Clear selection failed (len=%d)", i, len(view.State().Selection))
			break
		}

		start := time.Now()
		benchMust(t, view.Click("Select all"))
		elapsed := time.Since(start)

		if !view.HasExactText("100000 selected") || len(view.State().Selection) != fixtures.CatalogPhotoCount {
			stateOK = false
			stateErr = fmt.Sprintf("sample %d: Select all did not show 100000 selected (len=%d)", i, len(view.State().Selection))
			break
		}
		if i == 0 {
			selectedBG, ok := view.CellBackground(firstID)
			if !ok || selectedBG == unselectedBG {
				stateOK = false
				stateErr = fmt.Sprintf("first cell background did not visually change on Select all (before=%v after=%v)", unselectedBG, selectedBG)
				break
			}
		}
		samples = append(samples, elapsed)
	}

	report, evalErr := EvaluateUIBenchmark(
		"SC-015",
		env,
		200*time.Millisecond,
		[]string{
			"clicking 'Select all' in mounted ui.Shell with a fully loaded 100,000-photo library",
			"selection state update across all 100,000 photo IDs",
			"reactive signal propagation and mygo layout/frame paint showing '100000 selected' and selected cell background",
		},
		[]string{
			"OS compositor / display vsync delay and GPU pixel presentation (headless mygo ui.Tester)",
		},
		map[string]SeriesSpec{
			"select_all_100k": {
				Samples:    samples,
				MinSamples: minSamples,
				StateOK:    stateOK,
				StateError: stateErr,
			},
		},
	)
	path, raw, writeErr := WriteUIBenchmarkReport(os.Getenv("YEUTA_BENCH_REPORT_DIR"), report)
	benchMust(t, writeErr)
	t.Logf("SC-015 report: %s\n%s", path, raw)
	if evalErr != nil {
		t.Fatal(evalErr)
	}
}
