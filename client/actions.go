package client

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/sinkerine/yeuta/api"
)

// ActionResult has exactly one result, depending on the requested action and
// whether the server ran it inline or queued a job.
type ActionResult struct {
	Preview    *api.TargetPreview
	Batch      *api.BatchResult
	Queued     *api.QueuedBatch
	Collection *api.UpdateCollectionResult
}

func (c *Client) UpdatePhotos(ctx context.Context, req api.UpdatePhotosRequest, offset int) (ActionResult, error) {
	c.stamp(&req.WriteRequest)
	return action(ctx, c, offsetPath(v1+"/photos/update", offset), req, false)
}
func (c *Client) SetLensProfile(ctx context.Context, req api.SetLensProfileRequest, offset int) (ActionResult, error) {
	c.stamp(&req.WriteRequest)
	return action(ctx, c, offsetPath(v1+"/photos/lens-profile", offset), req, false)
}
func (c *Client) UpdateCollection(ctx context.Context, req api.UpdateCollectionRequest, offset int) (ActionResult, error) {
	c.stamp(&req.WriteRequest)
	return action(ctx, c, offsetPath(v1+"/collections/update", offset), req, true)
}

func action(ctx context.Context, c *Client, path string, req any, collection bool) (ActionResult, error) {
	raw, err := jsonCall[json.RawMessage](ctx, c, "POST", path, req, true)
	if err != nil {
		return ActionResult{}, err
	}
	var fields map[string]json.RawMessage
	if err = json.Unmarshal(raw, &fields); err != nil {
		return ActionResult{}, err
	}
	var result ActionResult
	var target any
	switch {
	case fields["file_names"] != nil:
		result.Preview = new(api.TargetPreview)
		target = result.Preview
	case fields["job_id"] != nil:
		result.Queued = new(api.QueuedBatch)
		target = result.Queued
	case fields["operation_id"] != nil:
		result.Batch = new(api.BatchResult)
		target = result.Batch
	case collection && fields["count"] != nil:
		result.Collection = new(api.UpdateCollectionResult)
		target = result.Collection
	default:
		return ActionResult{}, errors.New("unknown action response")
	}
	if err := json.Unmarshal(raw, target); err != nil {
		return ActionResult{}, err
	}
	return result, nil
}
