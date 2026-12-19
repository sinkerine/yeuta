package mcpserver

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/sinkerine/yeuta/api"
	"github.com/sinkerine/yeuta/internal/app"
)

func registerLibrary(s *mcp.Server, l *app.Library) {
	addRead(s, "list_library_folders", "List library roots or a folder's subfolders with counts and watch state.", l.ListLibraryFolders)
	addTool(s, "update_library_folder", "Watch, unwatch or enqueue a rescan of a configured library folder. Check list_library_folders first; there is no dry run. Watch enables watching, unwatch disables it, and rescan requests a one-off scan without changing watch state. Poll get_job with the returned job_id for a rescan. Recursion is not adjustable for these actions; rescans have no undo.", destructiveWrite, func(ctx context.Context, req api.UpdateLibraryFolderRequest) (any, error) {
		return l.UpdateLibraryFolder(ctx, req)
	})
	addRead(s, "list_equipment", "List installed equipment profiles and validation issues.", l.ListEquipment)
	addTool(s, "reload_equipment", "Validate and reload the configured equipment files. Inspect list_equipment for current profiles; there is no dry run or undo operation. Restore previous profile files and reload to reverse a change.", destructiveWrite, func(ctx context.Context, req api.ReloadEquipmentRequest) (any, error) {
		return l.ReloadEquipment(ctx, req)
	})
}
