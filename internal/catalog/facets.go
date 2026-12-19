package catalog

import (
	"context"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/sinkerine/yeuta/api"
)

// GetFilterValues counts distinct photos for each non-null field value, while
// dropping only the corresponding active predicate, not saved membership.
func GetFilterValues(ctx context.Context, pool *pgxpool.Pool, req api.GetFilterValuesRequest) (api.GetFilterValuesResult, error) {
	var result api.GetFilterValuesResult
	err := filterSnapshot(ctx, pool, func(tx pgx.Tx) error {
		query, args, err := filterValuesQuery(ctx, tx, req)
		if err != nil {
			return err
		}
		rows, err := tx.Query(ctx, query, args...)
		if err != nil {
			return err
		}
		result.Values, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (api.FilterValue, error) {
			var value api.FilterValue
			if err := row.Scan(&value.Value, &value.Count); err != nil {
				return api.FilterValue{}, err
			}
			switch n := value.Value.(type) {
			case int16:
				value.Value = int(n)
			case int32:
				value.Value = int(n)
			}
			return value, nil
		})
		return err
	})
	return result, err
}

func filterValuesQuery(ctx context.Context, tx pgx.Tx, req api.GetFilterValuesRequest) (string, []any, error) {
	var value, join string
	count := "count(*)"
	switch req.Field {
	case api.FacetRating:
		value = "p.rating"
	case api.FacetFlag:
		value = "p.flag"
	case api.FacetColorLabel:
		value = "p.color_label"
	case api.FacetEdited:
		value = "(p.edited_at IS NOT NULL)"
	case api.FacetCaptured:
		value = "to_char(p.captured_local, 'YYYY-MM-DD')"
	case api.FacetCamera:
		value = "p.camera_model"
	case api.FacetLens:
		value = "p.lens_name"
	case api.FacetISO:
		value = "p.iso"
	case api.FacetAperture:
		value = "p.aperture"
	case api.FacetShutterSeconds:
		value = "p.shutter_seconds"
	case api.FacetFocalMM:
		value = "p.focal_mm"
	case api.FacetOrientation:
		value = "CASE p.orientation WHEN 1 THEN 'landscape' WHEN 2 THEN 'portrait' WHEN 3 THEN 'square' END"
	case api.FacetTag:
		value = "t.name"
		join = " JOIN photo_tags pt ON pt.photo_id=p.id JOIN tags t ON t.id=pt.tag_id"
	case api.FacetLocation:
		value = "c.name"
		join = " JOIN photo_files f ON f.photo_id=p.id AND f.available JOIN library_roots r ON r.id=f.root_id JOIN computers c ON c.id=r.computer_id"
		count = "count(DISTINCT p.id)"
	default:
		return "", nil, invalidFilter("unknown filter values field")
	}
	q, err := compilePhotoFilter(ctx, tx, req.Filter, req.Field)
	if err != nil {
		return "", nil, err
	}
	q.add("(" + value + ") IS NOT NULL")
	return "SELECT " + value + ", " + count + " FROM photos p" + join + q.where() + " GROUP BY 1 ORDER BY 1", q.args, nil
}
