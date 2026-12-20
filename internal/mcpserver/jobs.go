package mcpserver

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/sinkerine/yeuta/api"
	"github.com/sinkerine/yeuta/internal/app"
)

func registerJobs(s *mcp.Server, l *app.Library) {
	addRead(s, "list_jobs", "List jobs, optionally filtered by state.", l.ListJobs)
	addRead(s, "get_job", "Read a job's status, progress, error and result. For a paged result add the number of returned items to offset; stop at a short or empty page.", l.GetJob)
	addTool(s, "cancel_job", "Request cancellation of a job. Inspect get_job first and poll it after the request. Cancellation has no dry run or undo operation and may leave already completed work.", idempotentDestructiveWrite, func(ctx context.Context, req api.CancelJobRequest) (any, error) { return l.CancelJob(ctx, req) })
}
