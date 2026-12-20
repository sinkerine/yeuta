package app

import (
	"context"
	"errors"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/sinkerine/yeuta/api"
	"github.com/sinkerine/yeuta/internal/change"
)

func (l *Library) ListTags(ctx context.Context) (api.ListTagsResult, error) {
	rows, err := l.pool.Query(ctx, `SELECT t.id,t.name,count(p.photo_id) FROM tags t LEFT JOIN photo_tags p ON p.tag_id=t.id GROUP BY t.id ORDER BY casefold(t.name COLLATE "pg_unicode_fast"),t.id`)
	if err != nil {
		return api.ListTagsResult{}, err
	}
	tags, err := pgx.CollectRows(rows, pgx.RowToStructByPos[api.Tag])
	return api.ListTagsResult{Tags: tags}, err
}

func (l *Library) UpdateTag(ctx context.Context, req api.UpdateTagRequest, source string) (api.UpdateTagResult, error) {
	if err := validateOperationSource(req.WriteRequest, source); err != nil {
		return api.UpdateTagResult{}, err
	}
	if err := req.ValidateClientID(); err != nil {
		return api.UpdateTagResult{}, err
	}
	name := strings.TrimSpace(req.Name)
	if req.TagID <= 0 || req.OperationID != nil {
		return api.UpdateTagResult{}, invalid("tag_id must be positive and operation_id is not supported")
	}
	fields := map[string]bool{
		"name":           req.Name != "",
		"destination_id": req.DestinationID != nil,
		"dry_run":        req.DryRun,
	}
	if err := api.ValidateActionFields(api.TagActionVariants(), req.Action, "", func(key string) bool { return fields[key] }); err != nil {
		return api.UpdateTagResult{}, err
	}
	if req.Action == api.TagActionRename && (name == "" || strings.ContainsRune(name, 0)) {
		return api.UpdateTagResult{}, invalid("rename requires a nonempty name")
	}
	if req.DestinationID != nil && (*req.DestinationID <= 0 || *req.DestinationID == req.TagID) {
		return api.UpdateTagResult{}, invalid("merge requires a different positive destination_id")
	}
	run := func(tx pgx.Tx) (result api.UpdateTagResult, err error) {
		// Order the entity locks and serialize spelling changes. Photo batches only
		// need KEY SHARE here, to keep a tag alive until their chunk commits.
		if err = lockTagNames(ctx, tx, true); err != nil {
			return
		}
		ids := []int64{req.TagID}
		if req.DestinationID != nil {
			ids = append(ids, *req.DestinationID)
		}
		rows, err := tx.Query(ctx, `SELECT id,name FROM tags WHERE id=ANY($1) ORDER BY id FOR UPDATE`, ids)
		if err != nil {
			return
		}
		tags, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (api.Tag, error) {
			var t api.Tag
			err := row.Scan(&t.ID, &t.Name)
			return t, err
		})
		if err != nil {
			return
		}
		names := make(map[int64]string, len(tags))
		for _, t := range tags {
			names[t.ID] = t.Name
		}
		old, found := names[req.TagID]
		if !found {
			return result, notFound("tag not found")
		}
		if req.DestinationID != nil {
			name, found = names[*req.DestinationID]
			if !found {
				return result, notFound("destination tag not found")
			}
		}
		if req.Action == api.TagActionRename {
			var duplicate bool
			err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM tags WHERE id<>$1 AND casefold(name COLLATE "pg_unicode_fast")=casefold($2::text COLLATE "pg_unicode_fast"))`, req.TagID, name).Scan(&duplicate)
			if err != nil {
				return
			}
			if duplicate {
				return result, tagRenameConflict()
			}
		}
		err = tx.QueryRow(ctx, `SELECT count(*) FROM photo_tags WHERE tag_id=$1`, req.TagID).Scan(&result.Count)
		if err != nil || req.DryRun {
			return
		}
		clientID := operationEventClient(req.WriteRequest, source)
		if req.Action == api.TagActionRename && name == old {
			return result, nil
		}
		// Tag locks fence membership edits. Lock affected photos in the same order
		// as photo batches, and version the visible tag list even on rename.
		rows, err = tx.Query(ctx, `WITH affected AS MATERIALIZED (
    SELECT p.id FROM photo_tags t JOIN photos p ON p.id=t.photo_id
    WHERE t.tag_id=$1 ORDER BY p.id FOR NO KEY UPDATE OF p
  ), revised AS (
    UPDATE photos p SET revision=p.revision+1 FROM affected a WHERE p.id=a.id RETURNING p.id
  ) SELECT id FROM revised ORDER BY id`, req.TagID)
		if err != nil {
			return
		}
		affected, err := pgx.CollectRows(rows, pgx.RowTo[int64])
		if err != nil {
			return result, err
		}
		result.Count = len(affected)
		switch req.Action {
		case api.TagActionRename:
			_, err = tx.Exec(ctx, `UPDATE tags SET name=$2 WHERE id=$1`, req.TagID, name)
			if err != nil {
				var pgErr *pgconn.PgError
				if errors.As(err, &pgErr) && pgErr.Code == "23505" {
					err = tagRenameConflict()
				}
				return
			}
		case api.TagActionMerge:
			_, err = tx.Exec(ctx, `INSERT INTO photo_tags(photo_id,tag_id) SELECT photo_id,$2 FROM photo_tags WHERE tag_id=$1 ORDER BY photo_id ON CONFLICT DO NOTHING`, req.TagID, *req.DestinationID)
			if err != nil {
				return
			}
			fallthrough
		case api.TagActionDelete:
			_, err = tx.Exec(ctx, `DELETE FROM tags WHERE id=$1`, req.TagID)
			if err != nil {
				return
			}
		}
		if req.Action != api.TagActionDelete {
			if err = rewriteSmartTag(ctx, tx, old, name, clientID); err != nil {
				return
			}
		}
		if len(affected) > 0 {
			if err = change.Record(ctx, tx, api.ChangeEvent{Kind: api.ChangePhoto, IDs: affected, Fields: []string{"tags"}, ClientID: clientID}); err != nil {
				return
			}
		}
		err = change.Record(ctx, tx, api.ChangeEvent{Kind: api.ChangeTag, IDs: ids, Fields: []string{req.Action}, ClientID: clientID})
		return
	}
	if req.DryRun {
		var out api.UpdateTagResult
		err := pgx.BeginFunc(ctx, l.pool, func(tx pgx.Tx) error { var err error; out, err = run(tx); return err })
		return out, err
	}
	return applyChange(ctx, l.pool, req.WriteRequest, run, req, source)
}

// Coordinate resolving input names with catalog-wide rename/merge/delete.
func lockTagNames(ctx context.Context, tx pgx.Tx, exclusive bool) error {
	query := `SELECT pg_advisory_xact_lock_shared(809501,1)`
	if exclusive {
		query = `SELECT pg_advisory_xact_lock(809501,1)`
	}
	_, err := tx.Exec(ctx, query)
	return err
}

func tagRenameConflict() error {
	return operationConflict("tag name already exists; merge the tags instead")
}

// Rewrite structured tag predicates, not arbitrary full-text search words.
// On deletion keep the predicate: removing it would broaden the collection.
func rewriteSmartTag(ctx context.Context, tx pgx.Tx, old, name, clientID string) error {
	rows, err := tx.Query(ctx, `UPDATE collections c SET filter=jsonb_set(filter,'{tag}',(SELECT jsonb_agg(x.name ORDER BY x.ord) FROM (
 SELECT DISTINCT ON (casefold(name COLLATE "pg_unicode_fast")) name,ord FROM (
  SELECT CASE WHEN casefold(t.name COLLATE "pg_unicode_fast")=casefold($1::text COLLATE "pg_unicode_fast") THEN $2::text ELSE t.name END AS name,ord
  FROM jsonb_array_elements_text(c.filter->'tag') WITH ORDINALITY t(name,ord)
 ) replaced ORDER BY casefold(name COLLATE "pg_unicode_fast"),ord) x)),revision=revision+1
 WHERE kind='smart' AND EXISTS(SELECT 1 FROM jsonb_array_elements_text(filter->'tag') t(name) WHERE casefold(t.name COLLATE "pg_unicode_fast")=casefold($1::text COLLATE "pg_unicode_fast")) RETURNING id`, old, name)
	if err != nil {
		return err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[int64])
	if err != nil || len(ids) == 0 {
		return err
	}
	return change.Record(ctx, tx, api.ChangeEvent{Kind: api.ChangeCollection, IDs: ids, Fields: []string{"filter"}, ClientID: clientID})
}
