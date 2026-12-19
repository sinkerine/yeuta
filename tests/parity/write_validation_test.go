package parity

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/sinkerine/yeuta/api"
)

func TestWriteValidationAllRoutesAndTools(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()

	// Seed one operation so undo_operation targets a real operation row.
	var opID int64
	must(t, f.pool.QueryRow(ctx, `INSERT INTO operations(type,source,client_id,client_name,state) VALUES('update_photos','web','ui','seed','applied') RETURNING id`).Scan(&opID))

	// Discover all MCP tools and verify our write set matches every non-readOnly tool in useCases.
	listed, err := f.session.ListTools(ctx, &mcp.ListToolsParams{})
	must(t, err)
	readOnlyTools := map[string]bool{}
	for _, tool := range listed.Tools {
		if tool.Annotations != nil && tool.Annotations.ReadOnlyHint {
			readOnlyTools[tool.Name] = true
		}
	}

	var writeCases []useCase
	for _, uc := range useCases {
		if readOnlyTools[uc.tool] {
			continue
		}
		writeCases = append(writeCases, uc)
	}
	if len(writeCases) == 0 {
		t.Fatal("no write use cases derived from useCases")
	}

	// Snapshot mutable counts and values before all rejected write attempts.
	snapshot := func() string {
		var out string
		must(t, f.pool.QueryRow(ctx, `SELECT concat_ws('|',
			(SELECT string_agg(id||':'||rating||':'||flag||':'||color_label||':'||coalesce(lens_profile_override,'')||':'||revision, ',' ORDER BY id) FROM photos),
			(SELECT string_agg(id||':'||name, ',' ORDER BY id) FROM tags),
			(SELECT string_agg(id||':'||name||':'||revision, ',' ORDER BY id) FROM collections),
			(SELECT string_agg(id||':'||state, ',' ORDER BY id) FROM operations),
			(SELECT string_agg(id||':'||state||':'||cancel_requested, ',' ORDER BY id) FROM jobs),
			(SELECT coalesce(string_agg(rel_path||':'||enabled, ',' ORDER BY rel_path), '') FROM watched_folders)
		)`).Scan(&out))
		return out
	}
	before := snapshot()

	invalidCases := []struct {
		name       string
		clientName string
		clientID   string
		mcpOnly    bool
		httpOnly   bool
	}{
		{name: "empty_client_name", clientName: "", clientID: "ui"},
		{name: "whitespace_client_name", clientName: "   \t\n  ", clientID: "ui"},
		{name: "nul_in_client_name", clientName: "agent\x00evil", clientID: "ui"},
		{name: "nul_in_client_id", clientName: "valid-client", clientID: "ui\x00evil", httpOnly: true},
	}

	for _, uc := range writeCases {
		t.Run(uc.tool, func(t *testing.T) {
			httpBase := uc.httpBody
			if httpBase == "" {
				httpBase = uc.args
			}
			for _, tc := range invalidCases {
				if !tc.mcpOnly {
					t.Run("http/"+tc.name, func(t *testing.T) {
						bodyMap := map[string]any{}
						must(t, json.Unmarshal([]byte(httpBase), &bodyMap))
						bodyMap["client_name"] = tc.clientName
						bodyMap["client_id"] = tc.clientID
						raw, err := json.Marshal(bodyMap)
						must(t, err)
						method, path, _ := strings.Cut(uc.route, " ")
						if uc.id != "" {
							path = strings.ReplaceAll(path, "{id}", uc.id)
						}
						respBody := f.request(t, method, "/api/v1"+path+uc.query, raw, http.StatusBadRequest)
						var apiErr api.ErrorResponse
						if err := json.Unmarshal(respBody, &apiErr); err != nil || apiErr.Error.Code != api.InvalidArgument {
							t.Fatalf("HTTP %s %s (%s): body=%s err=%v", method, path, tc.name, respBody, err)
						}
					})
				}
				if !tc.httpOnly {
					t.Run("mcp/"+tc.name, func(t *testing.T) {
						argMap := map[string]any{}
						must(t, json.Unmarshal([]byte(uc.args), &argMap))
						argMap["client_name"] = tc.clientName
						res, err := f.session.CallTool(ctx, &mcp.CallToolParams{Name: uc.tool, Arguments: argMap})
						if err != nil {
							t.Fatalf("MCP %s (%s) transport err: %v", uc.tool, tc.name, err)
						}
						if !res.IsError {
							t.Fatalf("MCP %s (%s) unexpectedly succeeded: %+v", uc.tool, tc.name, res.StructuredContent)
						}
						raw, err := json.Marshal(res.StructuredContent)
						must(t, err)
						var apiErr api.ErrorResponse
						if err := json.Unmarshal(raw, &apiErr); err != nil || apiErr.Error.Code != api.InvalidArgument {
							t.Fatalf("MCP %s (%s): body=%s err=%v", uc.tool, tc.name, raw, err)
						}
					})
				}
			}
		})
	}

	if after := snapshot(); after != before {
		t.Fatalf("rejected writes mutated database state:\nbefore: %s\nafter:  %s", before, after)
	}
}

