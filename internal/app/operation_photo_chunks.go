package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/sinkerine/yeuta/api"
	"github.com/sinkerine/yeuta/internal/change"
)

type photoOperationSnapshot struct {
	ID                     int64
	Current, Before, After OperationFields
	Make, Model, Lens      string
}

type photoOperationWrite struct {
	ID            int64           `json:"id"`
	Fields        OperationFields `json:"fields"`
	Before        OperationFields `json:"before,omitempty"`
	After         OperationFields `json:"after,omitempty"`
	EffectiveLens *string         `json:"effective_lens,omitempty"`
}

func readPhotoOperationChunk(ctx context.Context, tx pgx.Tx, opID int64, ids []int64) (map[int64]photoOperationSnapshot, error) {
	// Lock rows first; under READ COMMITTED the following statement then sees
	// the memberships and journal of any writer we waited for.
	if _, err := lockOperationPhotos(ctx, tx, ids); err != nil {
		return nil, err
	}
	rows, err := tx.Query(ctx, `SELECT p.id,jsonb_build_object('rating',p.rating,'flag',p.flag,'color_label',p.color_label,'lens_profile_override',p.lens_profile_override)
  || coalesce((SELECT jsonb_object_agg('tag:'||tag_id,true) FROM photo_tags WHERE photo_id=p.id),'{}'),
  coalesce(i.before,'{}'),coalesce(i.after,'{}'),coalesce(p.camera_make,''),coalesce(p.camera_model,''),coalesce(p.lens_name,'')
 FROM photos p LEFT JOIN operation_items i ON i.operation_id=$1 AND i.photo_id=p.id WHERE p.id=ANY($2)`, opID, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := make(map[int64]photoOperationSnapshot, len(ids))
	for rows.Next() {
		var s photoOperationSnapshot
		if err := rows.Scan(&s.ID, &s.Current, &s.Before, &s.After, &s.Make, &s.Model, &s.Lens); err != nil {
			return nil, err
		}
		result[s.ID] = s
	}
	return result, rows.Err()
}

func requestedPhotoFields(current OperationFields, keys OperationFields) (OperationFields, error) {
	result := make(OperationFields, len(keys))
	for k := range keys {
		if v, ok := current[k]; ok {
			result[k] = v
			continue
		}
		if _, err := operationTagID(k); err != nil {
			return nil, err
		}
		result[k] = json.RawMessage("false")
	}
	return result, nil
}

func lockChunkTags(ctx context.Context, tx pgx.Tx, sets []OperationFields) (map[int64]bool, error) {
	ids := map[int64]bool{}
	for _, set := range sets {
		for k := range set {
			if id, err := operationTagID(k); err == nil {
				ids[id] = true
			}
		}
	}
	if len(ids) == 0 {
		return ids, nil
	}
	rows, err := tx.Query(ctx, `SELECT id FROM tags WHERE id=ANY($1) ORDER BY id FOR KEY SHARE`, slices.Sorted(maps.Keys(ids)))
	if err != nil {
		return nil, err
	}
	locked, err := pgx.CollectRows(rows, pgx.RowTo[int64])
	if err != nil {
		return nil, err
	}
	clear(ids)
	for _, id := range locked {
		ids[id] = true
	}
	return ids, nil
}

func (s PhotoOperationFields) photoWrite(snapshot photoOperationSnapshot, fields OperationFields, tags map[int64]bool) (photoOperationWrite, error) {
	w := photoOperationWrite{ID: snapshot.ID, Fields: fields}
	for _, k := range slices.Sorted(maps.Keys(fields)) {
		v := fields[k]
		switch k {
		case "rating":
			var n *int
			if json.Unmarshal(v, &n) != nil || n == nil || *n < 0 || *n > 5 {
				return w, invalid("rating must be an integer from 0 to 5")
			}
		case "flag", "color_label":
			var value string
			if json.Unmarshal(v, &value) != nil || !validPhotoChoice(k, value) {
				return w, invalid("invalid " + k)
			}
		case "lens_profile_override":
			var value *string
			if json.Unmarshal(v, &value) != nil || s.profiles == nil {
				return w, invalid("invalid lens profile override")
			}
			if value != nil {
				if !s.profiles.HasLensProfile(*value) {
					return w, notFound("lens profile not found")
				}
				w.EffectiveLens = value
			} else {
				_, id := s.profiles.Match(snapshot.Make, snapshot.Model, snapshot.Lens)
				w.EffectiveLens = &id
			}
		default:
			id, err := operationTagID(k)
			if err != nil {
				return w, err
			}
			var present *bool
			if json.Unmarshal(v, &present) != nil || present == nil {
				return w, invalid("tag membership must be a boolean")
			}
			if *present && !tags[id] {
				return w, notFound("tag not found")
			}
		}
	}
	return w, nil
}

func validPhotoChoice(key, value string) bool {
	if key == "flag" {
		return slices.Contains([]string{"none", "pick", "reject"}, value)
	}
	return slices.Contains([]string{"none", "red", "yellow", "green", "blue", "purple"}, value)
}

func writePhotoOperationChunk(ctx context.Context, tx pgx.Tx, opID int64, clientID string, writes []photoOperationWrite, record bool) error {
	if len(writes) == 0 {
		return nil
	}
	payload, err := json.Marshal(writes)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `WITH edits AS MATERIALIZED (
 SELECT * FROM jsonb_to_recordset($1::jsonb) AS e(id bigint,fields jsonb,before jsonb,after jsonb,effective_lens text)
 ), memberships AS MATERIALIZED (
 SELECT e.id,substring(k.key from 5)::bigint AS tag_id,k.value::boolean AS present
 FROM edits e CROSS JOIN LATERAL jsonb_each(e.fields) k WHERE starts_with(k.key,'tag:')
 ), removed AS (
 DELETE FROM photo_tags t USING memberships m WHERE (t.photo_id,t.tag_id)=(m.id,m.tag_id) AND NOT m.present
 ), added AS (
 INSERT INTO photo_tags(photo_id,tag_id) SELECT id,tag_id FROM memberships WHERE present ON CONFLICT DO NOTHING
 ), journal AS (
 INSERT INTO operation_items(operation_id,photo_id,before,after,result)
 SELECT $2,id,before,after,'applied' FROM edits WHERE $3
 ON CONFLICT(operation_id,photo_id) DO UPDATE SET before=excluded.before,after=excluded.after,result='applied',reason=NULL
 ) UPDATE photos p SET revision=p.revision+1,rating=coalesce((e.fields->>'rating')::smallint,p.rating),
 flag=coalesce(e.fields->>'flag',p.flag),color_label=coalesce(e.fields->>'color_label',p.color_label),
 lens_profile_override=CASE WHEN e.fields?'lens_profile_override' THEN e.fields->>'lens_profile_override' ELSE p.lens_profile_override END,
 lens_profile_id=CASE WHEN e.fields?'lens_profile_override' THEN nullif(e.effective_lens,'') ELSE p.lens_profile_id END
 FROM edits e WHERE p.id=e.id`, payload, opID, record)
	if err != nil {
		return err
	}
	ids := make([]int64, 0, len(writes))
	fields := map[string]bool{}
	for _, w := range writes {
		ids = append(ids, w.ID)
		for k := range w.Fields {
			switch {
			case strings.HasPrefix(k, "tag:"):
				k = "tags"
			case k == "lens_profile_override":
				fields["lens_profile_id"] = true
			}
			fields[k] = true
		}
	}
	return change.Record(ctx, tx, api.ChangeEvent{Kind: api.ChangePhoto, IDs: ids, Fields: slices.Sorted(maps.Keys(fields)), ClientID: clientID})
}

