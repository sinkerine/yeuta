package parity

import (
	"slices"
	"strings"
	"testing"

	"github.com/sinkerine/yeuta/api"
)

func TestRequestArgumentCoverage(t *testing.T) {
	httpSide, mcpSide := newFixture(t), newFixture(t)
	for _, side := range []struct {
		f          fixture
		source, id string
	}{{httpSide, "web", "browser"}, {mcpSide, "mcp", ""}} {
		seedArgumentActions(t, side.f)
		seedArgumentPhotos(t, side.f, side.source, side.id)
	}
	cases := phaseOneArgumentCases(t)
	list, err := mcpSide.session.ListTools(t.Context(), nil)
	must(t, err)
	seen := map[string]map[string]bool{}
	runArgumentCases(t, httpSide, mcpSide, cases, seen)
	for _, tool := range list.Tools {
		root := object(t, string(encoded(t, tool.InputSchema)))
		fields := schemaArgumentFields(root, "")
		variants := []api.ActionVariant{{}}
		switch tool.Name {
		case "update_tag":
			variants = api.TagActionVariants()
		case "update_collection":
			variants = api.CollectionActionVariants()
		case "update_library_folder":
			variants = nil
			for _, action := range api.FolderActions() {
				variants = append(variants, api.ActionVariant{Action: action})
			}
		case "undo_operation":
			variants = []api.ActionVariant{{Action: "undo"}, {Action: "redo"}}
		}
		for _, variant := range variants {
			label := variant.Action
			if variant.Kind != "" {
				label += "/" + variant.Kind
			}
			labels := []string{label}
			if tool.Name == "update_collection" && (label == api.CollectionActionRename || label == api.CollectionActionDelete) {
				labels = []string{label + "/manual", label + "/smart"}
			}
			for _, label := range labels {
				key := tool.Name + "/" + label
				witness, ok := seen[key]
				if !ok {
					t.Errorf("missing request case: %s", key)
					continue
				}
				forbidden := variant.Forbidden(variants)
				for _, field := range fields {
					top, _, _ := strings.Cut(field, ".")
					if slices.Contains(forbidden, top) {
						continue
					}
					if exclusionReason(tool.Name, label, field) != "" {
						continue
					}
					if !witness[field] {
						t.Errorf("%s: no distinguishing parity case for %s", key, field)
					}
				}
			}
		}
	}
}

// The SDK schemas reflect the request structs, including transport-only offset
// fields. Walk nested objects (and future array item objects) as well as roots.
func schemaArgumentFields(schema map[string]any, prefix string) []string {
	var fields []string
	if props, ok := schema["properties"].(map[string]any); ok {
		for key, value := range props {
			path := prefix + key
			fields = append(fields, path)
			fields = append(fields, schemaArgumentFields(value.(map[string]any), path+".")...)
		}
	}
	if items, ok := schema["items"].(map[string]any); ok {
		fields = append(fields, schemaArgumentFields(items, strings.TrimSuffix(prefix, ".")+"[].")...)
	}
	slices.Sort(fields)
	return fields
}

// client_id and operation_id are intentionally absent from the SDK request
// schemas: they are HTTP-only ownership and batching metadata. Unlike
// change_id, neither is accepted by the MCP transport.
func exclusionReason(tool, variant, field string) string {
	switch {
	case tool == "undo_operation" && variant == "undo" && field == "redo":
		return "undo is the default when redo is absent or false; redo=true is checked separately"
	case tool == "update_library_folder" && field == "folder.recursive":
		return "only listing uses recursive; watcher configuration and one-off rescan are per named folder"
	}
	return ""
}

