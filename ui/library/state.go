// Package library holds the shared state and request seams for the library views.
package library

import (
	"cmp"
	"context"
	"maps"
	"slices"

	"github.com/egoist/mygo/ui"
	"github.com/sinkerine/yeuta/api"
	"github.com/sinkerine/yeuta/client"
)

// ThumbnailConcurrency caps the grid's in-flight individual thumbnail reads.
// Summary reads use one GetPhotoSummaries call per api.MaxPhotoSummaries IDs.
const ThumbnailConcurrency = 8

// API is the Phase 1 read/action surface shared by the grid, filter and details.
// Use the context of the viewport/search/active photo to cancel stale reads.
type API interface {
	SearchPhotos(context.Context, api.SearchPhotosRequest, func(api.PhotoSearchPart) error) error
	GetPhotoSummaries(context.Context, api.GetPhotoSummariesRequest) (api.GetPhotoSummariesResult, error)
	GetThumbnail(context.Context, api.GetThumbnailRequest) (api.GetThumbnailResult, error)
	GetPhoto(context.Context, api.GetPhotoRequest) (api.Photo, error)
	GetFilterValues(context.Context, api.GetFilterValuesRequest) (api.GetFilterValuesResult, error)
	ListLibraryFolders(context.Context, api.ListLibraryFoldersRequest) (api.ListLibraryFoldersResult, error)
	ListEquipment(context.Context) (api.ListEquipmentResult, error)
	ListJobs(context.Context, api.ListJobsRequest) (api.ListJobsResult, error)
	GetJob(context.Context, api.GetJobRequest) (api.Job, error)
	UpdateCollection(context.Context, api.UpdateCollectionRequest, int) (client.ActionResult, error)
	SetLensProfile(context.Context, api.SetLensProfileRequest, int) (client.ActionResult, error)
	UpdatePhotos(context.Context, api.UpdatePhotosRequest, int) (client.ActionResult, error)
	UpdateLibraryFolder(context.Context, api.UpdateLibraryFolderRequest) (api.UpdateLibraryFolderResult, error)
	ReloadEquipment(context.Context, api.ReloadEquipmentRequest) (api.ReloadEquipmentResult, error)
	CancelJob(context.Context, api.CancelJobRequest) (api.Job, error)
	ListTags(context.Context) (api.ListTagsResult, error)
	UpdateTag(context.Context, api.UpdateTagRequest) (api.UpdateTagResult, error)
	ListCollections(context.Context) (api.ListCollectionsResult, error)
	ListOperations(context.Context, int64, int) (api.ListOperationsResult, error)
	UndoOperation(context.Context, api.UndoOperationRequest) (api.BatchResult, error)
	CreateUpload(context.Context, api.CreateUploadRequest) (api.CreateUploadResult, error)
}

var _ API = (*client.Client)(nil)

// State belongs to the UI thread. Treat published snapshots, including their
// slices, maps and pointers, as immutable. Zero ActiveID means no active photo.
type State struct {
	Filter            api.Filter
	Sort              *api.Sort
	OrderedIDs        []int64
	Total             int
	Selection         map[int64]bool
	ActiveID          int64
	Connection        client.ConnectionState
	SearchError       string
	QueryRevision     uint64
	Searching, Loaded bool
	// Invalidation changes for each connected refetch or burst. Details and grid
	// caches can use the kinds or the full-refetch bit to refresh what is visible.
	Invalidation          uint64
	ThumbnailInvalidation uint64
	Event                 client.EventUpdate
}

type Model struct {
	api                      API
	ctx                      context.Context
	dispatch                 func(func())
	state                    *ui.Signal[State]
	searchCancel             context.CancelFunc
	searchGeneration         uint64
	refetchPending           bool
	cullingHold              *cullingHold
	cullingSummaryGeneration *ui.Signal[uint64]
	culling                  *cullingController
	editGeneration           uint64
}

func NewModel(ctx context.Context, service API, dispatch func(func())) *Model {
	initial := State{Filter: api.Filter{Version: api.FilterVersion}, Connection: client.Connecting}
	return &Model{api: service, ctx: ctx, dispatch: dispatch, cullingSummaryGeneration: ui.NewSignal(uint64(0)), state: ui.NewSignalFunc(initial, func(State, State) bool { return false })}
}

