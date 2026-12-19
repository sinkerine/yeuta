package api

import (
	"fmt"
	"slices"
)

// ActionVariant describes the fields controlled by an action. Transport write
// metadata is independent of the variant.
type ActionVariant struct {
	Action, Kind       string
	Required, Optional []string
}

func TagActionVariants() []ActionVariant {
	return []ActionVariant{
		{Action: TagActionRename, Required: []string{"name"}, Optional: []string{"dry_run"}},
		{Action: TagActionMerge, Required: []string{"destination_id"}, Optional: []string{"dry_run"}},
		{Action: TagActionDelete, Optional: []string{"dry_run"}},
	}
}

func CollectionActionVariants() []ActionVariant {
	return []ActionVariant{
		{Action: CollectionActionCreate, Kind: CollectionKindManual, Required: []string{"kind", "name"}},
		{Action: CollectionActionCreate, Kind: CollectionKindSmart, Required: []string{"kind", "name", "filter"}},
		{Action: CollectionActionRename, Required: []string{"collection_id", "base_revision", "name"}, Optional: []string{"dry_run"}},
		{Action: CollectionActionDelete, Required: []string{"collection_id", "base_revision"}, Optional: []string{"dry_run"}},
		{Action: CollectionActionAdd, Required: []string{"collection_id", "base_revision", "target"}, Optional: []string{"dry_run", "offset"}},
		{Action: CollectionActionRemove, Required: []string{"collection_id", "base_revision", "photo_ids"}, Optional: []string{"dry_run", "offset"}},
	}
}

func FolderActions() []string {
	return []string{FolderActionWatch, FolderActionUnwatch, FolderActionRescan}
}

func (v ActionVariant) Forbidden(variants []ActionVariant) []string {
	var fields []string
	for _, other := range variants {
		for _, group := range [][]string{other.Required, other.Optional} {
			for _, field := range group {
				if !slices.Contains(v.Required, field) && !slices.Contains(v.Optional, field) && !slices.Contains(fields, field) {
					fields = append(fields, field)
				}
			}
		}
	}
	return fields
}

func ValidateActionFields(variants []ActionVariant, action, kind string, present func(string) bool) error {
	for _, v := range variants {
		if v.Action != action || v.Kind != kind {
			continue
		}
		for _, field := range v.Required {
			if !present(field) {
				return Error{Code: InvalidArgument, Message: fmt.Sprintf("%s requires %s", action, field)}
			}
		}
		for _, field := range v.Forbidden(variants) {
			if present(field) {
				return Error{Code: InvalidArgument, Message: fmt.Sprintf("%s does not accept %s", action, field)}
			}
		}
		return nil
	}
	return Error{Code: InvalidArgument, Message: "invalid action or collection kind"}
}
