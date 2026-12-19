package catalog

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/sinkerine/yeuta/api"
)

type photoFilter struct {
	predicates       []string
	args             []any
	manualCollection string // Bound ID of the directly selected manual collection.
}

func (q *photoFilter) bind(value any) string {
	q.args = append(q.args, value)
	return fmt.Sprintf("$%d", len(q.args))
}

func (q *photoFilter) add(predicate string) { q.predicates = append(q.predicates, predicate) }
func (q *photoFilter) where() string        { return " WHERE " + strings.Join(q.predicates, " AND ") }

func invalidFilter(message string) error {
	return api.Error{Code: api.InvalidArgument, Message: message}
}

func filterSnapshot(ctx context.Context, pool *pgxpool.Pool, read func(pgx.Tx) error) error {
	return pgx.BeginTxFunc(ctx, pool, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, read)
}

// SearchPhotos returns an agent page and the unpaged count from the same snapshot.
func SearchPhotos(ctx context.Context, pool *pgxpool.Pool, req api.SearchPhotosRequest) (api.SearchPhotosResult, error) {
	limit := api.DefaultSearchPageSize
	if req.Limit != nil {
		limit = *req.Limit
	}
	if req.Offset < 0 || limit < 1 || limit > api.MaxSearchPageSize {
		return api.SearchPhotosResult{}, invalidFilter("offset must be nonnegative and limit between 1 and 500")
	}
	var result api.SearchPhotosResult
	err := filterSnapshot(ctx, pool, func(tx pgx.Tx) error {
		ids, err := FilterPhotoIDs(ctx, tx, req.Filter, req.Sort)
		if err != nil {
			return err
		}
		start := min(req.Offset, len(ids))
		end := start + min(limit, len(ids)-start)
		result = api.SearchPhotosResult{PhotoIDs: ids[start:end], Total: len(ids)}
		return nil
	})
	return result, err
}

// FilterPhotoIDs returns the complete ordered list; its length is the total.
// Use a repeatable-read or serializable transaction so that any smart collection
// definition and its matching photos are read from the same snapshot.
func FilterPhotoIDs(ctx context.Context, tx pgx.Tx, f api.Filter, s *api.Sort) ([]int64, error) {
	query, args, err := filteredPhotoIDsQuery(ctx, tx, f, s)
	if err != nil {
		return nil, err
	}
	rows, err := tx.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[int64])
}

func filteredPhotoIDsQuery(ctx context.Context, tx pgx.Tx, f api.Filter, s *api.Sort) (string, []any, error) {
	q, err := compilePhotoFilter(ctx, tx, f, "")
	if err != nil {
		return "", nil, err
	}
	join, order, err := photoSort(s, q.manualCollection)
	if err != nil {
		return "", nil, err
	}
	return "SELECT p.id FROM photos p" + join + q.where() + order, q.args, nil
}

func compilePhotoFilter(ctx context.Context, tx pgx.Tx, f api.Filter, omit string) (photoFilter, error) {
	q := photoFilter{predicates: []string{"p.state = 'active'"}}
	err := q.compile(ctx, tx, f, omit, false, false)
	return q, err
}

func hasNUL(values ...string) bool {
	for _, v := range values {
		if strings.ContainsRune(v, 0) {
			return true
		}
	}
	return false
}

func validFlag(v api.Flag) bool {
	switch v {
	case api.FlagNone, api.FlagPick, api.FlagReject:
		return true
	default:
		return false
	}
}

func validColorLabel(v api.ColorLabel) bool {
	switch v {
	case api.ColorNone, api.ColorRed, api.ColorYellow, api.ColorGreen, api.ColorBlue, api.ColorPurple:
		return true
	default:
		return false
	}
}

