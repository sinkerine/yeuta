package parity

import (
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/sinkerine/yeuta/api"
)

func TestListOperationsLargeBigintCursors(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()

	// Create real operations through HTTP and MCP.
	f.request(t, http.MethodPost, "/api/v1/photos/update", []byte(`{"client_id":"ui","client_name":"cursor-http","target":{"photo_ids":[1]},"rating":4}`), http.StatusOK)
	res, err := f.session.CallTool(ctx, &mcp.CallToolParams{
		Name: "update_photos",
		Arguments: map[string]any{
			"client_name": "cursor-mcp",
			"target":      map[string]any{"photo_ids": []int64{2}},
			"rating":      5,
		},
	})
	if err != nil || res.IsError {
		t.Fatalf("seed MCP op: %+v err=%v", res, err)
	}

	cursors := []int64{
		math.MaxInt32,     // 2147483647
		math.MaxInt32 + 1, // 2147483648
		math.MaxInt64,     // 9223372036854775807
	}
	for _, cursor := range cursors {
		t.Run(fmt.Sprintf("before_id=%d", cursor), func(t *testing.T) {
			respBody := f.request(t, http.MethodGet, fmt.Sprintf("/api/v1/operations?before_id=%d&limit=10", cursor), nil, http.StatusOK)
			var httpGot api.ListOperationsResult
			must(t, json.Unmarshal(respBody, &httpGot))
			if len(httpGot.Operations) != 2 || httpGot.Operations[0].ID != 2 || httpGot.Operations[1].ID != 1 {
				t.Fatalf("HTTP before_id=%d got %+v, want IDs [2, 1]", cursor, httpGot.Operations)
			}

			mcpRes, err := f.session.CallTool(ctx, &mcp.CallToolParams{
				Name:      "list_operations",
				Arguments: map[string]any{"before_id": cursor, "limit": 10},
			})
			if err != nil || mcpRes.IsError {
				t.Fatalf("MCP list_operations before_id=%d: %+v err=%v", cursor, mcpRes, err)
			}
			raw, err := json.Marshal(mcpRes.StructuredContent)
			must(t, err)
			var mcpGot api.ListOperationsResult
			must(t, json.Unmarshal(raw, &mcpGot))
			if len(mcpGot.Operations) != 2 || mcpGot.Operations[0].ID != 2 || mcpGot.Operations[1].ID != 1 {
				t.Fatalf("MCP before_id=%d got %+v, want IDs [2, 1]", cursor, mcpGot.Operations)
			}
		})
	}
}
