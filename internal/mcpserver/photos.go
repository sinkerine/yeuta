package mcpserver

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/sinkerine/yeuta/api"
	"github.com/sinkerine/yeuta/internal/app"
)

type updatePhotosArgs struct {
	api.UpdatePhotosRequest
	Offset int `json:"offset,omitempty"`
}

type setLensProfileArgs struct {
	api.SetLensProfileRequest
	Offset int `json:"offset,omitempty"`
}

func registerPhotos(s *mcp.Server, l *app.Library) {
	addRead(s, "search_photos", "Find active photos by filter and sort; page through the ordered IDs with offset and limit: add the number of returned photo_ids to offset until total is reached. Custom sort requires a manual collection source.", l.SearchPhotos)
	addRead(s, "get_filter_values", "List matching facet values and counts, excluding that facet's own constraint.", l.GetFilterValues)
	addRead(s, "get_photo", "Read a photo's metadata, revisions and known file locations.", l.GetPhoto)
	addRead(s, "get_photo_summaries", "Read rating, flag, color label and revision for up to 256 visible photos in requested order. Missing or inactive photos are omitted.", l.GetPhotoSummaries)
	addTool(s, "get_thumbnail", "Read the embedded JPEG thumbnail for a photo without modifying its original.", readOnly, func(ctx context.Context, req api.GetThumbnailRequest) (any, error) {
		image, err := l.GetThumbnail(ctx, req)
		if err != nil {
			return nil, err
		}
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.ImageContent{Data: image.Data, MIMEType: image.ContentType}}}, nil
	})
	addTool(s, "update_photos", "Set rating, flag, color label or add/remove tags for a target. Use dry_run to preview the target. Undo using undo_operation with the returned operation_id; poll get_job with job_id if queued. For another preview page add the length of photo_ids to offset until count is reached.", destructiveWrite, func(ctx context.Context, req updatePhotosArgs) (any, error) {
		if req.Offset < 0 {
			return nil, invalid("offset must be nonnegative")
		}
		result, err := l.UpdatePhotos(ctx, req.UpdatePhotosRequest, source, req.Offset)
		return result.WireResult(), err
	})
	addTool(s, "set_lens_profile", "Override the lens profile for a target; null clears the override. Use dry_run to preview the target. Undo using undo_operation with the returned operation_id; poll get_job with job_id if queued. For another preview page add the length of photo_ids to offset until count is reached.", destructiveWrite, func(ctx context.Context, req setLensProfileArgs) (any, error) {
		if req.Offset < 0 {
			return nil, invalid("offset must be nonnegative")
		}
		result, err := l.SetLensProfile(ctx, req.SetLensProfileRequest, source, req.Offset)
		return result.WireResult(), err
	})
}