// State tracks the model in a mygo view. Snapshot is the untracked equivalent
// for UI event handlers and tests. Both are only called on the UI thread.
func (m *Model) State() State             { return m.state.Get() }
func (m *Model) Snapshot() State          { return m.state.Peek() }
func (m *Model) API() API                 { return m.api }
func (m *Model) Context() context.Context { return m.ctx }

// CanTargetSelection gates actions until the current query has a complete list.
// Background refetches retain that list and its selection, even on failure.
func (s State) CanTargetSelection() bool { return s.Loaded }

func (m *Model) SetQuery(filter api.Filter, sort *api.Sort) {
	m.cancelSearch()
	m.cullingHold = nil
	s := m.Snapshot()
	s.Filter, s.Sort = filter, sort
	s.QueryRevision++
	s.Searching, s.Loaded, s.SearchError = false, false, ""
	s.OrderedIDs, s.Total = nil, 0
	m.state.Set(s)
	m.Refresh()
}

func (m *Model) SetSelection(ids map[int64]bool, active int64) {
	s := m.Snapshot()
	s.Selection, s.ActiveID = maps.Clone(ids), active
	if hold := m.cullingHold; hold != nil && hold.active != active {
		m.cullingHold = nil
		s.OrderedIDs = hold.matches
		keepVisibleSelection(&s)
	}
	m.state.Set(s)
}

// HandleEvents is called on the UI thread with the coalesced SSE update. A
// search invalidated during its fetch is followed by another search.
func (m *Model) HandleEvents(update client.EventUpdate) {
	s := m.Snapshot()
	s.Connection = update.State
	if update.Refetch || update.ThumbnailMayHaveChanged {
		s.ThumbnailInvalidation++
	}
	if update.Refetch || len(update.Kinds) > 0 {
		s.Invalidation++
		s.Event = update
	}
	if update.State != client.Connected && s.Searching {
		m.cancelSearch()
		s.Searching = false
	}
	m.state.Set(s)
	if update.State == client.Connected && (update.Refetch || catalogAffectsSearch(update.Kinds)) {
		m.Refresh()
	}
}

func catalogAffectsSearch(kinds map[api.ChangeKind]bool) bool {
	return kinds[api.ChangePhoto] || kinds[api.ChangeEdit] || kinds[api.ChangeCollection] || kinds[api.ChangeTag] || kinds[api.ChangeStack] || kinds[api.ChangeFolder]
}

func (m *Model) cancelSearch() {
	if m.searchCancel != nil {
		m.searchCancel()
		m.searchCancel = nil
	}
	m.searchGeneration++
	m.refetchPending = false
}

func (m *Model) Refresh() {
	s := m.Snapshot()
	if s.Connection != client.Connected || m.ctx.Err() != nil {
		return
	}
	if s.Searching {
		m.refetchPending = true
		return
	}
	m.cancelSearch()
	generation := m.searchGeneration
	ctx, cancel := context.WithCancel(m.ctx)
	m.searchCancel = cancel
	s.Searching, s.SearchError = true, ""
	publishParts := !s.Loaded
	if publishParts {
		s.OrderedIDs, s.Total = nil, 0
	}
	m.state.Set(s)
	req := api.SearchPhotosRequest{Filter: s.Filter, Sort: s.Sort}
	go func() {
		defer cancel()
		var ids []int64
		var total int
		err := m.api.SearchPhotos(ctx, req, func(part api.PhotoSearchPart) error {
			ids = append(ids, part.PhotoIDs...)
			total = part.Total
			if publishParts {
				// Later parts append without rewriting this published prefix.
				prefix := ids
				m.dispatch(func() {
					if m.searchGeneration != generation || m.ctx.Err() != nil {
						return
					}
					s := m.Snapshot()
					s.OrderedIDs, s.Total = prefix, part.Total
					m.state.Set(s)
				})
			}
			return ctx.Err()
		})
		m.dispatch(func() {
			if m.searchGeneration != generation || m.ctx.Err() != nil {
				return
			}
			s := m.Snapshot()
			s.Searching = false
			if err == nil {
				s.OrderedIDs, s.Total = ids, total
				if hold := m.cullingHold; hold != nil {
					hold.matches = ids
					s.OrderedIDs = hold.visibleIDs()
				}
				s.Loaded = true
				keepVisibleSelection(&s)
			} else {
				s.SearchError = err.Error()
			}
			m.state.Set(s)
			if m.refetchPending {
				m.Refresh()
			}
		})
	}()
}

