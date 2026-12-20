package catalog

import "github.com/sinkerine/yeuta/api"

func photoSort(sort *api.Sort, manualCollection string) (join, order string, err error) {
	if sort == nil {
		defaultSort := api.DefaultSort()
		sort = &defaultSort
	}
	var column string
	switch sort.By {
	case api.SortCaptured:
		column = "p.captured_local"
	case api.SortImported:
		column = "p.imported_at"
	case api.SortEdited:
		column = "p.edited_at"
	case api.SortRating:
		column = "p.rating"
	case api.SortFileName:
		// Use the same canonical (lexically first cataloged) name in both directions.
		column = "(SELECT min(f.file_name COLLATE \"C\") FROM photo_files f WHERE f.photo_id=p.id)"
	case api.SortCustom:
		if manualCollection == "" {
			return "", "", invalidFilter("custom sort requires a manual collection source")
		}
		join = " JOIN collection_photos cp ON cp.photo_id=p.id AND cp.collection_id=" + manualCollection
		column = "cp.position"
	default:
		return "", "", invalidFilter("unknown sort field")
	}
	direction := " ASC"
	if sort.Desc {
		direction = " DESC"
	}
	// Unknown values are last in either direction; IDs always break ties ascending.
	return join, " ORDER BY " + column + direction + " NULLS LAST, p.id ASC", nil
}