func (q *photoFilter) compile(ctx context.Context, tx pgx.Tx, f api.Filter, omit string, saved, validate bool) error {
	if f.Version != api.FilterVersion {
		return invalidFilter(fmt.Sprintf("filter.version must be %d", api.FilterVersion))
	}
	if err := q.compileSource(ctx, tx, f.Source, saved, validate); err != nil {
		return err
	}
	if f.Text != nil {
		if err := q.compileText(*f.Text); err != nil {
			return err
		}
	}
	if r := f.Rating; r != nil {
		var op string
		switch r.Op {
		case api.RatingGTE:
			op = ">="
		case api.RatingEQ:
			op = "="
		case api.RatingLTE:
			op = "<="
		default:
			return invalidFilter("unknown rating operator")
		}
		if r.Value < api.MinRating || r.Value > api.MaxRating {
			return invalidFilter("rating must be between 0 and 5")
		}
		if omit != "rating" {
			q.add("p.rating " + op + " " + q.bind(r.Value))
		}
	}
	for _, v := range f.Flag {
		if !validFlag(v) {
			return invalidFilter("unknown flag")
		}
	}
	for _, v := range f.ColorLabel {
		if !validColorLabel(v) {
			return invalidFilter("unknown color_label")
		}
	}
	if hasNUL(f.Camera...) || hasNUL(f.Lens...) || hasNUL(f.Tag...) {
		return invalidFilter("filter string must not contain NUL")
	}
	for _, field := range []struct {
		name, column string
		values       []string
	}{
		{"flag", "p.flag", filterStrings(f.Flag)}, {"color_label", "p.color_label", filterStrings(f.ColorLabel)},
		{"camera", "p.camera_model", f.Camera}, {"lens", "p.lens_name", f.Lens},
	} {
		if omit != field.name && len(field.values) > 0 {
			q.add(field.column + " = ANY(" + q.bind(field.values) + "::text[])")
		}
	}
	if f.Edited != nil && omit != "edited" {
		q.add("(p.edited_at IS NOT NULL) = " + q.bind(*f.Edited))
	}
	if f.Captured != nil {
		if err := q.compileCaptureDates(*f.Captured, omit == "captured"); err != nil {
			return err
		}
	}
	if omit != "iso" {
		compileNumberRange(q, "p.iso", f.ISO)
	}
	if omit != "aperture" {
		compileNumberRange(q, "p.aperture", f.Aperture)
	}
	if omit != "shutter_seconds" {
		compileNumberRange(q, "p.shutter_seconds", f.ShutterSeconds)
	}
	if omit != "focal_mm" {
		compileNumberRange(q, "p.focal_mm", f.FocalMM)
	}
	if len(f.Orientation) > 0 {
		values := make([]int16, 0, len(f.Orientation))
		for _, value := range f.Orientation {
			switch value {
			case api.OrientationLandscape:
				values = append(values, 1)
			case api.OrientationPortrait:
				values = append(values, 2)
			case api.OrientationSquare:
				values = append(values, 3)
			default:
				return invalidFilter("unknown orientation")
			}
		}
		if omit != "orientation" {
			q.add("p.orientation = ANY(" + q.bind(values) + "::smallint[])")
		}
	}
	if len(f.Tag) > 0 && omit != "tag" {
		names := q.bind(f.Tag)
		q.add("p.id IN (SELECT pt.photo_id FROM photo_tags pt JOIN tags t ON t.id=pt.tag_id WHERE casefold(t.name COLLATE \"pg_unicode_fast\") IN (SELECT casefold(name COLLATE \"pg_unicode_fast\") FROM unnest(" + names + "::text[]) AS n(name)))")
	}
	if f.Location != nil {
		if hasNUL(f.Location.On...) || hasNUL(f.Location.NotOn...) {
			return invalidFilter("location must not contain NUL")
		}
		if omit != "location" {
			q.compileLocation(*f.Location)
		}
	}
	return nil
}

func (q *photoFilter) compileSource(ctx context.Context, tx pgx.Tx, source *api.FilterSource, saved, validate bool) error {
	if source == nil {
		return nil
	}
	if (source.Folder == nil) == (source.CollectionID == nil) {
		return invalidFilter("filter.source must specify exactly one of folder and collection_id")
	}
	if source.Folder != nil {
		return q.compileFolder(*source.Folder)
	}
	id := *source.CollectionID
	if id <= 0 {
		return invalidFilter("collection_id must be positive")
	}
	var kind string
	var data []byte
	err := tx.QueryRow(ctx, `SELECT kind,filter FROM collections WHERE id=$1`, id).Scan(&kind, &data)
	if errors.Is(err, pgx.ErrNoRows) {
		if saved && !validate {
			q.add("false")
			return nil
		}
		return api.Error{Code: api.NotFound, Message: "collection not found"}
	}
	if err != nil {
		return err
	}
	if kind == "manual" {
		boundID := q.bind(id)
		if !saved {
			q.manualCollection = boundID
		}
		q.add("p.id IN (SELECT photo_id FROM collection_photos WHERE collection_id=" + boundID + ")")
		return nil
	}
	if saved {
		return invalidFilter("a smart collection cannot refer to another smart collection")
	}
	var f api.Filter
	if err := json.Unmarshal(data, &f); err != nil {
		return fmt.Errorf("invalid smart collection filter: %w", err)
	}
	// Saved predicates define membership in the source, not the active filter bar.
	return q.compile(ctx, tx, f, "", true, false)
}