func TestWriteValidationDryRunAllRoutesAndTools(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()

	listed, err := f.session.ListTools(ctx, &mcp.ListToolsParams{})
	must(t, err)
	dryRunTools := map[string]bool{}
	for _, tool := range listed.Tools {
		root := object(t, string(encoded(t, tool.InputSchema)))
		if props, ok := root["properties"].(map[string]any); ok {
			if _, hasDryRun := props["dry_run"]; hasDryRun {
				dryRunTools[tool.Name] = true
			}
		}
	}

	var dryRunCases []useCase
	for _, uc := range useCases {
		if dryRunTools[uc.tool] {
			dryRunCases = append(dryRunCases, uc)
		}
	}
	if len(dryRunCases) == 0 {
		t.Fatal("no dry_run use cases derived from useCases")
	}

	snapshot := func() string {
		var out string
		must(t, f.pool.QueryRow(ctx, `SELECT concat_ws('|',
			(SELECT string_agg(id||':'||rating||':'||flag||':'||color_label||':'||coalesce(lens_profile_override,'')||':'||revision, ',' ORDER BY id) FROM photos),
			(SELECT string_agg(id||':'||name, ',' ORDER BY id) FROM tags),
			(SELECT string_agg(id||':'||name||':'||revision, ',' ORDER BY id) FROM collections),
			(SELECT coalesce(string_agg(id||':'||state, ',' ORDER BY id), '') FROM operations),
			(SELECT string_agg(id||':'||state||':'||cancel_requested, ',' ORDER BY id) FROM jobs),
			(SELECT coalesce(string_agg(rel_path||':'||enabled, ',' ORDER BY rel_path), '') FROM watched_folders)
		)`).Scan(&out))
		return out
	}
	before := snapshot()

	invalidCases := []struct {
		name           string
		omitClientName bool
		clientName     string
		clientID       string
		httpOnly       bool
	}{
		{name: "missing_client_name", omitClientName: true, clientID: "ui"},
		{name: "empty_client_name", clientName: "", clientID: "ui"},
		{name: "whitespace_client_name", clientName: "   \t\n  ", clientID: "ui"},
		{name: "nul_in_client_name", clientName: "agent\x00evil", clientID: "ui"},
		{name: "nul_in_client_id", clientName: "valid-client", clientID: "ui\x00evil", httpOnly: true},
	}

	for _, uc := range dryRunCases {
		t.Run(uc.tool, func(t *testing.T) {
			httpBase := uc.httpBody
			if httpBase == "" {
				httpBase = uc.args
			}
			for _, tc := range invalidCases {
				t.Run("http/"+tc.name, func(t *testing.T) {
					bodyMap := map[string]any{}
					must(t, json.Unmarshal([]byte(httpBase), &bodyMap))
					bodyMap["dry_run"] = true
					bodyMap["client_id"] = tc.clientID
					if tc.omitClientName {
						delete(bodyMap, "client_name")
					} else {
						bodyMap["client_name"] = tc.clientName
					}
					raw, err := json.Marshal(bodyMap)
					must(t, err)
					method, path, _ := strings.Cut(uc.route, " ")
					if uc.id != "" {
						path = strings.ReplaceAll(path, "{id}", uc.id)
					}
					respBody := f.request(t, method, "/api/v1"+path+uc.query, raw, http.StatusBadRequest)
					var apiErr api.ErrorResponse
					if err := json.Unmarshal(respBody, &apiErr); err != nil || apiErr.Error.Code != api.InvalidArgument {
						t.Fatalf("HTTP %s %s dry_run (%s): body=%s err=%v", method, path, tc.name, respBody, err)
					}
				})
				if !tc.httpOnly {
					t.Run("mcp/"+tc.name, func(t *testing.T) {
						argMap := map[string]any{}
						must(t, json.Unmarshal([]byte(uc.args), &argMap))
						argMap["dry_run"] = true
						if tc.omitClientName {
							delete(argMap, "client_name")
						} else {
							argMap["client_name"] = tc.clientName
						}
						res, err := f.session.CallTool(ctx, &mcp.CallToolParams{Name: uc.tool, Arguments: argMap})
						if err != nil {
							t.Fatalf("MCP %s dry_run (%s) transport err: %v", uc.tool, tc.name, err)
						}
						if !res.IsError {
							t.Fatalf("MCP %s dry_run (%s) unexpectedly succeeded: %+v", uc.tool, tc.name, res.StructuredContent)
						}
						raw, err := json.Marshal(res.StructuredContent)
						must(t, err)
						var apiErr api.ErrorResponse
						if err := json.Unmarshal(raw, &apiErr); err != nil || apiErr.Error.Code != api.InvalidArgument {
							t.Fatalf("MCP %s dry_run (%s): body=%s err=%v", uc.tool, tc.name, raw, err)
						}
					})
				}
			}
		})
	}

	if after := snapshot(); after != before {
		t.Fatalf("rejected dry-run writes mutated database state:\nbefore: %s\nafter:  %s", before, after)
	}
}
