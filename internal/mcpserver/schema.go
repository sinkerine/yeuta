package mcpserver

import (
	"encoding/json"
	"fmt"
	"reflect"
	"slices"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/sinkerine/yeuta/api"
)

func inputSchema[T any]() *jsonschema.Schema {
	schema, err := jsonschema.For[T](&jsonschema.ForOptions{TypeSchemas: map[reflect.Type]*jsonschema.Schema{
		reflect.TypeFor[api.Flag]():       enum(api.FlagNone, api.FlagPick, api.FlagReject),
		reflect.TypeFor[api.ColorLabel](): enum(api.ColorNone, api.ColorRed, api.ColorYellow, api.ColorGreen, api.ColorBlue, api.ColorPurple),
		reflect.TypeFor[api.JobState]():   enum(api.JobQueued, api.JobRunning, api.JobSucceeded, api.JobFailed, api.JobCancelled),
		reflect.TypeFor[api.SortField]():  enum(api.SortCaptured, api.SortImported, api.SortEdited, api.SortRating, api.SortFileName, api.SortCustom),
		reflect.TypeFor[api.TextField]():  enum(api.AllTextFields()...),
		reflect.TypeFor[api.RatingOp]():   enum(api.RatingGTE, api.RatingEQ, api.RatingLTE),
	}})
	if err != nil {
		panic(fmt.Sprintf("infer MCP schema: %v", err))
	}
	delete(schema.Properties, "client_id")
	delete(schema.Properties, "operation_id")
	annotateSchema(schema)
	props := schema.Properties
	switch reflect.TypeFor[T]() {
	case reflect.TypeFor[api.SearchPhotosRequest]():
		bounded(props["limit"], 1, api.MaxSearchPageSize, api.DefaultSearchPageSize, "Photos per page.")
		defaultValue(props["sort"], api.DefaultSort())
		allowOmission(props["sort"], "desc")
		props["sort"].Description = "Custom sort requires filter.source.collection_id to name a manual collection."
	case reflect.TypeFor[api.GetFilterValuesRequest]():
		props["field"].Enum = enum(api.FacetRating, api.FacetFlag, api.FacetColorLabel, api.FacetEdited, api.FacetCaptured, api.FacetCamera, api.FacetLens, api.FacetISO, api.FacetAperture, api.FacetShutterSeconds, api.FacetFocalMM, api.FacetOrientation, api.FacetTag, api.FacetLocation).Enum
	case reflect.TypeFor[updatePhotosArgs]():
		props["rating"].Minimum, props["rating"].Maximum = new(float64(api.MinRating)), new(float64(api.MaxRating))
		props["rating"].Description = "Stars; zero clears the rating."
	case reflect.TypeFor[setLensProfileArgs]():
		props["profile_id"].Type = ""
		props["profile_id"].Types = []string{"string", "null"}
		props["profile_id"].Description = "Equipment lens profile ID; null clears the override."
	case reflect.TypeFor[api.UpdateTagRequest]():
		setActionVariants(schema, api.TagActionVariants())
	case reflect.TypeFor[updateCollectionArgs]():
		setActionVariants(schema, api.CollectionActionVariants())
		props["kind"].Enum = enum(api.CollectionKindManual, api.CollectionKindSmart).Enum
	case reflect.TypeFor[api.UpdateLibraryFolderRequest]():
		props["action"].Enum = enum(api.FolderActions()...).Enum
	case reflect.TypeFor[listOperationsArgs]():
		bounded(props["limit"], 1, api.MaxOperationPageSize, api.DefaultOperationPageSize, "Operations per page.")
		props["before_id"].Minimum = new(float64(0))
		defaultValue(props["before_id"], 0)
	case reflect.TypeFor[api.GetJobRequest]():
		props["offset"].Description = fmt.Sprintf("Result items to skip. Each page contains at most %d items.", api.JobResultPageSize)
	}
	return schema
}

func enum[T ~string](values ...T) *jsonschema.Schema {
	schema := &jsonschema.Schema{Type: "string"}
	for _, value := range values {
		schema.Enum = append(schema.Enum, string(value))
	}
	return schema
}

func defaultValue(schema *jsonschema.Schema, value any) {
	data, err := json.Marshal(value)
	if err != nil {
		panic(err)
	}
	schema.Default = data
}

func bounded(schema *jsonschema.Schema, min, max, fallback int, description string) {
	schema.Minimum, schema.Maximum = new(float64(min)), new(float64(max))
	schema.Description = description
	defaultValue(schema, fallback)
}

