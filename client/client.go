package client

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/sinkerine/yeuta/api"
)

// Client is safe for concurrent use. The server origin and write identity are fixed.
type Client struct {
	origin, name, source, id string
	http                     *http.Client
}

func New(origin, name, source string, transport *http.Client) (*Client, error) {
	return NewWithIdentity(origin, name, source, newID(), transport)
}

// NewWithIdentity uses a persisted client ID for ownership of UI operations.
func NewWithIdentity(origin, name, source, id string, transport *http.Client) (*Client, error) {
	u, err := url.Parse(origin)
	if err != nil || u == nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil || (u.Path != "/" && u.Path != "") || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return nil, errors.New("server address must be an HTTP or HTTPS origin (for example http://127.0.0.1:8484)")
	}
	if strings.TrimSpace(name) == "" || (source != "web" && source != "desktop") {
		return nil, errors.New("client needs a name and a web or desktop source")
	}
	if strings.TrimSpace(id) == "" {
		return nil, errors.New("client needs a non-empty ID")
	}
	if transport == nil {
		transport = http.DefaultClient
	}
	return &Client{origin: u.Scheme + "://" + u.Host, name: name, source: source, id: id, http: transport}, nil
}

func newID() string {
	var id [16]byte
	_, _ = rand.Read(id[:])
	id[6] = id[6]&0x0f | 0x40
	id[8] = id[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", id[:4], id[4:6], id[6:8], id[8:10], id[10:])
}

func (c *Client) ID() string                      { return c.id }
func (c *Client) Owns(event api.ChangeEvent) bool { return event.ClientID == c.id }

func (c *Client) stamp(req *api.WriteRequest) {
	req.ClientID, req.ClientName = c.id, c.name
	if req.ChangeID == "" {
		req.ChangeID = newID()
	}
}

func (c *Client) request(ctx context.Context, method, path string, body io.Reader, contentType, accept string, size int64) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, c.origin+path, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set(api.HTTPSourceHeader, c.source)
	req.Header.Set("Accept", accept)
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	if size >= 0 {
		req.ContentLength = size
	}
	return c.http.Do(req)
}

func responseError(res *http.Response) error {
	return decodeError(res.Body, res.StatusCode)
}

func decodeError(body io.Reader, status int) error {
	var reply api.ErrorResponse
	if err := decode(body, &reply); err == nil && reply.Error.Code != "" && reply.Error.Message != "" {
		return reply.Error
	}
	return fmt.Errorf("server returned HTTP %d without an API error", status)
}

func decode(r io.Reader, result any) error {
	d := json.NewDecoder(r)
	d.UseNumber()
	if err := d.Decode(result); err != nil {
		return err
	}
	var extra json.RawMessage
	switch err := d.Decode(&extra); err {
	case io.EOF:
		return nil
	case nil:
		return errors.New("unexpected record after API response")
	default:
		return err
	}
}

// readFailure distinguishes broken response bodies from malformed JSON.
type readFailure struct {
	io.Reader
	failed bool
}

func (r *readFailure) Read(p []byte) (int, error) {
	n, err := r.Reader.Read(p)
	if err != nil && !errors.Is(err, io.EOF) {
		r.failed = true
	}
	return n, err
}

// jsonCall retries one ambiguous write failure with the identical serialized
// request. Callers must use it for writes only when the server replays change IDs.
func jsonCall[T any](ctx context.Context, c *Client, method, path string, input any, retry bool) (T, error) {
	var data []byte
	contentType := ""
	if input != nil {
		var err error
		data, err = json.Marshal(input)
		if err != nil {
			var zero T
			return zero, err
		}
		contentType = "application/json"
	}
	attempt := func() (result T, err error, ambiguous bool) {
		var body io.Reader
		if data != nil {
			body = bytes.NewReader(data)
		}
		res, err := c.request(ctx, method, path, body, contentType, "application/json", -1)
		if err != nil {
			return result, err, true
		}
		defer func() { _ = res.Body.Close() }()
		if res.StatusCode < 200 || res.StatusCode >= 300 {
			return result, responseError(res), false
		}
		reader := &readFailure{Reader: res.Body}
		err = decode(reader, &result)
		return result, err, reader.failed || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF)
	}
	result, err, ambiguous := attempt()
	if retry && ambiguous && ctx.Err() == nil {
		result, err, _ = attempt()
	}
	return result, err
}

const v1 = "/api/v1"

func query(path string, args url.Values) string {
	if len(args) == 0 {
		return path
	}
	return path + "?" + args.Encode()
}
func idPath(path string, id int64) string { return path + "/" + strconv.FormatInt(id, 10) }
func offsetPath(path string, offset int) string {
	return query(path, url.Values{"offset": {strconv.Itoa(offset)}})
}