func seedArgumentPhotos(t *testing.T, f fixture, source, clientID string) {
	t.Helper()
	_, err := f.pool.Exec(t.Context(), `INSERT INTO photos(quick_key,rating,flag,color_label,captured_local,edited_at,camera_model,lens_name,iso,aperture,shutter_seconds,focal_mm,orientation,camera_make)
 SELECT decode(repeat('03',32),'hex'),2+g%4,'pick','blue','2026-04-03'::timestamp+g*interval '1 minute',
 '2026-04-01','Aster','Prime',320,2.8,0.004,50,1,'Sample' FROM generate_series(4,29) g;
 INSERT INTO computers(name,kind) VALUES ('portable','desktop'),('archive','desktop');
 INSERT INTO library_roots(computer_id,name,path) SELECT id,name,'.' FROM computers WHERE kind='desktop' ORDER BY name;
 INSERT INTO photo_files(photo_id,root_id,rel_path,file_name,size,mtime)
 SELECT p.id,r.id,(CASE WHEN p.id=7 AND r.name='photos' THEN 'wrong' WHEN p.id=4 THEN 'trip' ELSE 'trip/sub' END)||'/'||p.id||'.arw',
 (CASE WHEN p.id=8 THEN 'miss' ELSE 'match' END)||p.id||'.arw',p.id,now()
 FROM photos p CROSS JOIN library_roots r WHERE p.id>=4 AND (r.name='photos' OR r.name='portable' AND p.id<>21 OR r.name='archive' AND p.id=22);
 INSERT INTO tags(name) VALUES ('Wanted'),('Other tag');
 INSERT INTO photo_tags(photo_id,tag_id) SELECT id,CASE WHEN id=20 THEN 4 ELSE 3 END FROM photos WHERE id>=4;
 INSERT INTO collection_photos(collection_id,photo_id,position) SELECT 2,id,id FROM photos WHERE id>=4 AND id<>7;
 UPDATE collections SET next_position=30 WHERE id=2;
 UPDATE photos SET camera_make='match' WHERE id=8;
 UPDATE photos SET rating=1 WHERE id=9;
 UPDATE photos SET flag='reject' WHERE id=10;
 UPDATE photos SET color_label='red' WHERE id=11;
 UPDATE photos SET edited_at=NULL WHERE id=12;
 UPDATE photos SET captured_local='2026-04-04' WHERE id=13;
 UPDATE photos SET camera_model='Wrong' WHERE id=14;
 UPDATE photos SET lens_name='Wrong' WHERE id=15;
 UPDATE photos SET iso=100 WHERE id=16;
 UPDATE photos SET aperture=5.6 WHERE id=17;
 UPDATE photos SET shutter_seconds=0.2 WHERE id=18;
 UPDATE photos SET orientation=2 WHERE id=19;
 UPDATE photos SET focal_mm=120 WHERE id=23;
 UPDATE photos SET iso=800 WHERE id=24;
 UPDATE photos SET aperture=1.2 WHERE id=25;
 UPDATE photos SET shutter_seconds=0.0001 WHERE id=26;
 UPDATE photos SET focal_mm=35 WHERE id=27;
 UPDATE photos SET captured_local='2026-04-02' WHERE id=28;
 UPDATE photos SET lens_name='Wrong' WHERE id=29;`)
	must(t, err)
	// Seed independent operations in each transport's own identity.
	_, err = f.pool.Exec(t.Context(), `INSERT INTO operations(type,source,client_id,client_name,state) VALUES
 ('update_photos',$1,$2,'parity','applied'),('update_photos',$1,$2,'parity','undone'),('update_photos',$1,$2,'parity','applied')`, source, clientID)
	must(t, err)
	_, err = f.pool.Exec(t.Context(), `INSERT INTO operation_items(operation_id,photo_id,before,after,result) VALUES
 (1,2,'{"rating":2}','{"rating":4}','applied'),(2,3,'{"rating":1}','{"rating":5}','applied')`)
	must(t, err)
}