func editPhotoOperationChunk(ctx context.Context, tx pgx.Tx, opID int64, clientID string, edits []OperationEdit, store PhotoOperationFields) ([]api.BatchItem, error) {
	ids := make([]int64, len(edits))
	sets := make([]OperationFields, len(edits))
	for i, e := range edits {
		ids[i], sets[i] = e.PhotoID, e.Fields
	}
	tags, err := lockChunkTags(ctx, tx, sets)
	if err != nil {
		return nil, err
	}
	snapshots, err := readPhotoOperationChunk(ctx, tx, opID, ids)
	if err != nil {
		return nil, err
	}
	items := make([]api.BatchItem, 0, len(edits))
	writes := make([]photoOperationWrite, 0, len(edits))
	for _, e := range edits {
		item, write, err := preparePhotoOperationEdit(e, snapshots[e.PhotoID], store, tags)
		if err != nil {
			var domain api.Error
			if !errors.As(err, &domain) {
				return nil, err
			}
			item.Status, item.Reason = "failed", domain.Message
		}
		if item.Status == "applied" {
			writes = append(writes, write)
		}
		items = append(items, item)
	}
	return items, writePhotoOperationChunk(ctx, tx, opID, clientID, writes, true)
}

func preparePhotoOperationEdit(edit OperationEdit, s photoOperationSnapshot, store PhotoOperationFields, tags map[int64]bool) (api.BatchItem, photoOperationWrite, error) {
	item := api.BatchItem{PhotoID: edit.PhotoID, Status: "applied"}
	var write photoOperationWrite
	if s.ID == 0 {
		item.Status, item.Reason = "failed", "photo not found"
		return item, write, nil
	}
	actual, err := requestedPhotoFields(s.Current, edit.Fields)
	if err != nil {
		return item, write, err
	}
	touched, err := differentOperationFields(actual, edit.Fields)
	if err != nil {
		return item, write, err
	}
	if len(touched) == 0 {
		item.Status, item.Reason = "skipped", "no change"
		return item, write, nil
	}
	fields := make(OperationFields, len(touched))
	for _, key := range touched {
		if old, ok := s.After[key]; ok {
			conflict, err := differentOperationFields(actual, OperationFields{key: old})
			if err != nil {
				return item, write, err
			}
			if len(conflict) > 0 {
				item.Status, item.Reason = "skipped", "changed elsewhere: "+key
				return item, write, nil
			}
		} else {
			s.Before[key] = actual[key]
		}
		s.After[key], fields[key] = edit.Fields[key], edit.Fields[key]
	}
	write, err = store.photoWrite(s, fields, tags)
	write.Before, write.After = s.Before, s.After
	return item, write, err
}

