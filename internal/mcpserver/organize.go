package mcpserver

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/sinkerine/yeuta/api"
	"github.com/sinkerine/yeuta/internal/app"
)

type updateCollectionArgs struct {
	api.UpdateCollectionRequest
	Offset int `json:"offset,omitempty"`
}

type listOperationsArgs struct {
	BeforeID int64 `json:"before_id,omitempty"`
	Limit    *int  `json:"limit,omitempty"`
}

func registerOrganize(s *mcp.Server, l *app.Library) {
	addRead(s, "list_tags", "List tags and their photo counts.", func(ctx context.Context, _ struct{}) (api.ListTagsResult, error) { return l.ListTags(ctx) })
	addTool(s, "update_tag", "Rename, merge or delete a catalog tag. Merge requires a destination_id different from tag_id. Use dry_run to count affected photos. This administration action has no undo operation; a rename can be renamed back.", destructiveWrite, func(ctx context.Context, req api.UpdateTagRequest) (any, error) { return l.UpdateTag(ctx, req, source) })
	addRead(s, "list_collections", "List manual and smart collections, their revisions and saved filters.", func(ctx context.Context, _ struct{}) (api.ListCollectionsResult, error) {
		return l.ListCollections(ctx)
	})
	addTool(s, "update_collection", "Create, rename or delete a collection, or add/remove manual members; smart membership is defined by its saved filter. Use dry_run for a target preview or affected count. Undo membership changes using undo_operation; structural changes have no undo operation. Use collection.revision from create/rename or list_collections as base_revision, or details.current.revision after a conflict. Add the number of returned photo_ids to offset for the next preview page. If queued, poll get_job using job_id.", destructiveWrite, func(ctx context.Context, req updateCollectionArgs) (any, error) {
		if req.Offset < 0 {
			return nil, invalid("offset must be nonnegative")
		}
		result, err := l.UpdateCollection(ctx, req.UpdateCollectionRequest, source, req.Offset)
		if result.Target != nil {
			return result.Target.WireResult(), err
		}
		return result.UpdateCollectionResult, err
	})
	addRead(s, "list_operations", "List recent operations newest first. Set before_id to the last returned operation ID to page to earlier operations.", func(ctx context.Context, req listOperationsArgs) (api.ListOperationsResult, error) {
		limit := api.DefaultOperationPageSize
		if req.Limit != nil {
			limit = *req.Limit
		}
		operations, err := l.ListOperations(ctx, req.BeforeID, limit)
		return api.ListOperationsResult{Operations: operations}, err
	})
	addTool(s, "undo_operation", "Undo your own or a system operation, or redo it with redo=true. Inspect list_operations before calling; there is no dry run. Reverse the change by calling with the opposite direction.", destructiveWrite, func(ctx context.Context, req api.UndoOperationRequest) (any, error) {
		if req.UndoOperationID <= 0 {
			return nil, invalid("id must be positive")
		}
		return l.UndoOperation(ctx, req.WriteRequest, source, req.UndoOperationID, req.Redo, l.OperationStore)
	})
}