type cullingHold struct {
	active  int64
	matches []int64
	photos  map[int64]cullingHeldPhoto
}

type cullingHeldPhoto struct{ position, claims int }

// HoldCullingPhotos reserves the targets' current positions across a refetch
// triggered by the client's own event (E07). Call before starting a write.
// Release failed targets on the UI thread using the returned function. Leave
// successful targets held until the active photo changes or SetQuery reapplies
// the filter. An old release cannot affect a new query or culling session.
func (m *Model) HoldCullingPhotos(ids []int64) func(failedIDs []int64) {
	s := m.Snapshot()
	if !s.CanTargetSelection() || len(ids) == 0 {
		return func([]int64) {}
	}
	if m.cullingHold == nil {
		m.cullingHold = &cullingHold{active: s.ActiveID, matches: s.OrderedIDs, photos: make(map[int64]cullingHeldPhoto)}
	}
	hold := m.cullingHold
	claimed := make(map[int64]bool, len(ids))
	for _, id := range ids {
		claimed[id] = false
	}
	for index, id := range s.OrderedIDs {
		if _, requested := claimed[id]; !requested {
			continue
		}
		photo, exists := hold.photos[id]
		if !exists {
			photo.position = index
		}
		photo.claims++
		hold.photos[id], claimed[id] = photo, true
	}
	return func(failedIDs []int64) {
		if m.cullingHold != hold {
			return
		}
		for _, id := range failedIDs {
			if !claimed[id] {
				continue
			}
			delete(claimed, id)
			photo := hold.photos[id]
			photo.claims--
			if photo.claims == 0 {
				delete(hold.photos, id)
			} else {
				hold.photos[id] = photo
			}
		}
		s := m.Snapshot()
		s.OrderedIDs = hold.visibleIDs()
		if len(hold.photos) == 0 {
			m.cullingHold = nil
		}
		keepVisibleSelection(&s)
		m.state.Set(s)
	}
}

func (h *cullingHold) visibleIDs() []int64 {
	missing := maps.Clone(h.photos)
	for _, id := range h.matches {
		delete(missing, id)
	}
	if len(missing) == 0 {
		return h.matches
	}
	ids := slices.SortedFunc(maps.Keys(missing), func(a, b int64) int {
		if delta := missing[a].position - missing[b].position; delta != 0 {
			return delta
		}
		return cmp.Compare(a, b)
	})
	visible := make([]int64, 0, len(h.matches)+len(ids))
	var next int
	for _, id := range ids {
		take := min(max(0, missing[id].position-len(visible)), len(h.matches)-next)
		visible = append(visible, h.matches[next:next+take]...)
		visible = append(visible, id)
		next += take
	}
	return append(visible, h.matches[next:]...)
}

func keepVisibleSelection(s *State) {
	if len(s.Selection) == 0 && s.ActiveID == 0 {
		return
	}
	selection := make(map[int64]bool)
	var active int64
	for _, id := range s.OrderedIDs {
		if s.Selection[id] {
			selection[id] = true
		}
		if s.ActiveID == id {
			active = id
		}
	}
	s.Selection, s.ActiveID = selection, active
}

// StartAction starts an action from the UI thread and returns its result there.
// Capture the target in run before starting; neither run nor a background reader
// should consult mutable UI state. The caller handles confirmations and results.
func StartAction[T any](m *Model, run func(context.Context, API) (T, error), done func(T, error)) {
	go func() {
		result, err := run(m.ctx, m.api)
		m.dispatch(func() {
			if m.ctx.Err() == nil {
				done(result, err)
			}
		})
	}()
}
