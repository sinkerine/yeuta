package app

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/sinkerine/yeuta/api"
	"github.com/sinkerine/yeuta/internal/catalog"
)

const (
	updatePhotosOperation   = "update_photos"
	setLensProfileOperation = "set_lens_profile"
)

type photoPatch struct {
	Collection *collectionMembership `json:"collection,omitempty"`
	Fields     OperationFields       `json:"fields"`
	AddTags    []string              `json:"add_tags,omitempty"`
	RemoveTags []string              `json:"remove_tags,omitempty"`
}

func (p photoPatch) edits(ids []int64) []OperationEdit {
	edits := make([]OperationEdit, len(ids))
	for i, id := range ids {
		edits[i] = OperationEdit{PhotoID: id, Fields: p.Fields}
	}
	return edits
}

func cleanTagNames(names []string) ([]string, error) {
	result := make([]string, 0, len(names))
	for _, name := range names {
		name = strings.TrimSpace(name)
		if name == "" || strings.ContainsRune(name, 0) {
			return nil, invalid("tag name must not be empty or contain NUL")
		}
		result = append(result, name)
	}
	return result, nil
}

func (p *photoPatch) resolveTags(ctx context.Context, tx pgx.Tx) error {
	if len(p.AddTags)+len(p.RemoveTags) == 0 {
		return nil
	}
	if err := lockTagNames(ctx, tx, false); err != nil {
		return err
	}
	// Use the same Unicode case folding as the catalog's unique index. Pick the first supplied
	// spelling, and insert in canonical order so concurrent adds cannot deadlock.
	_, err := tx.Exec(ctx, `INSERT INTO tags(name) SELECT DISTINCT ON (casefold(name COLLATE "pg_unicode_fast")) name FROM unnest($1::text[]) WITH ORDINALITY AS n(name,ord)
 ORDER BY casefold(name COLLATE "pg_unicode_fast"),ord ON CONFLICT (casefold(name COLLATE "pg_unicode_fast")) DO NOTHING`, p.AddTags)
	if err != nil {
		return err
	}
	rows, err := tx.Query(ctx, `SELECT 'tag:'||id,EXISTS(SELECT 1 FROM unnest($1::text[]) a(name) WHERE casefold(a.name COLLATE "pg_unicode_fast")=casefold(t.name COLLATE "pg_unicode_fast"))
 FROM tags t WHERE casefold(t.name COLLATE "pg_unicode_fast") IN (SELECT casefold(n COLLATE "pg_unicode_fast") FROM unnest($1::text[]||$2::text[]) n)`, p.AddTags, p.RemoveTags)
	if err != nil {
		return err
	}
	defer rows.Close()
	if p.Fields == nil {
		p.Fields = make(OperationFields)
	}
	for rows.Next() {
		var k string
		var add bool
		if err := rows.Scan(&k, &add); err != nil {
			return err
		}
		if add {
			p.Fields[k] = json.RawMessage("true")
		} else {
			p.Fields[k] = json.RawMessage("false")
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	p.AddTags, p.RemoveTags = nil, nil
	return nil
}

func (l *Library) UpdatePhotos(ctx context.Context, req api.UpdatePhotosRequest, source string, previewOffset int) (TargetBatch, error) {
	patch := photoPatch{Fields: make(OperationFields)}
	if req.Rating != nil {
		if *req.Rating < api.MinRating || *req.Rating > api.MaxRating {
			return TargetBatch{}, invalid("rating must be an integer from 0 to 5")
		}
		patch.Fields["rating"], _ = json.Marshal(*req.Rating)
	}
	for _, f := range []struct {
		key, value string
		present    bool
	}{{key: "flag", present: req.Flag != nil}, {key: "color_label", present: req.ColorLabel != nil}} {
		if !f.present {
			continue
		}
		if f.key == "flag" {
			f.value = string(*req.Flag)
		} else {
			f.value = string(*req.ColorLabel)
		}
		if !validPhotoChoice(f.key, f.value) {
			return TargetBatch{}, invalid("invalid " + f.key)
		}
		patch.Fields[f.key], _ = json.Marshal(f.value)
	}
	var err error
	patch.AddTags, err = cleanTagNames(req.AddTags)
	if err != nil {
		return TargetBatch{}, err
	}
	patch.RemoveTags, err = cleanTagNames(req.RemoveTags)
	if err != nil {
		return TargetBatch{}, err
	}
	if len(patch.Fields)+len(patch.AddTags)+len(patch.RemoveTags) == 0 && !req.DryRun {
		return TargetBatch{}, invalid("at least one photo update is required")
	}
	return l.runTargetBatch(ctx, req.TargetWriteRequest, source, updatePhotosOperation, req, patch, PhotoOperationFields{}, previewOffset)
}

func (l *Library) SetLensProfile(ctx context.Context, req api.SetLensProfileRequest, source string, previewOffset int) (TargetBatch, error) {
	store, release := l.acquireOperationStore(setLensProfileOperation)
	defer release()
	raw, _ := json.Marshal(req.ProfileID)
	patch := photoPatch{Fields: OperationFields{"lens_profile_override": raw}}
	return l.runTargetBatch(ctx, req.TargetWriteRequest, source, setLensProfileOperation, req, patch, store, previewOffset)
}

func (p photoPatch) validateLensProfile(store PhotoOperationFields) error {
	raw, ok := p.Fields["lens_profile_override"]
	if !ok {
		return nil
	}
	var id *string
	if err := json.Unmarshal(raw, &id); err != nil {
		return err
	}
	if id != nil && (store.profiles == nil || !store.profiles.HasLensProfile(*id)) {
		return notFound("lens profile not found")
	}
	return nil
}

func (l *Library) acquireOperationStore(kind string) (PhotoOperationFields, func()) {
	if kind != setLensProfileOperation || l.profiles == nil {
		return PhotoOperationFields{}, func() {}
	}
	profiles, release := l.profiles.Acquire()
	return PhotoOperationFields{profiles: profiles}, release
}

// OperationStore resolves built-in photo operation journals for undo and redo.
func (l *Library) OperationStore(kind string) OperationFieldStore {
	switch kind {
	case updatePhotosOperation:
		return PhotoOperationFields{}
	case setLensProfileOperation:
		store := PhotoOperationFields{}
		if l.profiles != nil {
			store.profiles = l.profiles.Snapshot()
		}
		return store
	default:
		return nil
	}
}

func (l *Library) SearchPhotos(ctx context.Context, req api.SearchPhotosRequest) (api.SearchPhotosResult, error) {
	return catalog.SearchPhotos(ctx, l.pool, req)
}
func (l *Library) GetFilterValues(ctx context.Context, req api.GetFilterValuesRequest) (api.GetFilterValuesResult, error) {
	return catalog.GetFilterValues(ctx, l.pool, req)
}

// SearchPhotoIDs gives the HTTP grid a complete ordered list from one snapshot.
// SearchPhotos applies the tool's page size instead.
func (l *Library) SearchPhotoIDs(ctx context.Context, filter api.Filter, sort *api.Sort) (result api.SearchPhotosResult, err error) {
	err = pgx.BeginTxFunc(ctx, l.pool, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		ids, err := catalog.FilterPhotoIDs(ctx, tx, filter, sort)
		if err == nil {
			result = api.SearchPhotosResult{PhotoIDs: ids, Total: len(ids)}
		}
		return err
	})
	return result, err
}