func (c *Client) SearchPhotos(ctx context.Context, req api.SearchPhotosRequest, receive func(api.PhotoSearchPart) error) error {
	data, err := json.Marshal(req)
	if err != nil {
		return err
	}
	res, err := c.request(ctx, "POST", v1+"/photos/search", bytes.NewReader(data), "application/json", api.PhotoSearchStreamMediaType, -1)
	if err != nil {
		return err
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusOK {
		return responseError(res)
	}
	return ReadPhotoSearch(res.Body, receive)
}

func (c *Client) GetFilterValues(ctx context.Context, req api.GetFilterValuesRequest) (api.GetFilterValuesResult, error) {
	return jsonCall[api.GetFilterValuesResult](ctx, c, "POST", v1+"/photos/facets", req, false)
}
func (c *Client) GetPhoto(ctx context.Context, req api.GetPhotoRequest) (api.Photo, error) {
	return jsonCall[api.Photo](ctx, c, "GET", idPath(v1+"/photos", req.PhotoID), nil, false)
}
func (c *Client) GetThumbnail(ctx context.Context, req api.GetThumbnailRequest) (api.GetThumbnailResult, error) {
	res, err := c.request(ctx, "GET", idPath(v1+"/photos", req.PhotoID)+"/thumbnail", nil, "", "image/*", -1)
	if err != nil {
		return api.GetThumbnailResult{}, err
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusOK {
		return api.GetThumbnailResult{}, responseError(res)
	}
	data, err := io.ReadAll(res.Body)
	return api.GetThumbnailResult{ContentType: res.Header.Get("Content-Type"), Data: data}, err
}
func (c *Client) ListLibraryFolders(ctx context.Context, req api.ListLibraryFoldersRequest) (api.ListLibraryFoldersResult, error) {
	args := url.Values{}
	if req.Folder != nil {
		args = url.Values{"root": {req.Folder.Root}, "path": {req.Folder.Path}, "recursive": {strconv.FormatBool(req.Folder.Recursive)}}
	}
	return jsonCall[api.ListLibraryFoldersResult](ctx, c, "GET", query(v1+"/folders", args), nil, false)
}
func (c *Client) UpdateLibraryFolder(ctx context.Context, req api.UpdateLibraryFolderRequest) (api.UpdateLibraryFolderResult, error) {
	c.stamp(&req.WriteRequest)
	return jsonCall[api.UpdateLibraryFolderResult](ctx, c, "POST", v1+"/folders/update", req, true)
}
func (c *Client) ListEquipment(ctx context.Context) (api.ListEquipmentResult, error) {
	return jsonCall[api.ListEquipmentResult](ctx, c, "GET", v1+"/equipment", nil, false)
}
func (c *Client) ReloadEquipment(ctx context.Context, req api.ReloadEquipmentRequest) (api.ReloadEquipmentResult, error) {
	c.stamp(&req)
	return jsonCall[api.ReloadEquipmentResult](ctx, c, "POST", v1+"/equipment/reload", req, true)
}
func (c *Client) ListJobs(ctx context.Context, req api.ListJobsRequest) (api.ListJobsResult, error) {
	args := url.Values{}
	if req.State != nil {
		args.Set("state", string(*req.State))
	}
	return jsonCall[api.ListJobsResult](ctx, c, "GET", query(v1+"/jobs", args), nil, false)
}
func (c *Client) GetJob(ctx context.Context, req api.GetJobRequest) (api.Job, error) {
	return jsonCall[api.Job](ctx, c, "GET", offsetPath(idPath(v1+"/jobs", req.JobID), req.Offset), nil, false)
}
func (c *Client) CancelJob(ctx context.Context, req api.CancelJobRequest) (api.Job, error) {
	c.stamp(&req.WriteRequest)
	return jsonCall[api.Job](ctx, c, "POST", idPath(v1+"/jobs", req.JobID)+"/cancel", req.WriteRequest, true)
}
func (c *Client) ListTags(ctx context.Context) (api.ListTagsResult, error) {
	return jsonCall[api.ListTagsResult](ctx, c, "GET", v1+"/tags", nil, false)
}
func (c *Client) UpdateTag(ctx context.Context, req api.UpdateTagRequest) (api.UpdateTagResult, error) {
	c.stamp(&req.WriteRequest)
	return jsonCall[api.UpdateTagResult](ctx, c, "POST", v1+"/tags/update", req, true)
}
func (c *Client) ListCollections(ctx context.Context) (api.ListCollectionsResult, error) {
	return jsonCall[api.ListCollectionsResult](ctx, c, "GET", v1+"/collections", nil, false)
}
func (c *Client) ListOperations(ctx context.Context, beforeID int64, limit int) (api.ListOperationsResult, error) {
	args := url.Values{"before_id": {strconv.FormatInt(beforeID, 10)}}
	if limit != 0 {
		args.Set("limit", strconv.Itoa(limit))
	}
	return jsonCall[api.ListOperationsResult](ctx, c, "GET", query(v1+"/operations", args), nil, false)
}
func (c *Client) UndoOperation(ctx context.Context, req api.UndoOperationRequest) (api.BatchResult, error) {
	c.stamp(&req.WriteRequest)
	return jsonCall[api.BatchResult](ctx, c, "POST", idPath(v1+"/operations", req.UndoOperationID)+"/undo", req, true)
}
func (c *Client) CreateUpload(ctx context.Context, req api.CreateUploadRequest) (api.CreateUploadResult, error) {
	c.stamp(&req.WriteRequest)
	return jsonCall[api.CreateUploadResult](ctx, c, "POST", v1+"/uploads", req, true)
}

func validateUploadTicket(ticket string) error {
	token, ok := strings.CutPrefix(ticket, v1+"/uploads/")
	if !ok || token == "" || token == "." || token == ".." || strings.ContainsAny(token, "/?#%\\") {
		return errors.New("invalid upload ticket")
	}
	return nil
}

func (c *Client) GetPhotoSummaries(ctx context.Context, req api.GetPhotoSummariesRequest) (api.GetPhotoSummariesResult, error) {
	return jsonCall[api.GetPhotoSummariesResult](ctx, c, "POST", v1+"/photos/summaries", req, false)
}
