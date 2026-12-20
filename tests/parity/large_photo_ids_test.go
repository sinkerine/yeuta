package parity

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/sinkerine/yeuta/api"
)

func TestAdjacentInt64PhotoIDs(t *testing.T) {
	const lower int64 = 1 << 53
	const higher = lower + 1
	const untouched = higher + 1
	f := newFixture(t)
	_, err := f.pool.Exec(t.Context(), `INSERT INTO photos(id,quick_key) SELECT id,decode(repeat('01',32),'hex') FROM unnest($1::bigint[]) id`, []int64{lower, higher, untouched})
	must(t, err)
	_, err = f.pool.Exec(t.Context(), `UPDATE photos SET rating=0`)
	must(t, err)
	reset := checkpoint(t, f)
	for _, protocol := range []string{"http", "2026-07-28", "2025-11-25"} {
		t.Run(protocol, func(t *testing.T) {
			var session *mcp.ClientSession
			if protocol != "http" {
				client := mcp.NewClient(&mcp.Implementation{Name: "int64-parity", Version: "1"}, nil)
				connected, err := client.Connect(t.Context(), &mcp.StreamableClientTransport{Endpoint: f.server.URL + "/mcp", HTTPClient: f.server.Client(), DisableStandaloneSSE: true}, &mcp.ClientSessionOptions{ProtocolVersion: protocol})
				must(t, err)
				session = connected
				defer func() { _ = session.Close() }()
				equal(t, session.InitializeResult().ProtocolVersion, protocol)
			}
			for _, tc := range []struct {
				action, tool, route string
				fields              map[string]any
				changedSQL          string
				remaining           bool
			}{
				{"rate", "update_photos", "/photos/update", map[string]any{"rating": 4}, `SELECT ARRAY(SELECT id FROM photos WHERE rating=4 ORDER BY id)`, false},
				{"lens", "set_lens_profile", "/photos/lens-profile", map[string]any{"profile_id": "new-lens"}, `SELECT ARRAY(SELECT id FROM photos WHERE lens_profile_override='new-lens' ORDER BY id)`, false},
				{"add", "update_collection", "/collections/update", map[string]any{"action": "add", "collection_id": 2, "base_revision": 3}, `SELECT ARRAY(SELECT photo_id FROM collection_photos WHERE collection_id=2 ORDER BY photo_id)`, false},
				{"remove", "update_collection", "/collections/update", map[string]any{"action": "remove", "collection_id": 2, "base_revision": 3}, `SELECT ARRAY(SELECT photo_id FROM collection_photos WHERE collection_id=2 ORDER BY photo_id)`, true},
			} {
				t.Run(tc.action, func(t *testing.T) {
					reset(t)
					if tc.remaining {
						_, err := f.pool.Exec(t.Context(), `INSERT INTO collection_photos(collection_id,photo_id,position) SELECT 2,id,ord-1 FROM unnest($1::bigint[]) WITH ORDINALITY AS p(id,ord)`, []int64{lower, higher, untouched})
						must(t, err)
					}
					call := func(ids []int64, wantError bool) []byte {
						t.Helper()
						args := map[string]any{"client_name": "parity"}
						for key, value := range tc.fields {
							args[key] = value
						}
						if tc.remaining {
							args["photo_ids"] = ids
						} else {
							args["target"] = map[string]any{"photo_ids": ids}
						}
						if session == nil {
							args["client_id"] = "browser"
							status := http.StatusOK
							if wantError {
								status = http.StatusBadRequest
							}
							return f.request(t, http.MethodPost, "/api/v1"+tc.route, encoded(t, args), status)
						}
						result, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: tc.tool, Arguments: args})
						must(t, err)
						if result.IsError != wantError {
							t.Fatalf("IDs %v: got IsError=%v, want %v: %s", ids, result.IsError, wantError, encoded(t, result.StructuredContent))
						}
						return encoded(t, result.StructuredContent)
					}
					before := completeArgumentState(t, f)
					for _, id := range []int64{2, higher} {
						var got api.ErrorResponse
						must(t, json.Unmarshal(call([]int64{id, id}, true), &got))
						if got.Error.Code != api.InvalidArgument || !strings.Contains(got.Error.Message, "photo_ids") {
							t.Fatalf("duplicate %d: %+v", id, got.Error)
						}
						equal(t, completeArgumentState(t, f), before)
					}
					var batch api.BatchResult
					must(t, json.Unmarshal(call([]int64{lower, higher}, false), &batch))
					equal(t, batch, api.BatchResult{OperationID: 1, Applied: 2, Items: []api.BatchItem{{PhotoID: lower, Status: "applied"}, {PhotoID: higher, Status: "applied"}}})
					var changed []int64
					must(t, f.pool.QueryRow(t.Context(), tc.changedSQL).Scan(&changed))
					want := []int64{lower, higher}
					if tc.remaining {
						want = []int64{untouched}
					}
					equal(t, changed, want)
					// The operation journal cannot include a low ID or the neighboring sentinel.
					var journal []int64
					must(t, f.pool.QueryRow(t.Context(), `SELECT ARRAY(SELECT photo_id FROM operation_items WHERE operation_id=$1 ORDER BY photo_id)`, batch.OperationID).Scan(&journal))
					equal(t, journal, []int64{lower, higher})
				})
			}
		})
	}
}