func reversePhotoOperationChunk(ctx context.Context, tx pgx.Tx, opID int64, from, to, clientID string, ids []int64, store PhotoOperationFields) ([]api.BatchItem, error) {
	rows, err := tx.Query(ctx, `SELECT before,after FROM operation_items WHERE operation_id=$1 AND photo_id=ANY($2)`, opID, ids)
	if err != nil {
		return nil, err
	}
	sets, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (OperationFields, error) {
		var before, after OperationFields
		err := row.Scan(&before, &after)
		if from == "undone" {
			return after, err
		}
		return before, err
	})
	if err != nil {
		return nil, err
	}
	tags, err := lockChunkTags(ctx, tx, sets)
	if err != nil {
		return nil, err
	}
	snapshots, err := readPhotoOperationChunk(ctx, tx, opID, ids)
	if err != nil {
		return nil, err
	}
	items := make([]api.BatchItem, 0, len(ids))
	writes := make([]photoOperationWrite, 0, len(ids))
	for _, id := range ids {
		item := api.BatchItem{PhotoID: id, Status: "applied"}
		s, found := snapshots[id]
		if !found {
			item.Status, item.Reason = "skipped", "photo not found"
		} else {
			before, after := s.Before, s.After
			if from == "undone" {
				before, after = after, before
			}
			current, err := requestedPhotoFields(s.Current, after)
			if err != nil {
				return nil, err
			}
			changed, err := differentOperationFields(current, after)
			if err != nil {
				return nil, err
			}
			if len(changed) > 0 {
				item.Status, item.Reason = "skipped", "changed elsewhere: "+strings.Join(changed, ", ")
			} else {
				w, err := store.photoWrite(s, before, tags)
				if err != nil {
					var domain api.Error
					if !errors.As(err, &domain) {
						return nil, err
					}
					item.Status, item.Reason = "skipped", domain.Message
				} else {
					writes = append(writes, w)
				}
			}
		}
		items = append(items, item)
	}
	if err := writePhotoOperationChunk(ctx, tx, opID, clientID, writes, false); err != nil {
		return nil, err
	}
	result, err := json.Marshal(items)
	if err != nil {
		return nil, fmt.Errorf("encode reversal result: %w", err)
	}
	_, err = tx.Exec(ctx, `UPDATE operation_items i SET result=CASE WHEN r.status='applied' THEN $3 ELSE $4 END,reason=r.reason
 FROM jsonb_to_recordset($2::jsonb) AS r(photo_id bigint,status text,reason text) WHERE i.operation_id=$1 AND i.photo_id=r.photo_id`, opID, result, to, from)
	return items, err
}
