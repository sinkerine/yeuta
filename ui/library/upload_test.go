package library

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"testing"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/sinkerine/yeuta/api"
	"github.com/sinkerine/yeuta/client"
)

type uploadTestAPI struct {
	API
	names []string
}

func (a *uploadTestAPI) CreateUpload(_ context.Context, r api.CreateUploadRequest) (api.CreateUploadResult, error) {
	a.names = append(a.names, r.FileName)
	return api.CreateUploadResult{UploadURL: "/ticket/" + r.FileName}, nil
}

func TestUploadContinuesAfterRefusalAndKeepsDuplicateID(t *testing.T) {
	service := new(uploadTestAPI)
	duplicate := true
	files := []DroppedFile{
		{Name: "first.arw", Put: func(_ context.Context, url string) (api.UploadResult, error) {
			if url != "/ticket/first.arw" {
				t.Fatal(url)
			}
			return api.UploadResult{}, errors.New("not RAW")
		}},
		{Name: "copy.arw", Put: func(_ context.Context, url string) (api.UploadResult, error) {
			if url != "/ticket/copy.arw" {
				t.Fatal(url)
			}
			return api.UploadResult{PhotoID: 48, Duplicate: &duplicate}, nil
		}},
	}
	first, err := uploadPut(context.Background(), service, files[0])
	if err == nil || err.Error() != "not RAW" || first.PhotoID != 0 {
		t.Fatalf("%+v %v", first, err)
	}
	second, err := uploadPut(context.Background(), service, files[1])
	if err != nil || second.PhotoID != 48 || second.Duplicate == nil || !*second.Duplicate || !reflect.DeepEqual(service.names, []string{"first.arw", "copy.arw"}) {
		t.Fatalf("%+v %v %v", second, err, service.names)
	}
}

// Mutation: ignore the pointer, drop on the grid instead of the manual
// collection, or let a clipped row intercept a drop outside the scroll pane.
func TestUploadRoutesNativeAndWebDropsToMountedTargets(t *testing.T) {
	for _, native := range []bool{false, true} {
		t.Run(fmt.Sprintf("native=%v", native), func(t *testing.T) {
			drops := new(FileDrops)
			if native {
				drops.NativeFiles = func(paths []string) []DroppedFile {
					out := make([]DroppedFile, len(paths))
					for i, path := range paths {
						out[i].Name = path
					}
					return out
				}
			}
			var targets []UploadTarget
			var names [][]string
			drops.Receive = func(target UploadTarget, files []DroppedFile) {
				targets = append(targets, target)
				var row []string
				for _, file := range files {
					row = append(row, file.Name)
				}
				names = append(names, row)
			}
			view := ui.NewTester(func() {
				ui.Row().Children(func() {
					grid := ui.Box().Style(style.Width(240), style.Height(160))
					drops.Register(grid, UploadTarget{})
					collection := ui.Box().Style(style.Width(160), style.Height(160))
					drops.uploadRegister(collection, UploadTarget{CollectionID: 17}, func() ui.Rect { return ui.Rect{X: 240, Y: 0, W: 160, H: 100} })
				})
			}, 400, 200)
			defer view.Close()
			for _, at := range []ui.Point{{X: 50, Y: 50}, {X: 300, Y: 50}} {
				if native {
					if !view.DropFiles(at, "one.arw", "two.arw") {
						t.Fatal("native drop refused", at)
					}
				} else if !drops.Deliver(at, []DroppedFile{{Name: "one.arw"}, {Name: "two.arw"}}) {
					t.Fatal("web drop refused", at)
				}
			}
			if !native && drops.Deliver(ui.Point{X: 300, Y: 140}, []DroppedFile{{Name: "outside.arw"}}) {
				t.Fatal("clipped row accepted drop")
			}
			if !reflect.DeepEqual(targets, []UploadTarget{{}, {CollectionID: 17}}) || !reflect.DeepEqual(names, [][]string{{"one.arw", "two.arw"}, {"one.arw", "two.arw"}}) {
				t.Fatalf("targets=%+v files=%v", targets, names)
			}
		})
	}
}

type uploadCollectionAPI struct {
	API
	request api.UpdateCollectionRequest
}

func (*uploadCollectionAPI) ListCollections(context.Context) (api.ListCollectionsResult, error) {
	return api.ListCollectionsResult{Collections: []api.Collection{{ID: 22, Kind: api.CollectionKindManual, Revision: 19}}}, nil
}
func (a *uploadCollectionAPI) UpdateCollection(_ context.Context, request api.UpdateCollectionRequest, _ int) (client.ActionResult, error) {
	a.request = request
	return client.ActionResult{Batch: &api.BatchResult{Items: []api.BatchItem{{PhotoID: 48, Status: "applied"}}}}, nil
}

// Mutation: add a new ID for a duplicate or omit the collection revision.
func TestUploadAddsReturnedPhotoIDToManualCollection(t *testing.T) {
	service := new(uploadCollectionAPI)
	err := uploadAddToCollection(t.Context(), service, 22, 48)
	req := service.request
	if err != nil || req.Action != api.CollectionActionAdd || req.CollectionID == nil || *req.CollectionID != 22 || req.BaseRevision == nil || *req.BaseRevision != 19 || req.Target == nil || !reflect.DeepEqual(req.Target.PhotoIDs, []int64{48}) {
		t.Fatalf("%+v %v", req, err)
	}
}

// Mutation: mint another ticket or invoke Put for a file after cancellation.
func TestUploadCancellationDoesNotStartAnotherFile(t *testing.T) {
	service := new(uploadTestAPI)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	file := DroppedFile{Name: "next.arw", Put: func(context.Context, string) (api.UploadResult, error) {
		t.Fatal("canceled batch started another file")
		return api.UploadResult{}, nil
	}}
	result, err := uploadPut(ctx, service, file)
	if result.PhotoID != 0 || !errors.Is(err, context.Canceled) || len(service.names) != 0 {
		t.Fatalf("%+v %v %v", result, err, service.names)
	}
}

func TestUploadRetriesCollectionRevision(t *testing.T) {
	service := new(uploadConflictAPI)
	if err := uploadAddToCollection(t.Context(), service, 22, 48); err != nil || !reflect.DeepEqual(service.revisions, []int64{19, 20}) {
		t.Fatalf("revisions=%v error=%v", service.revisions, err)
	}
}

type uploadConflictAPI struct {
	API
	revisions []int64
}

func (a *uploadConflictAPI) ListCollections(context.Context) (api.ListCollectionsResult, error) {
	return api.ListCollectionsResult{Collections: []api.Collection{{ID: 22, Kind: api.CollectionKindManual, Revision: 19 + int64(len(a.revisions))}}}, nil
}

func (a *uploadConflictAPI) UpdateCollection(_ context.Context, request api.UpdateCollectionRequest, _ int) (client.ActionResult, error) {
	a.revisions = append(a.revisions, *request.BaseRevision)
	if *request.BaseRevision == 19 {
		return client.ActionResult{}, api.Error{Code: api.Conflict, Message: "collection updated"}
	}
	return client.ActionResult{Batch: &api.BatchResult{Items: []api.BatchItem{{PhotoID: 48, Status: "applied"}}}}, nil
}

func TestUploadKeepsServerRefusalSeparateFromInterruptedConnection(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want string
	}{
		{api.Error{Code: api.InvalidArgument, Message: "not an ARW"}, "refused — not an ARW"},
		{errors.New("connection reset"), "transfer failed — connection reset"},
	} {
		if got := uploadFailure(t.Context(), tc.err); got != tc.want {
			t.Fatalf("got %q want %q", got, tc.want)
		}
	}
}
