package library

import (
	"context"
	"reflect"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/sinkerine/yeuta/client"
	"testing"

	"github.com/sinkerine/yeuta/api"
)

// Mutation: clear the existing facets when changing source or keep a manual
// collection's custom order after switching to a different destination.
func TestSidebarSourcePreservesFacetsAndResetsCustomSort(t *testing.T) {
	collection := int64(42)
	source := &api.FilterSource{CollectionID: &collection}
	sort := &api.Sort{By: api.SortCustom, Desc: true}
	state := State{Filter: api.Filter{Version: 1, Source: source, Tag: []string{"generated"}, Flag: []api.Flag{api.FlagPick}}, Sort: sort}
	folder := &api.FilterSource{Folder: &api.FolderRef{Root: "test", Path: "shoot"}}
	for _, test := range []struct {
		source *api.FilterSource
		sort   *api.Sort
	}{{source, sort}, {nil, nil}, {folder, nil}} {
		filter, order := sidebarSource(state, test.source)
		expected := state.Filter
		expected.Source = test.source
		if !reflect.DeepEqual(filter, expected) || !reflect.DeepEqual(order, test.sort) {
			t.Fatalf("source=%+v filter=%+v sort=%+v", test.source, filter, order)
		}
	}
	if state.Filter.Source != source || state.Sort != sort {
		t.Fatal("source changed the original snapshot")
	}
}

type sidebarTesterAPI struct {
	API
	folders     chan api.UpdateLibraryFolderRequest
	collections chan api.UpdateCollectionRequest
	photos      chan api.UpdatePhotosRequest
	watched     bool
	folderList  []api.LibraryFolder
}

func (s *sidebarTesterAPI) ListLibraryFolders(context.Context, api.ListLibraryFoldersRequest) (api.ListLibraryFoldersResult, error) {
	if s.folderList != nil {
		return api.ListLibraryFoldersResult{Folders: s.folderList}, nil
	}
	return api.ListLibraryFoldersResult{Folders: []api.LibraryFolder{{Root: "generated", Path: "folder", Watched: s.watched}}}, nil
}
func (*sidebarTesterAPI) ListCollections(context.Context) (api.ListCollectionsResult, error) {
	return api.ListCollectionsResult{Collections: []api.Collection{{ID: 21, Kind: api.CollectionKindManual, Name: "Manual set", Revision: 9}, {ID: 22, Kind: api.CollectionKindSmart, Name: "Smart set"}}}, nil
}
func (*sidebarTesterAPI) ListTags(context.Context) (api.ListTagsResult, error) {
	return api.ListTagsResult{Tags: []api.Tag{{ID: 11, Name: "Proof tag"}}}, nil
}
func (s *sidebarTesterAPI) UpdateLibraryFolder(_ context.Context, req api.UpdateLibraryFolderRequest) (api.UpdateLibraryFolderResult, error) {
	s.folders <- req
	return api.UpdateLibraryFolderResult{}, nil
}
func (s *sidebarTesterAPI) UpdateCollection(_ context.Context, req api.UpdateCollectionRequest, _ int) (client.ActionResult, error) {
	s.collections <- req
	return client.ActionResult{}, nil
}
func (s *sidebarTesterAPI) UpdatePhotos(_ context.Context, req api.UpdatePhotosRequest, _ int) (client.ActionResult, error) {
	s.photos <- req
	return client.ActionResult{}, nil
}

func TestSidebarMountedFolderActions(t *testing.T) {
	for _, tc := range []struct {
		label, action string
		watched       bool
	}{
		{"Watch", api.FolderActionWatch, false}, {"Unwatch", api.FolderActionUnwatch, true}, {"Rescan", api.FolderActionRescan, true},
	} {
		t.Run(tc.label, func(t *testing.T) {
			s := &sidebarTesterAPI{folders: make(chan api.UpdateLibraryFolderRequest, 1), watched: tc.watched}
			callbacks := make(chan func(), 12)
			m := NewModel(t.Context(), s, func(f func()) { callbacks <- f })
			folder := api.FolderRef{Root: "generated", Path: "folder"}
			m.state.Set(State{Loaded: true, Filter: api.Filter{Version: 1, Source: &api.FilterSource{Folder: &folder}}})
			view := ui.NewTester(func() { SidebarWithNavigation(m, NewDetailsNavigation(), nil) }, 300, 640)
			defer view.Close()
			detailsTestWait(t, view, callbacks, tc.label)
			if err := view.Click(tc.label); err != nil {
				t.Fatal(err)
			}
			select {
			case req := <-s.folders:
				if req.Action != tc.action || req.Folder != folder {
					t.Fatalf("got %+v", req)
				}
			case <-time.After(time.Second):
				t.Fatal("no folder request")
			}
		})
	}
}

