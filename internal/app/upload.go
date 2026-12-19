package app

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"path"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/sinkerine/yeuta/api"
	"github.com/sinkerine/yeuta/internal/host"
	"github.com/sinkerine/yeuta/internal/ingest"
	"github.com/sinkerine/yeuta/internal/storage"
)

const (
	uploadTokenTTL   = 15 * time.Minute
	uploadTokenLimit = 4096
)

type uploadTicket struct {
	name    string
	expires time.Time
}

// HasOtherAvailableOriginal checks for an available copy on any computer,
// excluding exactly the uploaded file on this computer.
type HasOtherAvailableOriginal func(context.Context, int64, host.FileKey) (bool, error)

type Uploads struct {
	pool     *pgxpool.Pool
	rootName string
	root     *storage.Root
	files    host.Catalog
	open     ingest.OpenOriginal
	profiles ingest.ProfileMatcher
	hasOther HasOtherAvailableOriginal
	now      func() time.Time
	mu       sync.Mutex
	tickets  map[string]uploadTicket
}

// NewUploads binds uploads to the configured writable upload target. The caller
// owns root; open must resolve originals through configured roots only.
func NewUploads(rootName string, root *storage.Root, files host.Catalog, open ingest.OpenOriginal, profiles ingest.ProfileMatcher, hasOther HasOtherAvailableOriginal, pool *pgxpool.Pool) *Uploads {
	return &Uploads{pool: pool, rootName: rootName, root: root, files: files, open: open, profiles: profiles, hasOther: hasOther, now: time.Now, tickets: make(map[string]uploadTicket)}
}

