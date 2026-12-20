package parity

import (
	"io"
	"net/http"
	"slices"
	"testing"

	"github.com/sinkerine/yeuta/api"
	"github.com/sinkerine/yeuta/client"
)

type loseFirstWriteResponse struct {
	transport http.RoundTripper
	writes    int
}

func (f *loseFirstWriteResponse) RoundTrip(r *http.Request) (*http.Response, error) {
	response, err := f.transport.RoundTrip(r)
	if err == nil && r.URL.Path == "/api/v1/photos/update" {
		f.writes++
		if f.writes == 1 {
			// The handler committed the write, but the client loses the response.
			_, _ = io.Copy(io.Discard, response.Body)
			_ = response.Body.Close()
			return nil, io.ErrUnexpectedEOF
		}
	}
	return response, err
}

func TestTypedClientAgainstLibraryHandlers(t *testing.T) {
	f := newFixture(t)
	loss := &loseFirstWriteResponse{transport: f.server.Client().Transport}
	c, err := client.New(f.server.URL, "Test desktop", "desktop", &http.Client{Transport: loss})
	must(t, err)
	var part api.PhotoSearchPart
	must(t, c.SearchPhotos(t.Context(), api.SearchPhotosRequest{Filter: api.Filter{Version: api.FilterVersion}, Sort: &api.Sort{By: api.SortRating, Desc: true}}, func(p api.PhotoSearchPart) error { part = p; return nil }))
	if part.Total != 3 || part.Offset != 0 || !slices.Equal(part.PhotoIDs, []int64{2, 1, 3}) {
		t.Fatalf("search %+v", part)
	}
	got, err := c.UpdatePhotos(t.Context(), api.UpdatePhotosRequest{TargetWriteRequest: api.TargetWriteRequest{Target: api.Target{PhotoIDs: []int64{2}}}, Rating: new(5), Flag: new(api.FlagReject), ColorLabel: new(api.ColorPurple)}, 0)
	must(t, err)
	if loss.writes != 2 || got.Batch == nil || got.Batch.Applied != 1 || !slices.Equal(got.Batch.Items, []api.BatchItem{{PhotoID: 2, Status: "applied"}}) {
		t.Fatalf("writes %d result %+v", loss.writes, got.Batch)
	}
	ops, err := c.ListOperations(t.Context(), 0, 10)
	must(t, err)
	if len(ops.Operations) != 1 || ops.Operations[0].ID != got.Batch.OperationID || ops.Operations[0].ClientName != "Test desktop" || ops.Operations[0].ClientID != c.ID() || ops.Operations[0].Source != "desktop" {
		t.Fatalf("operations %+v", ops.Operations)
	}
	photos, err := c.GetPhotoSummaries(t.Context(), api.GetPhotoSummariesRequest{PhotoIDs: []int64{3, 999, 2}})
	must(t, err)
	want := []api.PhotoSummary{{PhotoID: 3, FileName: "third.arw", Rating: 1, Flag: api.FlagNone, ColorLabel: api.ColorNone}, {PhotoID: 2, FileName: "second.arw", Revision: 1, Rating: 5, Flag: api.FlagReject, ColorLabel: api.ColorPurple}}
	if !slices.Equal(photos.Photos, want) {
		t.Fatalf("summaries %+v, want %+v", photos.Photos, want)
	}
}