// Mutation: offer Watch or Unwatch on a subfolder covered by a watched parent,
// or withhold Watch on a similarly named sibling outside the watched folder.
func TestSidebarCoveredFolderActions(t *testing.T) {
	list := []api.LibraryFolder{
		{Root: "generated", Path: ".", Watched: false},
		{Root: "generated", Path: "trip", Watched: true},
		{Root: "generated", Path: "trip/day1", Watched: false},
		{Root: "generated", Path: "trip-extra", Watched: false},
	}
	t.Run("covered_by_parent", func(t *testing.T) {
		s := &sidebarTesterAPI{folders: make(chan api.UpdateLibraryFolderRequest, 1), folderList: list}
		callbacks := make(chan func(), 12)
		m := NewModel(t.Context(), s, func(f func()) { callbacks <- f })
		folder := api.FolderRef{Root: "generated", Path: "trip/day1"}
		m.state.Set(State{Loaded: true, Filter: api.Filter{Version: 1, Source: &api.FilterSource{Folder: &folder}}})
		view := ui.NewTester(func() { SidebarWithNavigation(m, NewDetailsNavigation(), nil) }, 300, 640)
		defer view.Close()
		detailsTestWait(t, view, callbacks, "Rescan")
		if view.HasExactText("Watch") || view.HasExactText("Unwatch") {
			t.Fatalf("covered folder should not offer Watch or Unwatch: %v", view.Texts())
		}
		if err := view.Click("Rescan"); err != nil {
			t.Fatal(err)
		}
		select {
		case req := <-s.folders:
			if req.Action != api.FolderActionRescan || req.Folder != folder {
				t.Fatalf("got %+v", req)
			}
		case <-time.After(time.Second):
			t.Fatal("no rescan request")
		}
	})
	t.Run("similar_sibling_not_covered", func(t *testing.T) {
		s := &sidebarTesterAPI{folders: make(chan api.UpdateLibraryFolderRequest, 1), folderList: list}
		callbacks := make(chan func(), 12)
		m := NewModel(t.Context(), s, func(f func()) { callbacks <- f })
		folder := api.FolderRef{Root: "generated", Path: "trip-extra"}
		m.state.Set(State{Loaded: true, Filter: api.Filter{Version: 1, Source: &api.FilterSource{Folder: &folder}}})
		view := ui.NewTester(func() { SidebarWithNavigation(m, NewDetailsNavigation(), nil) }, 300, 640)
		defer view.Close()
		detailsTestWait(t, view, callbacks, "Watch")
		if view.HasExactText("Unwatch") || view.HasExactText("Rescan") {
			t.Fatalf("uncovered sibling should only offer Watch: %v", view.Texts())
		}
	})
}

func TestSidebarMountedPhotoDrops(t *testing.T) {
	for _, label := range []string{"Manual set", "Smart set", "Proof tag"} {
		t.Run(label, func(t *testing.T) {
			s := &sidebarTesterAPI{collections: make(chan api.UpdateCollectionRequest, 1), photos: make(chan api.UpdatePhotosRequest, 1)}
			callbacks := make(chan func(), 12)
			m := NewModel(t.Context(), s, func(f func()) { callbacks <- f })
			m.state.Set(State{Loaded: true})
			view := ui.NewTester(func() {
				ui.Row().Style(style.Height(style.Fill)).Children(func() {
					ui.Column().Style(style.Width(250), style.Height(style.Fill)).Children(func() { SidebarWithNavigation(m, NewDetailsNavigation(), nil) })
					ui.Button("Photo drag source").DragFrom(func() any { return GridPhotoDrag{PhotoIDs: []int64{19, 23}} })
				})
			}, 700, 700)
			defer view.Close()
			detailsTestWait(t, view, callbacks, label)
			point := func(name string) ui.Point {
				t.Helper()
				box, ok := view.Find(name)
				if !ok {
					t.Fatal(name)
				}
				return ui.Point{X: box.X + box.W/2, Y: box.Y + box.H/2}
			}
			view.Drag(point("Photo drag source"), point(label))
			switch label {
			case "Manual set":
				select {
				case req := <-s.collections:
					if req.Action != api.CollectionActionAdd || req.CollectionID == nil || *req.CollectionID != 21 || req.BaseRevision == nil || *req.BaseRevision != 9 || req.Target == nil || !reflect.DeepEqual(req.Target.PhotoIDs, []int64{19, 23}) {
						t.Fatalf("wrong collection request %+v", req)
					}
				case <-time.After(time.Second):
					t.Fatal("no collection update")
				}
			case "Smart set":
				if !view.HasExactText("Smart collections are defined by filters and cannot accept photos.") {
					t.Fatalf("no refusal: %v", view.Texts())
				}
				select {
				case req := <-s.collections:
					t.Fatalf("smart drop wrote %+v", req)
				case <-time.After(25 * time.Millisecond):
				}
			case "Proof tag":
				select {
				case req := <-s.photos:
					if !reflect.DeepEqual(req.Target.PhotoIDs, []int64{19, 23}) || !reflect.DeepEqual(req.AddTags, []string{"Proof tag"}) {
						t.Fatalf("wrong tag request %+v", req)
					}
				case <-time.After(time.Second):
					t.Fatal("no tag update")
				}
			}
		})
	}
}