func (u *Uploads) CreateUpload(ctx context.Context, request api.CreateUploadRequest) (api.CreateUploadResult, error) {
	if err := request.ValidateClientID(); err != nil {
		return api.CreateUploadResult{}, err
	}
	if err := ctx.Err(); err != nil {
		return api.CreateUploadResult{}, err
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	var token string
	var ticket uploadTicket
	allocate := func(_ pgx.Tx) (api.CreateUploadResult, error) {
		name, err := uploadBaseName(request.FileName)
		if err != nil {
			return api.CreateUploadResult{}, err
		}
		now := u.now()
		for key, existing := range u.tickets {
			if !now.Before(existing.expires) {
				delete(u.tickets, key)
			}
		}
		if len(u.tickets) >= uploadTokenLimit {
			return api.CreateUploadResult{}, api.Error{Code: api.TooMany, Message: "too many outstanding upload URLs; try again when some expire"}
		}
		for {
			token = rand.Text()
			if _, exists := u.tickets[token]; !exists {
				break
			}
		}
		ticket = uploadTicket{name: name, expires: now.Add(uploadTokenTTL)}
		return api.CreateUploadResult{UploadURL: "/api/v1/uploads/" + token}, nil
	}
	var result api.CreateUploadResult
	var err error
	if request.ChangeID == "" {
		result, err = allocate(nil)
	} else {
		if u.pool == nil {
			return result, api.Error{Code: api.Unavailable, Message: "upload change recording is unavailable"}
		}
		result, err = applyChange(ctx, u.pool, request.WriteRequest, allocate, request)
	}
	// A replay returns the recorded URL without recreating a used, expired, or
	// process-local ticket. A newly allocated ticket is published after commit.
	if err == nil && token != "" {
		u.tickets[token] = ticket
	}
	return result, err
}

func uploadBaseName(name string) (string, error) {
	invalid := api.Error{Code: api.InvalidArgument, Message: "expected a visible, non-temporary ARW file name inside the upload root"}
	name = strings.ReplaceAll(name, `\`, "/")
	if !utf8.ValidString(name) || strings.HasPrefix(name, "/") || strings.Contains(name, ":") || strings.ContainsFunc(name, unicode.IsControl) {
		return "", invalid
	}
	parts := strings.Split(name, "/")
	for _, part := range parts {
		if part == "" || strings.HasPrefix(part, ".") {
			return "", invalid
		}
	}
	base := parts[len(parts)-1]
	extension := path.Ext(base)
	stem := strings.ToLower(strings.TrimSuffix(base, extension))
	if !strings.EqualFold(extension, ".arw") || len(base) > 255 || strings.TrimSpace(base) != base || strings.TrimSpace(stem) == "" || strings.HasPrefix(stem, "~") || strings.HasSuffix(stem, "~") {
		return "", invalid
	}
	switch path.Ext(stem) {
	case ".tmp", ".temp", ".part", ".partial", ".crdownload", ".download", ".swp":
		return "", invalid
	}
	return base, nil
}

func (u *Uploads) take(token string) (uploadTicket, bool) {
	u.mu.Lock()
	defer u.mu.Unlock()
	ticket, exists := u.tickets[token]
	delete(u.tickets, token)
	return ticket, exists && u.now().Before(ticket.expires)
}

// PutUpload consumes the ticket before reading. A negative length means the
// length was not declared. Invalid or interrupted streams never reach ingest.
func (u *Uploads) PutUpload(ctx context.Context, token string, body io.Reader, length int64) (api.UploadResult, error) {
	ticket, valid := u.take(token)
	if !valid {
		return api.UploadResult{}, api.Error{Code: api.NotFound, Message: "upload URL is unknown, expired, already used, or invalidated by a server restart; request a new URL"}
	}
	if err := ctx.Err(); err != nil {
		return api.UploadResult{}, uploadWriteError(err)
	}
	if length == 0 {
		return api.UploadResult{}, invalidUploadLength()
	}
	if length > 0 {
		if err := u.root.CheckCapacity(length); err != nil {
			return api.UploadResult{}, uploadWriteError(err)
		}
		// Read at most one excess byte; validation still requires an exact match.
		if length < math.MaxInt64 {
			body = io.LimitReader(body, length+1)
		}
	}
	digest := sha256.New()
	extension := path.Ext(ticket.name)
	suffix := "-" + rand.Text() + extension
	stem := strings.TrimSuffix(ticket.name, extension)
	if len(stem)+len(suffix) > 255 {
		stem = "upload"
	}
	var staged fs.FileInfo
	var profiles ingest.ProfileMatcher
	var release func()
	defer func() {
		if release != nil {
			release()
		}
	}()
	name, err := u.root.CreateAtomicValidated(ctx, ticket.name, stem+suffix, io.TeeReader(body, digest), func(file io.ReaderAt, info fs.FileInfo) error {
		if length >= 0 && length != info.Size() {
			return invalidUploadLength()
		}
		profiles, release = ingest.AcquireProfiles(u.profiles)
		if err := validateUploadARW(profiles, file, info.Size(), extension); err != nil {
			return err
		}
		staged = info
		return nil
	})
	if err != nil {
		if name != "" {
			return api.UploadResult{}, publishedUploadError(name, err)
		}
		return api.UploadResult{}, uploadWriteError(err)
	}

	key := host.FileKey{Root: u.rootName, RelPath: name}
	original, err := u.root.Open(name)
	if err != nil {
		return api.UploadResult{}, publishedUploadError(name, err)
	}
	defer func() { _ = original.Close() }()
	current, err := original.Stat()
	if err != nil {
		return api.UploadResult{}, publishedUploadError(name, err)
	}
	if !os.SameFile(staged, current) {
		return api.UploadResult{}, publishedUploadError(name, ingest.ErrOriginalChanged)
	}
	hash := [32]byte(digest.Sum(nil))
	_, file, err := ingest.IngestARW(ctx, u.files, u.open, profiles, original, host.Observation{Key: key, Size: staged.Size(), MTime: staged.ModTime(), ContentHash: &hash})
	if err != nil {
		return api.UploadResult{}, publishedUploadError(name, err)
	}
	result := api.UploadResult{PhotoID: file.PhotoID, FileName: name}
	if u.hasOther != nil {
		if duplicate, err := u.hasOther(ctx, file.PhotoID, key); err == nil {
			result.Duplicate = &duplicate
		}
	}
	return result, nil
}

func validateUploadARW(profiles ingest.ProfileMatcher, file io.ReaderAt, size int64, extension string) error {
	inspected, err := ingest.InspectARW(file, size)
	if err != nil {
		return fmt.Errorf("%w: %w", api.Error{Code: api.InvalidArgument, Message: "upload is an invalid or incomplete ARW file"}, err)
	}
	metadata := inspected.Metadata
	cameraID, _ := profiles.Match(metadata.CameraMake, metadata.CameraModel, metadata.LensName)
	if cameraID != "" && !profiles.AcceptsRawExtension(cameraID, extension) {
		return api.Error{Code: api.InvalidArgument, Message: "RAW extension is unsupported by the matching camera profile"}
	}
	return nil
}

func invalidUploadLength() api.Error {
	return api.Error{Code: api.InvalidArgument, Message: "upload body does not match Content-Length or is empty"}
}

func uploadWriteError(err error) error {
	var reply api.Error
	switch {
	case errors.Is(err, storage.ErrStorageFull):
		reply = api.Error{Code: api.StorageFull, Message: "not enough space in the upload target"}
	case errors.As(err, &reply):
		return err
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded), errors.Is(err, io.ErrUnexpectedEOF):
		reply = api.Error{Code: api.InvalidArgument, Message: "upload was cancelled or interrupted"}
	case errors.Is(err, fs.ErrExist):
		reply = api.Error{Code: api.Conflict, Message: "upload file name collision; request a new URL"}
	default:
		reply = api.Error{Code: api.Unavailable, Message: "could not write the upload to the library"}
	}
	return fmt.Errorf("%w: %w", reply, err)
}

func publishedUploadError(name string, err error) error {
	code := api.Unavailable
	if errors.Is(err, storage.ErrStorageFull) {
		code = api.StorageFull
	}
	return fmt.Errorf("%w: %w", api.Error{Code: code, Message: "file was saved, but the upload could not be finalized; the next library scan can pick it up", Details: map[string]string{"file_name": name}}, err)
}
