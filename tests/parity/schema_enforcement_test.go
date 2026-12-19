package parity

import (
	"encoding/json"
	"fmt"
	"maps"
	"strings"
	"testing"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/sinkerine/yeuta/api"
)

func TestPublishedSchemasEnforcedOnBothRevisions(t *testing.T) {
	f := newFixture(t)
	seedArgumentActions(t, f)
	seedArgumentPhotos(t, f, "mcp", "")
	reset := checkpoint(t, f)
	for _, version := range []string{"2026-07-28", "2025-11-25"} {
		t.Run(version, func(t *testing.T) {
			client := mcp.NewClient(&mcp.Implementation{Name: "schema-enforcement", Version: "1"}, nil)
			session, err := client.Connect(t.Context(), &mcp.StreamableClientTransport{Endpoint: f.server.URL + "/mcp", HTTPClient: f.server.Client(), DisableStandaloneSSE: true}, &mcp.ClientSessionOptions{ProtocolVersion: version})
			must(t, err)
			defer func() { _ = session.Close() }()
			equal(t, session.InitializeResult().ProtocolVersion, version)
			tools, err := session.ListTools(t.Context(), nil)
			must(t, err)
			cases := phaseOneArgumentCases(t)
			cases = append(cases, argumentCase{tool: "set_lens_profile", body: `{"target":{"photo_ids":[2]},"profile_id":null}`}, argumentCase{tool: "update_library_folder", variant: "root", body: `{"action":"watch","folder":{"root":"photos","path":""}}`})
			for _, tool := range tools.Tools {
				t.Run(tool.Name, func(t *testing.T) {
					var schema jsonschema.Schema
					must(t, json.Unmarshal(encoded(t, tool.InputSchema), &schema))
					resolved, err := schema.Resolve(nil)
					must(t, err)
					var bases []map[string]any
					for _, tc := range cases {
						if tc.tool != tool.Name {
							continue
						}
						args := object(t, tc.body)
						if argumentWrite(tc.tool) {
							args["client_name"] = "parity"
							args["change_id"] = parityChangeID
						}
						if tc.preview {
							args["dry_run"] = true
						}
						if target, ok := args["target"].(map[string]any); ok && target["max_photos"] != nil {
							target["max_photos"] = api.MaxFolderTargetPhotos
						} // keep the property, but give this seed an attainable cap
						bases = append(bases, args)
					}
					if len(bases) == 0 {
						t.Fatal("no valid seed for published tool")
					}
					checkInvalid := func(t *testing.T, label string, args map[string]any, before, field string) {
						t.Helper()
						got, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: tool.Name, Arguments: args})
						must(t, err)
						var response api.ErrorResponse
						must(t, json.Unmarshal(encoded(t, got.StructuredContent), &response))
						if !got.IsError || response.Error.Code != api.InvalidArgument || response.Error.Message == "" || response.Error.Details != nil || (strings.Contains(response.Error.Message, "probe-private-value") || strings.Contains(response.Error.Message, "probe-outside-enum")) {
							t.Errorf("%s: expected safe invalid_argument; got %v", label, got.StructuredContent)
						}
						if field != "" && !strings.Contains(response.Error.Message, field) {
							t.Errorf("%s: error does not identify %s: %q", label, field, response.Error.Message)
						}
						if completeArgumentState(t, f) != before {
							t.Fatalf("%s: invalid request changed stored state", label)
						}
					}
					for _, probe := range explicitSchemaRegressions(t, tool.Name) {
						t.Run("reported "+probe.field, func(t *testing.T) {
							reset(t)
							if resolved.Validate(probe.args) == nil {
								t.Fatal("published schema accepts a reported bypass")
							}
							checkInvalid(t, "reported bypass", probe.args, completeArgumentState(t, f), probe.field)
						})
					}
					seen := map[string]bool{}
					for _, base := range bases {
						reset(t)
						must(t, resolved.Validate(base))
						fResult, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: tool.Name, Arguments: base})
						must(t, err)
						if fResult.IsError {
							t.Fatalf("valid seed %s refused: %v", encoded(t, base), fResult.StructuredContent)
						}
						reset(t)
						before := completeArgumentState(t, f)
						probeSchema(base, &schema, "", func(label string, candidate any) {
							args := candidate.(map[string]any)
							// Some mutations, including omitting an optional key or selecting
							// another valid action branch, are not forbidden by the actual schema.
							if resolved.Validate(args) == nil {
								allowsNull := tool.Name == "set_lens_profile" && label == "/profile_id null"
								if strings.HasSuffix(label, " null") && !allowsNull {
									t.Errorf("schema unexpectedly allows %s", label)
								}
								return
							}
							key := label + string(encoded(t, args))
							if seen[key] {
								return
							}
							seen[key] = true
							checkInvalid(t, label, args, before, "")
						})
					}
				})
			}
		})
	}
}