func (q *photoFilter) compileFolder(folder api.FolderRef) error {
	if folder.Path == "" {
		folder.Path = "."
	}
	if folder.Root == "" || strings.ContainsRune(folder.Root, 0) || !fs.ValidPath(folder.Path) || strings.ContainsAny(folder.Path, "\\\x00") {
		return invalidFilter("folder must be a relative path within a library root")
	}
	sql := "p.id IN (SELECT f.photo_id FROM photo_files f JOIN library_roots r ON r.id=f.root_id WHERE r.name=" + q.bind(folder.Root)
	prefix := ""
	if folder.Path != "." {
		prefix = escapeLike(folder.Path) + "/"
		sql += " AND f.rel_path LIKE " + q.bind(prefix+"%") + " ESCAPE '!'"
	}
	if !folder.Recursive {
		sql += " AND f.rel_path NOT LIKE " + q.bind(prefix+"%/%") + " ESCAPE '!'"
	}
	// Cataloged paths count even when their files are unavailable.
	q.add(sql + ")")
	return nil
}

func (q *photoFilter) compileCaptureDates(d api.CaptureDateRange, omit bool) error {
	for _, bound := range []struct{ date, comparison, suffix string }{{d.From, ">=", ""}, {d.To, "<", " + 1"}} {
		if bound.date == "" {
			continue
		}
		if _, err := time.Parse(time.DateOnly, bound.date); err != nil {
			return invalidFilter("capture date must be YYYY-MM-DD")
		}
		if omit {
			continue
		}
		// Compare the timestamp directly to preserve index use and include the whole end day.
		q.add("p.captured_local " + bound.comparison + " (" + q.bind(bound.date) + "::text::date" + bound.suffix + ")")
	}
	return nil
}

func compileNumberRange[T int | float64](q *photoFilter, column string, r *api.NumberRange[T]) {
	if r == nil {
		return
	}
	if r.Min != nil {
		q.add(column + " >= " + q.bind(*r.Min))
	}
	if r.Max != nil {
		q.add(column + " <= " + q.bind(*r.Max))
	}
}

func filterStrings[T ~string](values []T) []string {
	out := make([]string, len(values))
	for i, v := range values {
		out[i] = string(v)
	}
	return out
}

var likeEscapes = strings.NewReplacer("!", "!!", "%", "!%", "_", "!_")

func escapeLike(value string) string { return likeEscapes.Replace(value) }

func (q *photoFilter) compileText(text api.TextFilter) error {
	if strings.ContainsRune(text.Query, 0) {
		return invalidFilter("text query must not contain NUL")
	}
	fields := text.In
	if len(fields) == 0 {
		fields = api.AllTextFields()
	}
	templates := make([]string, 0, len(fields))
	for _, field := range fields {
		switch field {
		case api.TextFileName:
			templates = append(templates, "p.id IN (SELECT f.photo_id FROM photo_files f WHERE f.file_name ILIKE %s ESCAPE '!')")
		case api.TextFolder:
			templates = append(templates, "p.id IN (SELECT f.photo_id FROM photo_files f WHERE regexp_replace(f.rel_path, '[^/]*$', '') ILIKE %s ESCAPE '!')")
		case api.TextTag:
			templates = append(templates, "p.id IN (SELECT pt.photo_id FROM photo_tags pt JOIN tags t ON t.id=pt.tag_id WHERE casefold(t.name COLLATE \"pg_unicode_fast\") LIKE casefold(%s COLLATE \"pg_unicode_fast\") ESCAPE '!')")
		case api.TextCamera:
			templates = append(templates, "(coalesce(p.camera_make, '') || ' ' || coalesce(p.camera_model, '')) ILIKE %s ESCAPE '!'")
		case api.TextLens:
			templates = append(templates, "p.lens_name ILIKE %s ESCAPE '!'")
		default:
			return invalidFilter("unknown text field")
		}
	}
	for _, word := range strings.Fields(text.Query) {
		pattern := q.bind("%" + escapeLike(word) + "%")
		alternatives := make([]string, 0, len(templates))
		for _, template := range templates {
			alternatives = append(alternatives, fmt.Sprintf(template, pattern))
		}
		q.add("(" + strings.Join(alternatives, " OR ") + ")")
	}
	return nil
}

const availablePhotoLocations = ` FROM photo_files f JOIN library_roots r ON r.id=f.root_id JOIN computers c ON c.id=r.computer_id WHERE f.available`

func (q *photoFilter) compileLocation(location api.LocationFilter) {
	for _, computer := range location.On {
		q.add("p.id IN (SELECT f.photo_id" + availablePhotoLocations + " AND c.name=" + q.bind(computer) + ")")
	}
	if len(location.NotOn) > 0 {
		// photo_id is NOT NULL, so NOT IN cannot be poisoned by a NULL subquery row.
		q.add("p.id NOT IN (SELECT f.photo_id" + availablePhotoLocations + " AND c.name=ANY(" + q.bind(location.NotOn) + "::text[]))")
	}
}

// ValidateFilter compiles a saved collection definition without scanning photos.
func ValidateFilter(ctx context.Context, tx pgx.Tx, filter api.Filter) error {
	q := photoFilter{}
	return q.compile(ctx, tx, filter, "", true, true)
}
