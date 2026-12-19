package mcpserver

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/sinkerine/yeuta/api"
)

func TestPublishedToolSchemas(t *testing.T) {
	mux := http.NewServeMux()
	Register(mux, nil, nil, nil)
	server := httptest.NewServer(mux)
	defer server.Close()
	sess, err := mcp.NewClient(&mcp.Implementation{Name: "schema", Version: "1"}, nil).Connect(t.Context(), &mcp.StreamableClientTransport{Endpoint: server.URL + "/mcp"}, nil)
	requireNoError(t, err)
	defer func() { _ = sess.Close() }()
	list, err := sess.ListTools(t.Context(), nil)
	requireNoError(t, err)
	type shape struct {
		fields, required               string
		write, destructive, idempotent bool
	}
	shapes := map[string]shape{
		"search_photos":         {"filter sort offset limit", "filter", false, false, false},
		"get_filter_values":     {"filter field", "filter field", false, false, false},
		"get_photo":             {"photo_id", "photo_id", false, false, false},
		"get_photo_summaries":   {"photo_ids", "photo_ids", false, false, false},
		"get_thumbnail":         {"photo_id", "photo_id", false, false, false},
		"update_photos":         {"target dry_run rating flag color_label add_tags remove_tags offset", "target", true, true, false},
		"set_lens_profile":      {"target dry_run profile_id offset", "target profile_id", true, true, false},
		"list_tags":             {},
		"update_tag":            {"action tag_id name destination_id dry_run", "action tag_id", true, true, false},
		"list_collections":      {},
		"update_collection":     {"action collection_id base_revision name kind filter target photo_ids dry_run offset", "action", true, true, false},
		"list_operations":       {"before_id limit", "", false, false, false},
		"undo_operation":        {"id redo", "id", true, true, false},
		"create_upload":         {"file_name", "file_name", true, false, false},
		"list_library_folders":  {"folder", "", false, false, false},
		"update_library_folder": {"folder action", "folder action", true, true, false},
		"list_equipment":        {},
		"reload_equipment":      {"", "", true, true, false},
		"list_jobs":             {"state", "", false, false, false},
		"get_job":               {"job_id offset", "job_id", false, false, false},
		"cancel_job":            {"job_id", "job_id", true, true, true},
	}
	if len(list.Tools) != len(shapes) {
		t.Fatalf("tool count = %d", len(list.Tools))
	}
	schemas := map[string]map[string]any{}
	for _, tool := range list.Tools {
		want, ok := shapes[tool.Name]
		if !ok {
			t.Fatalf("unexpected tool %s", tool.Name)
		}
		if tool.Description == "" || want.write && !strings.Contains(strings.ToLower(tool.Description), "undo") {
			t.Fatalf("missing behavior description: %s: %s", tool.Name, tool.Description)
		}
		if tool.Annotations == nil || tool.Annotations.ReadOnlyHint == want.write || want.write && (tool.Annotations.DestructiveHint == nil || *tool.Annotations.DestructiveHint != want.destructive || tool.Annotations.IdempotentHint != want.idempotent) {
			t.Fatalf("annotations for %s: %+v", tool.Name, tool.Annotations)
		}
		var schema map[string]any
		requireNoError(t, json.Unmarshal([]byte(wireJSON(t, tool.InputSchema)), &schema))
		schemas[tool.Name] = schema
		var fields, required []string
		if props, ok := schema["properties"].(map[string]any); ok {
			for key := range props {
				fields = append(fields, key)
			}
		}
		if keys, ok := schema["required"].([]any); ok {
			for _, key := range keys {
				required = append(required, key.(string))
			}
		}
		wantFields, wantRequired := strings.Fields(want.fields), strings.Fields(want.required)
		if want.write {
			wantFields = append(wantFields, "client_name", "change_id")
			wantRequired = append(wantRequired, "client_name")
		}
		for _, set := range [][]string{fields, required, wantFields, wantRequired} {
			slices.Sort(set)
		}
		if schema["type"] != "object" || schema["additionalProperties"] != false || !slices.Equal(fields, wantFields) || !slices.Equal(required, wantRequired) {
			t.Fatalf("%s: fields %v want %v; required %v want %v; schema %v", tool.Name, fields, wantFields, required, wantRequired, schema)
		}
	}

	property := func(tool, path string) map[string]any {
		t.Helper()
		p := schemas[tool]
		for _, segment := range strings.Split(path, ".") {
			var next any
			if segment == "[]" {
				next = p["items"]
			} else if props, ok := p["properties"].(map[string]any); ok {
				next = props[segment]
			}
			var ok bool
			p, ok = next.(map[string]any)
			if !ok {
				t.Fatalf("%s schema has no property %s (%s)", tool, path, segment)
			}
		}
		return p
	}
	assert := func(tool, path, key string, want any) {
		t.Helper()
		p := property(tool, path)
		if got := p[key]; !reflect.DeepEqual(wireJSON(t, got), wireJSON(t, want)) {
			t.Fatalf("%s.%s %s = %v, want %v", tool, path, key, got, want)
		}
	}
	for _, test := range []struct {
		tool, path         string
		min, max, fallback int
	}{
		{"search_photos", "limit", 1, api.MaxSearchPageSize, api.DefaultSearchPageSize},
		{"list_operations", "limit", 1, api.MaxOperationPageSize, api.DefaultOperationPageSize},
		{"update_photos", "target.max_photos", api.MinFolderTargetPhotos, api.MaxFolderTargetPhotos, api.DefaultFolderTargetPhotos},
		{"set_lens_profile", "target.max_photos", api.MinFolderTargetPhotos, api.MaxFolderTargetPhotos, api.DefaultFolderTargetPhotos},
		{"update_collection", "target.max_photos", api.MinFolderTargetPhotos, api.MaxFolderTargetPhotos, api.DefaultFolderTargetPhotos},
	} {
		assert(test.tool, test.path, "type", "integer")
		assert(test.tool, test.path, "minimum", test.min)
		assert(test.tool, test.path, "maximum", test.max)
		assert(test.tool, test.path, "default", test.fallback)
	}
	for _, tool := range []string{"update_photos", "set_lens_profile", "update_collection"} {
		assert(tool, "target.photo_ids", "maxItems", nil)
		assert(tool, "target.photo_ids", "uniqueItems", nil)
		assert(tool, "target.photo_ids", "description", fmt.Sprintf("Unique positive photo IDs. At most %d explicit photo IDs; larger targets return too_many.", api.MaxExplicitTargetPhotos))
		assert(tool, "target.folder.recursive", "default", api.DefaultFolderRecursive)
		assert(tool, "dry_run", "default", false)
		assert(tool, "offset", "default", 0)
	}
	assert("update_collection", "photo_ids", "uniqueItems", nil)
	assert("update_collection", "photo_ids", "description", "Unique positive photo IDs.")
	for _, tool := range []string{"list_library_folders", "update_library_folder"} {
		assert(tool, "folder.recursive", "default", api.DefaultFolderRecursive)
	}
	assert("get_job", "offset", "description", fmt.Sprintf("Result items to skip. Each page contains at most %d items.", api.JobResultPageSize))
	assert("undo_operation", "redo", "default", false)
	assert("update_collection", "base_revision", "minimum", 0)
	assert("set_lens_profile", "profile_id", "type", []string{"string", "null"})
	assert("search_photos", "sort", "default", api.DefaultSort())
	assert("search_photos", "sort.by", "enum", []api.SortField{api.SortCaptured, api.SortImported, api.SortEdited, api.SortRating, api.SortFileName, api.SortCustom})
	assert("list_jobs", "state", "enum", []api.JobState{api.JobQueued, api.JobRunning, api.JobSucceeded, api.JobFailed, api.JobCancelled})
	assert("update_tag", "action", "enum", []string{api.TagActionRename, api.TagActionMerge, api.TagActionDelete})
	assert("update_collection", "action", "enum", []string{api.CollectionActionCreate, api.CollectionActionRename, api.CollectionActionDelete, api.CollectionActionAdd, api.CollectionActionRemove})
	assert("update_collection", "kind", "enum", []string{api.CollectionKindManual, api.CollectionKindSmart})
	assert("update_library_folder", "action", "enum", []string{api.FolderActionWatch, api.FolderActionUnwatch, api.FolderActionRescan})
	assert("get_filter_values", "field", "enum", []string{api.FacetRating, api.FacetFlag, api.FacetColorLabel, api.FacetEdited, api.FacetCaptured, api.FacetCamera, api.FacetLens, api.FacetISO, api.FacetAperture, api.FacetShutterSeconds, api.FacetFocalMM, api.FacetOrientation, api.FacetTag, api.FacetLocation})
	flags := []api.Flag{api.FlagNone, api.FlagPick, api.FlagReject}
	labels := []api.ColorLabel{api.ColorNone, api.ColorRed, api.ColorYellow, api.ColorGreen, api.ColorBlue, api.ColorPurple}
	assert("update_photos", "flag", "enum", flags)
	assert("update_photos", "color_label", "enum", labels)
	assert("update_photos", "rating", "maximum", api.MaxRating)
	assert("update_photos", "rating", "minimum", api.MinRating)
	for _, entry := range []struct{ tool, path string }{
		{"search_photos", "filter"}, {"get_filter_values", "filter"}, {"update_collection", "filter"},
		{"update_photos", "target.filter"}, {"set_lens_profile", "target.filter"}, {"update_collection", "target.filter"},
	} {
		tool, path := entry.tool, entry.path
		assert(tool, path+".version", "enum", []int{api.FilterVersion})
		assert(tool, path+".rating.op", "enum", []api.RatingOp{api.RatingGTE, api.RatingEQ, api.RatingLTE})
		assert(tool, path+".rating.value", "minimum", api.MinRating)
		assert(tool, path+".rating.value", "maximum", api.MaxRating)
		assert(tool, path+".flag.[]", "enum", flags)
		assert(tool, path+".color_label.[]", "enum", labels)
		assert(tool, path+".orientation.[]", "enum", []string{api.OrientationLandscape, api.OrientationPortrait, api.OrientationSquare})
		assert(tool, path+".text.in.[]", "enum", []api.TextField{api.TextFileName, api.TextFolder, api.TextTag, api.TextCamera, api.TextLens})
		for field, unit := range map[string]string{"iso": "ISO", "aperture": "f-number", "shutter_seconds": "seconds", "focal_mm": "millimeters", "captured": "YYYY-MM-DD"} {
			desc, _ := property(tool, path+"."+field)["description"].(string)
			if !strings.Contains(desc, unit) {
				t.Fatalf("%s.%s.%s is missing unit %s", tool, path, field, unit)
			}
		}
	}
}