type schemaRegression struct {
	field string
	args  map[string]any
}

func explicitSchemaRegressions(t *testing.T, tool string) []schemaRegression {
	var cases []schemaRegression
	add := func(field, body string) {
		args := object(t, body)
		args["client_name"] = "parity"
		args["change_id"] = parityChangeID
		cases = append(cases, schemaRegression{field: field, args: args})
	}
	switch tool {
	case "update_tag":
		add("dry_run", `{"action":"rename","tag_id":2,"name":"Must not rename","dry_run":null}`)
	case "undo_operation":
		add("redo", `{"id":1,"redo":null}`)
	case "update_library_folder":
		add("path", `{"action":"watch","folder":{"root":"photos"}}`)
		add("path", `{"action":"watch","folder":{"root":"photos","path":null}}`)
		add("recursive", `{"action":"watch","folder":{"root":"photos","path":"","recursive":null}}`)
	}
	return cases
}

// Probe only one change at a time. Reconstruct each parent on the way out
// without altering the valid exemplar. The resolved schema decides which
// changes are forbidden, including action-dependent requirements.
func probeSchema(value any, schema *jsonschema.Schema, path string, emit func(string, any)) {
	switch typed := value.(type) {
	case map[string]any:
		unknown := maps.Clone(typed)
		unknown["probe_unknown"] = true
		emit(path+" unknown property", unknown)
		for key, property := range schema.Properties {
			current, present := typed[key]
			replace := func(label string, next any) {
				candidate := maps.Clone(typed)
				candidate[key] = next
				emit(label, candidate)
			}
			field := path + "/" + key
			if present {
				missing := maps.Clone(typed)
				delete(missing, key)
				emit(field+" omitted", missing)
			}
			probeValue(property, field, replace)
			if present {
				probeSchema(current, property, field, replace)
			}
		}
	case []any:
		if schema.Items == nil || len(typed) == 0 {
			return
		}
		item := path + "/0"
		replace := func(label string, next any) {
			candidate := append([]any(nil), typed...)
			candidate[0] = next
			emit(label, candidate)
		}
		probeValue(schema.Items, item, replace)
		probeSchema(typed[0], schema.Items, item, replace)
	}
}

func probeValue(schema *jsonschema.Schema, path string, emit func(string, any)) {
	emit(path+" null", nil)
	wrong := any("probe-private-value")
	if schema.Type == "string" || len(schema.Types) > 0 && strings.Contains(strings.Join(schema.Types, " "), "string") {
		wrong = map[string]any{"probe-private-value": true}
	}
	emit(path+" wrong type", wrong)
	if len(schema.Enum) > 0 {
		bad := any("probe-outside-enum")
		if schema.Type == "integer" {
			bad = -100
		}
		emit(path+" outside enum", bad)
	}
	for _, bound := range []struct {
		name  string
		limit *float64
		step  float64
	}{{"minimum", schema.Minimum, -1}, {"maximum", schema.Maximum, 1}, {"exclusiveMinimum", schema.ExclusiveMinimum, 0}, {"exclusiveMaximum", schema.ExclusiveMaximum, 0}} {
		if bound.limit != nil {
			emit(path+" "+bound.name, *bound.limit+bound.step)
		}
	}
	if schema.MinLength != nil && *schema.MinLength > 0 {
		emit(path+" minLength", strings.Repeat("x", *schema.MinLength-1))
	}
	if schema.MaxLength != nil {
		emit(path+" maxLength", strings.Repeat("x", *schema.MaxLength+1))
	}
	for _, bound := range []struct {
		name  string
		limit *int
		step  int
	}{{"minItems", schema.MinItems, -1}, {"maxItems", schema.MaxItems, 1}} {
		if bound.limit != nil && *bound.limit+bound.step >= 0 {
			n := *bound.limit + bound.step
			sample := make([]any, n)
			for i := range sample {
				sample[i] = i + 1
			}
			emit(fmt.Sprintf("%s %s", path, bound.name), sample)
		}
	}
}