func phaseOneArgumentCases(t *testing.T) []argumentCase {
	t.Helper()
	filter := object(t, `{"version":1,"source":{"folder":{"root":"photos","path":"trip","recursive":true}},"text":{"query":"match","in":["file_name"]},"rating":{"op":"gte","value":2},"flag":["pick"],"color_label":["blue"],"edited":true,"captured":{"from":"2026-04-03","to":"2026-04-03"},"camera":["Aster"],"lens":["Prime"],"iso":{"min":200,"max":400},"aperture":{"min":2,"max":4},"shutter_seconds":{"min":0.001,"max":0.008},"focal_mm":{"min":45,"max":70},"orientation":["landscape"],"tag":["Wanted"],"location":{"on":["portable"],"not_on":["archive"]}}`)
	cases := actionCases()
	add := func(tool, variant string, args map[string]any, preview bool) {
		cases = append(cases, argumentCase{tool: tool, variant: variant, body: string(encoded(t, args)), preview: preview})
	}
	// Supply the rich filter through every request that can carry it, not just search.
	add("search_photos", "", map[string]any{"filter": filter, "sort": map[string]any{"by": "rating", "desc": true}, "offset": 1, "limit": 1}, false)
	add("search_photos", "", map[string]any{"filter": filter, "sort": map[string]any{"by": "rating", "desc": true}, "limit": 1}, false)
	collectionFilter := object(t, string(encoded(t, filter)))
	collectionFilter["source"] = map[string]any{"collection_id": 2}
	add("search_photos", "", map[string]any{"filter": collectionFilter, "sort": map[string]any{"by": "custom"}, "limit": 2}, false)
	for _, field := range []string{"flag", "rating"} {
		add("get_filter_values", "", map[string]any{"filter": filter, "field": field}, false)
		add("get_filter_values", "", map[string]any{"filter": collectionFilter, "field": field}, false)
	}
	for _, saved := range []map[string]any{filter, collectionFilter} {
		add("update_collection", "create/smart", map[string]any{"action": "create", "kind": "smart", "name": "Match selection", "filter": saved}, false)
	}
	targetFilter := object(t, string(encoded(t, filter)))
	delete(targetFilter, "source")
	for _, tc := range []struct{ tool, variant, body string }{
		{"update_photos", "", `{"rating":5,"flag":"reject","color_label":"purple","add_tags":["Road"],"remove_tags":["Town"]}`},
		{"set_lens_profile", "", `{"profile_id":"new-lens"}`},
		{"update_collection", "add", `{"action":"add","collection_id":2,"base_revision":3}`},
	} {
		args := object(t, tc.body)
		if tc.tool != "update_collection" {
			args["target"] = map[string]any{"photo_ids": []int{2}}
			add(tc.tool, tc.variant, args, false)
		}
		args["offset"] = 1
		target := map[string]any{"folder": map[string]any{"root": "photos", "path": "trip", "recursive": true}, "filter": targetFilter}
		args["target"] = target
		add(tc.tool, tc.variant, args, true)
		target["max_photos"] = 1
		add(tc.tool, tc.variant, args, true)
	}
	cases = append(cases, []argumentCase{
		{tool: "update_collection", variant: "remove", body: `{"action":"remove","collection_id":2,"base_revision":3,"photo_ids":[2,3],"offset":1}`, preview: true},
		{tool: "get_photo", body: `{"photo_id":2}`}, {tool: "get_thumbnail", body: `{"photo_id":2}`},
		{tool: "get_photo_summaries", body: `{"photo_ids":[2,1]}`},
		{tool: "list_tags", body: `{}`}, {tool: "list_collections", body: `{}`},
		{tool: "list_operations", body: `{"before_id":3,"limit":1}`},
		{tool: "undo_operation", variant: "undo", body: `{"id":1,"redo":false}`},
		{tool: "undo_operation", variant: "redo", body: `{"id":2,"redo":true}`},
		{tool: "create_upload", body: `{"file_name":"parity-original.arw"}`},
		{tool: "list_library_folders", body: `{"folder":{"root":"photos","path":"trip","recursive":true}}`},
		{tool: "list_equipment", body: `{}`}, {tool: "reload_equipment", body: `{}`},
		{tool: "list_jobs", body: `{"state":"running"}`}, {tool: "get_job", body: `{"job_id":3,"offset":500}`},
		{tool: "cancel_job", body: `{"job_id":2}`},
	}...)
	return cases
}
