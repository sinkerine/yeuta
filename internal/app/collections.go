package app

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/sinkerine/yeuta/api"
	"github.com/sinkerine/yeuta/internal/catalog"
	"github.com/sinkerine/yeuta/internal/change"
)

const collectionOperation = "update_collection"
const collectionFields = `id,name,kind,filter,revision`

type CollectionUpdate struct {
	api.UpdateCollectionResult
	Target *TargetBatch `json:"-"`
}

type collectionMembership struct {
	ID           int64 `json:"id"`
	BaseRevision int64 `json:"base_revision"`
	Add          bool  `json:"add"`
}

func scanCollection(row pgx.Row) (c api.Collection, err error) {
	err = row.Scan(&c.ID, &c.Name, &c.Kind, &c.Filter, &c.Revision)
	if errors.Is(err, pgx.ErrNoRows) {
		err = notFound("collection not found")
	}
	return
}

func (l *Library) ListCollections(ctx context.Context) (api.ListCollectionsResult, error) {
	rows, err := l.pool.Query(ctx, `SELECT `+collectionFields+` FROM collections ORDER BY id`)
	if err != nil {
		return api.ListCollectionsResult{}, err
	}
	list, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (api.Collection, error) { return scanCollection(row) })
	return api.ListCollectionsResult{Collections: list}, err
}

func (l *Library) UpdateCollection(ctx context.Context, req api.UpdateCollectionRequest, source string, offset int) (CollectionUpdate, error) {
	var out CollectionUpdate
	if err := validateOperationSource(req.WriteRequest, source); err != nil {
		return out, err
	}
	if err := req.ValidateClientID(); err != nil {
		return out, err
	}
	name := strings.TrimSpace(req.Name)
	if (req.Action == api.CollectionActionCreate || req.Action == api.CollectionActionRename) && (name == "" || strings.ContainsRune(name, 0)) {
		return out, invalid("name must not be empty or contain NUL")
	}
	if req.Action == api.CollectionActionCreate {
		if req.CollectionID != nil || req.BaseRevision != nil || req.Target != nil || req.PhotoIDs != nil || req.DryRun || req.OperationID != nil {
			return out, invalid("unexpected collection create fields")
		}
		if req.Kind != api.CollectionKindManual && req.Kind != api.CollectionKindSmart || (req.Kind == api.CollectionKindSmart) != (req.Filter != nil) {
			return out, invalid("kind must be manual without a filter or smart with a filter")
		}
		result, err := applyChange(ctx, l.pool, req.WriteRequest, func(tx pgx.Tx) (api.UpdateCollectionResult, error) {
			if req.Filter != nil {
				if err := catalog.ValidateFilter(ctx, tx, *req.Filter); err != nil {
					return api.UpdateCollectionResult{}, err
				}
			}
			c, err := scanCollection(tx.QueryRow(ctx, `INSERT INTO collections(name,kind,filter) VALUES($1,$2,$3) RETURNING `+collectionFields, name, req.Kind, req.Filter))
			if err != nil {
				return api.UpdateCollectionResult{}, err
			}
			return api.UpdateCollectionResult{Collection: &c}, recordCollection(ctx, tx, c.ID, operationEventClient(req.WriteRequest, source), "created")
		}, req, source)
		return CollectionUpdate{UpdateCollectionResult: result}, err
	}
	if req.CollectionID == nil || *req.CollectionID <= 0 || req.BaseRevision == nil || *req.BaseRevision < 0 {
		return out, invalid("collection_id and nonnegative base_revision are required")
	}
	if req.Filter != nil || req.Kind != "" || req.Action != api.CollectionActionRename && req.Name != "" {
		return out, invalid("unexpected collection update fields")
	}
	id := *req.CollectionID
	switch req.Action {
	case api.CollectionActionAdd, api.CollectionActionRemove:
		if req.Action == api.CollectionActionAdd && (req.Target == nil || req.PhotoIDs != nil) || req.Action == api.CollectionActionRemove && (req.Target != nil || len(req.PhotoIDs) == 0) {
			return out, invalid("add requires target; remove requires photo_ids")
		}
		target := api.Target{PhotoIDs: req.PhotoIDs}
		if req.Target != nil {
			target = *req.Target
		}
		batch, err := l.runTargetBatch(ctx, api.TargetWriteRequest{WriteRequest: req.WriteRequest, Target: target, DryRun: req.DryRun}, source, collectionOperation, req, photoPatch{Collection: &collectionMembership{ID: id, BaseRevision: *req.BaseRevision, Add: req.Action == api.CollectionActionAdd}}, PhotoOperationFields{}, offset)
		if err == nil {
			out.Target = &batch
		}
		return out, err
	case api.CollectionActionDelete, api.CollectionActionRename:
		if req.Target != nil || req.PhotoIDs != nil || req.OperationID != nil {
			return out, invalid("unexpected collection update fields")
		}
	default:
		return out, invalid("invalid collection action")
	}
	run := func(tx pgx.Tx) (api.UpdateCollectionResult, error) {
		var result api.UpdateCollectionResult
		current, err := scanCollection(tx.QueryRow(ctx, `SELECT `+collectionFields+` FROM collections WHERE id=$1 FOR UPDATE`, id))
		if err != nil {
			return result, err
		}
		if err = checkCollectionRevision(current, *req.BaseRevision); err != nil {
			return result, err
		}
		ids, err := catalog.FilterPhotoIDs(ctx, tx, api.Filter{Version: api.FilterVersion, Source: &api.FilterSource{CollectionID: &id}}, nil)
		if err != nil {
			return result, err
		}
		result.Count = len(ids)
		if req.DryRun {
			return result, nil
		}
		field := "deleted"
		if req.Action == api.CollectionActionDelete {
			_, err = tx.Exec(ctx, `DELETE FROM collections WHERE id=$1`, id)
		} else {
			field = "name"
			if current.Name == name {
				result.Collection = &current
				return result, nil
			}
			current, err = scanCollection(tx.QueryRow(ctx, `UPDATE collections SET name=$2,revision=revision+1 WHERE id=$1 RETURNING `+collectionFields, id, name))
			result.Collection = &current
		}
		if err != nil {
			return result, err
		}
		return result, recordCollection(ctx, tx, id, operationEventClient(req.WriteRequest, source), field)
	}
	if req.DryRun {
		err := pgx.BeginFunc(ctx, l.pool, func(tx pgx.Tx) error { var err error; out.UpdateCollectionResult, err = run(tx); return err })
		return out, err
	}
	result, err := applyChange(ctx, l.pool, req.WriteRequest, run, req, source)
	return CollectionUpdate{UpdateCollectionResult: result}, err
}

