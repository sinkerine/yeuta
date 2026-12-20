package app

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/sinkerine/yeuta/api"
)

// Exercise the operation path behind a loopback HTTP request without adding
// production routes (the organize routes belong to T035).
func TestOperationThousandOverHTTP(t *testing.T) {
	lib, pool := operationsFixture(t, 1000)
	edits := make([]OperationEdit, 1000)
	for i := range edits {
		edits[i] = photoOperation(int64(i+1), `{"rating":4,"tag:1":true}`)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got, err := lib.RecordOperation(r.Context(), api.WriteRequest{ClientID: "loopback", ClientName: "Loopback"}, "web", "metadata", edits, PhotoOperationFields{})
		if err != nil || got.Applied != len(edits) {
			t.Errorf("batch counts: %d applied, %v", got.Applied, err)
			w.WriteHeader(500)
		}
	}))
	defer srv.Close()
	start := time.Now()
	res, err := srv.Client().Post(srv.URL, "application/json", nil)
	operationMust(t, err)
	operationMust(t, res.Body.Close())
	t.Logf("1000 photos over loopback HTTP: %v", time.Since(start))
	if res.StatusCode != 200 {
		t.Fatalf("status: %s", res.Status)
	}
	var count int
	operationMust(t, pool.QueryRow(t.Context(), `SELECT count(*) FROM photos JOIN photo_tags ON photo_id=id WHERE rating=4 AND revision=1 AND tag_id=1`).Scan(&count))
	if count != len(edits) {
		t.Fatalf("%d photos updated", count)
	}
}