func annotateSchema(schema *jsonschema.Schema) {
	for key, field := range schema.Properties {
		annotateSchema(field)
		switch key {
		case "text":
			allowOmission(field, "in")
			field.Properties["in"].Description = "Omit or use an empty list to search all text fields."
			defaultValue(field.Properties["in"], api.AllTextFields())
		case "change_id":
			field.Format = "uuid"
		case "client_name":
			field.MinLength = new(1)
		case "recursive":
			field.Description = "Include subfolders."
			defaultValue(field, api.DefaultFolderRecursive)
		case "dry_run", "redo", "desc":
			defaultValue(field, false)
		case "offset":
			field.Minimum = new(float64(0))
			field.Description = "Number of items to skip."
			defaultValue(field, 0)
		case "photo_id", "job_id", "id", "tag_id", "destination_id", "collection_id":
			field.Minimum = new(float64(1))
		case "base_revision":
			field.Minimum = new(float64(0))
		case "version":
			field.Enum = []any{api.FilterVersion}
		case "max_photos":
			bounded(field, api.MinFolderTargetPhotos, api.MaxFolderTargetPhotos, api.DefaultFolderTargetPhotos, "Maximum photos to resolve in a folder target.")
		case "rating":
			if value := field.Properties["value"]; value != nil {
				value.Minimum, value.Maximum = new(float64(api.MinRating)), new(float64(api.MaxRating))
			}
		case "iso":
			field.Description = "Inclusive ISO sensitivity range."
		case "aperture":
			field.Description = "Inclusive aperture range in f-numbers."
		case "shutter_seconds":
			field.Description = "Inclusive shutter time range in seconds."
		case "focal_mm":
			field.Description = "Inclusive focal length range in millimeters."
		case "captured":
			field.Description = "Inclusive camera-local dates (YYYY-MM-DD)."
		case "from", "to":
			field.Format = "date"
		case "path":
			field.Description = "Relative path within the configured library root; empty means the root."
		case "orientation":
			field.Items.Enum = enum(api.OrientationLandscape, api.OrientationPortrait, api.OrientationSquare).Enum
		case "photo_ids":
			field.Items.Minimum = new(float64(1))
			field.MinItems = new(1)
			field.UniqueItems = true
		case "source":
			requireExactlyOne(field, "folder", "collection_id")
		case "target":
			requireExactlyOne(field, "photo_ids", "folder")
			field.Properties["photo_ids"].MaxItems = new(api.MaxExplicitTargetPhotos)
			field.DependentRequired = map[string][]string{"filter": {"folder"}, "max_photos": {"folder"}}
			if filter := field.Properties["filter"]; filter != nil {
				delete(filter.Properties, "source")
			}
		}
	}
	if schema.Items != nil {
		annotateSchema(schema.Items)
	}
}

func requireExactlyOne(schema *jsonschema.Schema, keys ...string) {
	for _, key := range keys {
		if schema.Properties[key] != nil && !slices.Contains(schema.Required, key) {
			schema.OneOf = append(schema.OneOf, &jsonschema.Schema{Required: []string{key}})
		}
	}
}

func setActionVariants(schema *jsonschema.Schema, variants []api.ActionVariant) {
	var actions []string
	for _, variant := range variants {
		if !slices.Contains(actions, variant.Action) {
			actions = append(actions, variant.Action)
		}
		branch := &jsonschema.Schema{Required: append([]string{"action"}, variant.Required...), Properties: map[string]*jsonschema.Schema{"action": enum(variant.Action)}}
		for _, field := range variant.Required {
			branch.Properties[field] = &jsonschema.Schema{Not: &jsonschema.Schema{Type: "null"}}
		}
		if variant.Kind != "" {
			branch.Properties["kind"] = enum(variant.Kind)
		}
		for _, field := range variant.Forbidden(variants) {
			branch.Properties[field] = &jsonschema.Schema{Not: &jsonschema.Schema{}}
		}
		schema.OneOf = append(schema.OneOf, branch)
	}
	schema.Properties["action"].Enum = enum(actions...).Enum
}

// Some defaulted fields are emitted in API JSON for stable saved filters and
// replay fingerprints, but agents do not have to supply them in requests.
func allowOmission(schema *jsonschema.Schema, name string) {
	schema.Required = slices.DeleteFunc(schema.Required, func(field string) bool { return field == name })
}