func checkCollectionRevision(c api.Collection, revision int64) error {
	if c.Revision != revision {
		return api.Error{Code: api.Conflict, Message: "collection changed elsewhere", Details: map[string]any{"current": c}}
	}
	return nil
}

func (m *collectionMembership) accept(ctx context.Context, tx pgx.Tx, opID int64) error {
	if m == nil {
		return nil
	}
	c, err := scanCollection(tx.QueryRow(ctx, `SELECT `+collectionFields+` FROM collections WHERE id=$1 FOR UPDATE`, m.ID))
	if err != nil {
		return err
	}
	if c.Kind != api.CollectionKindManual {
		return invalid("smart collection membership is defined by its filter")
	}
	if err := checkCollectionRevision(c, m.BaseRevision); err != nil {
		return err
	}
	if opID == 0 {
		return nil
	}
	tag, err := tx.Exec(ctx, `UPDATE operations SET collection_id=$2 WHERE id=$1 AND (collection_id IS NULL OR collection_id=$2)`, opID, m.ID)
	if err == nil && tag.RowsAffected() == 0 {
		return operationConflict("operation belongs to another collection")
	}
	return err
}

func recordCollection(ctx context.Context, tx pgx.Tx, id int64, clientID, field string) error {
	return change.Record(ctx, tx, api.ChangeEvent{Kind: api.ChangeCollection, IDs: []int64{id}, Fields: []string{field}, ClientID: clientID})
}

