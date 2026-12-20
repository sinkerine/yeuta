package parity

import (
	"encoding/json"
	"maps"
	"strings"
	"testing"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/sinkerine/yeuta/api"
)

func TestAdvertisedActionsOnBothRevisions(t *testing.T) {
	f := newFixture(t)
	seedArgumentActions(t, f)
	seedArgumentPhotos(t, f, "mcp", "")
	reset := checkpoint(t, f)
	for _, version := range []string{"2026-07-28", "2025-11-25"} {
		t.Run(version, func(t *testing.T) {
			client := mcp.NewClient(&mcp.Implementation{Name: "schema-parity", Version: "1"}, nil)
			session, err := client.Connect(t.Context(), &mcp.StreamableClientTransport{Endpoint: f.server.URL + "/mcp", HTTPClient: f.server.Client(), DisableStandaloneSSE: true}, &mcp.ClientSessionOptions{ProtocolVersion: version})
			must(t, err)
			defer func() { _ = session.Close() }()
			equal(t, session.InitializeResult().ProtocolVersion, version)
			list, err := session.ListTools(t.Context(), nil)
			must(t, err)
			schemas := map[string]*jsonschema.Resolved{}
			for _, tool := range list.Tools {
				var schema jsonschema.Schema
				must(t, json.Unmarshal(encoded(t, tool.InputSchema), &schema))
				resolved, err := schema.Resolve(nil)
				must(t, err)
				schemas[tool.Name] = resolved
			}
			cases := append(actionCases(), argumentCase{tool: "update_collection", variant: "create/smart", body: `{"action":"create","kind":"smart","name":"By text","filter":{"version":1,"text":{"query":"match"}}}`}, argumentCase{tool: "undo_operation", variant: "undo", body: `{"id":1}`}, argumentCase{tool: "undo_operation", variant: "redo", body: `{"id":2,"redo":true}`})
			check := func(tool string, args map[string]any, valid bool) {
				t.Helper()
				reset(t)
				if err := schemas[tool].Validate(args); (err == nil) != valid {
					t.Fatalf("schema %s %s: %v", tool, encoded(t, args), err)
				}
				out, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: tool, Arguments: args})
				must(t, err)
				if out.IsError == valid {
					t.Fatalf("server %s %s: %+v", tool, encoded(t, args), out.StructuredContent)
				}
			}
			for _, tc := range cases {
				args := object(t, tc.body)
				args["client_name"] = "parity"
				if tc.preview {
					args["dry_run"] = true
				}
				check(tc.tool, args, true)
				var variants []api.ActionVariant
				switch tc.tool {
				case "update_tag":
					variants = api.TagActionVariants()
				case "update_collection":
					variants = api.CollectionActionVariants()
				case "update_library_folder":
					variants = []api.ActionVariant{{Required: []string{"action", "folder"}}}
				case "undo_operation":
					variants = []api.ActionVariant{{Required: []string{"id"}}}
				}
				for _, variant := range variants {
					if variant.Action != "" && variant.Action != args["action"] {
						continue
					}
					kind, _ := args["kind"].(string)
					if variant.Kind != kind {
						continue
					}
					for _, field := range append([]string{"client_name"}, variant.Required...) {
						missing := maps.Clone(args)
						delete(missing, field)
						check(tc.tool, missing, false)
					}
					for _, field := range variant.Forbidden(variants) {
						extra := maps.Clone(args)
						// A forbidden key is rejected by presence, regardless of value. Use a
						// valid sample value (not a type error) to isolate the branch rule.
						extra[field] = forbiddenActionValue(t, field)
						check(tc.tool, extra, false)
					}
				}
			}
			for _, tool := range []string{"update_tag", "update_collection", "update_library_folder"} {
				check(tool, object(t, `{"action":"unknown","client_name":"parity"}`), false)
			}
			check("update_collection", object(t, `{"action":"create","kind":"smart","client_name":"parity","name":"Null filter","filter":null}`), false)
			check("update_collection", object(t, `{"action":"delete","client_name":"parity","collection_id":2,"base_revision":null}`), false)
			check("undo_operation", object(t, `{"id":1,"client_name":"parity","dry_run":true}`), false)
			for _, fields := range []string{`"action":"add","target":{"photo_ids":[2]}`, `"action":"remove","photo_ids":[2]`} {
				for _, preview := range []bool{false, true} {
					reset(t)
					args := object(t, `{"client_name":"parity","collection_id":3,"base_revision":0,`+fields+`}`)
					if preview {
						args["dry_run"] = true
					}
					must(t, schemas["update_collection"].Validate(args))
					before := completeArgumentState(t, f)
					out, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: "update_collection", Arguments: args})
					must(t, err)
					if !out.IsError || !strings.Contains(string(encoded(t, out.StructuredContent)), "smart collection membership is defined by its filter") {
						t.Fatal(out)
					}
					if completeArgumentState(t, f) != before {
						t.Fatal("refused smart membership write changed the catalog")
					}
				}
			}
			check("search_photos", object(t, `{"filter":{"version":1,"text":{"query":"match"}}}`), true)
			check("search_photos", object(t, `{"filter":{"version":1,"source":{"collection_id":2}},"sort":{"by":"custom"}}`), true)
			for _, source := range []string{"", `,"source":{"collection_id":3}`} {
				reset(t)
				args := object(t, `{"filter":{"version":1`+source+`},"sort":{"by":"custom"}}`)
				out, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: "search_photos", Arguments: args})
				must(t, err)
				if !out.IsError || !strings.Contains(string(encoded(t, out.StructuredContent)), "manual collection source") {
					t.Fatal(out)
				}
			}
		})
	}
}

func forbiddenActionValue(t *testing.T, key string) any {
	t.Helper()
	sample := object(t, `{"name":"Another name","destination_id":1,"kind":"manual","filter":{"version":1},"collection_id":2,"base_revision":3,"target":{"photo_ids":[1]},"photo_ids":[2],"dry_run":true,"offset":1}`)
	value, ok := sample[key]
	if !ok {
		t.Fatalf("no action-schema witness for %s", key)
	}
	return value
}