// Collection chunks lock the collection first, then photo rows in ascending
// order. Positions are monotonic even if a photo was removed and later undone.
func collectionChunk(ctx context.Context, tx pgx.Tx, opID, collectionID int64, clientID string, ids []int64, add bool, from, to string) ([]api.BatchItem, error) {
	var next int64
	err := tx.QueryRow(ctx, `SELECT next_position FROM collections WHERE id=$1 FOR UPDATE`, collectionID).Scan(&next)
	gone := errors.Is(err, pgx.ErrNoRows)
	if err != nil && !gone {
		return nil, err
	}
	var found map[int64]bool
	if !gone {
		// The sequence is durable; also respect position rows imported before a
		// collection was first edited by this server.
		if add {
			if err := tx.QueryRow(ctx, `SELECT greatest($2::bigint,coalesce(max(position)+1,0)) FROM collection_photos WHERE collection_id=$1`, collectionID, next).Scan(&next); err != nil {
				return nil, err
			}
		}
		found, err = lockOperationPhotos(ctx, tx, ids)
		if err != nil {
			return nil, err
		}
	}
	type positions struct {
		ID                     int64
		Current, Before, After *int64
		Journal                bool
	}
	snapshots := map[int64]positions{}
	if !gone {
		rows, err := tx.Query(ctx, `SELECT p.id,c.position,(o.before->>'position')::bigint,(o.after->>'position')::bigint,o.photo_id IS NOT NULL
   FROM unnest($1::bigint[]) p(id) LEFT JOIN collection_photos c ON c.collection_id=$2 AND c.photo_id=p.id
   LEFT JOIN operation_items o ON o.operation_id=$3 AND o.photo_id=p.id`, ids, collectionID, opID)
		if err != nil {
			return nil, err
		}
		values, err := pgx.CollectRows(rows, pgx.RowToStructByPos[positions])
		if err != nil {
			return nil, err
		}
		for _, v := range values {
			snapshots[v.ID] = v
		}
	}
	type edit struct {
		ID     int64  `json:"id"`
		Before *int64 `json:"before_position"`
		After  *int64 `json:"after_position"`
		Status string `json:"status"`
		Reason string `json:"reason,omitempty"`
	}
	writes := make([]edit, 0, len(ids))
	items := make([]api.BatchItem, 0, len(ids))
	applied := 0
	for _, id := range ids {
		s := snapshots[id]
		e := edit{ID: id, Before: s.Current, Status: "applied"}
		switch {
		case gone:
			e.Status, e.Reason = "skipped", "collection not found"
			if from == "" {
				e.Status = "failed"
			}
		case !found[id]:
			e.Status, e.Reason = "skipped", "photo not found"
			if from == "" {
				e.Status = "failed"
			}
		case from != "":
			want, restore := s.After, s.Before
			if from == "undone" {
				want, restore = restore, want
			}
			if !samePosition(s.Current, want) {
				e.Status, e.Reason = "skipped", "changed elsewhere: collection membership"
			} else {
				e.After = restore
			}
		case add == (s.Current != nil):
			e.Status, e.Reason = "skipped", "no change"
		case !samePosition(s.Current, s.After) && s.Journal:
			e.Status, e.Reason = "skipped", "changed elsewhere: collection membership"
		default:
			if s.Journal {
				e.Before = s.Before
			}
			if add {
				position := next
				next++
				e.After = &position
			}
		}
		if e.Status == "applied" {
			applied++
		}
		writes = append(writes, e)
		items = append(items, api.BatchItem{PhotoID: id, Status: e.Status, Reason: e.Reason})
	}
	if len(items) == 0 {
		return items, nil
	}
	raw, err := json.Marshal(writes)
	if err != nil {
		return nil, err
	}
	_, err = tx.Exec(ctx, `WITH edits AS MATERIALIZED (SELECT * FROM jsonb_to_recordset($1::jsonb) AS e(id bigint,before_position bigint,after_position bigint,status text,reason text)),
  removed AS (DELETE FROM collection_photos p USING edits e WHERE p.collection_id=$2 AND p.photo_id=e.id AND e.status='applied' AND e.after_position IS NULL),
  added AS (INSERT INTO collection_photos(collection_id,photo_id,position) SELECT $2,id,after_position FROM edits WHERE status='applied' AND after_position IS NOT NULL ON CONFLICT(collection_id,photo_id) DO UPDATE SET position=excluded.position),
  journal AS (INSERT INTO operation_items(operation_id,photo_id,before,after,result) SELECT $3,id,jsonb_build_object('position',before_position),jsonb_build_object('position',after_position),'applied' FROM edits WHERE $4='' AND status='applied' ON CONFLICT(operation_id,photo_id) DO UPDATE SET after=excluded.after,result='applied',reason=NULL),
  reversed AS (UPDATE operation_items o SET result=CASE WHEN e.status='applied' THEN $5 ELSE $4 END,reason=e.reason FROM edits e WHERE $4<>'' AND o.operation_id=$3 AND o.photo_id=e.id)
  UPDATE collections SET revision=revision+1,next_position=$6 WHERE id=$2 AND $7::boolean`, raw, collectionID, opID, from, to, next, applied > 0)
	if err != nil {
		return nil, err
	}
	if applied > 0 {
		err = recordCollection(ctx, tx, collectionID, clientID, "membership")
	}
	return items, err
}

func samePosition(a, b *int64) bool { return a == nil && b == nil || a != nil && b != nil && *a == *b }
