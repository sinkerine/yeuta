package library

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/sinkerine/yeuta/api"
	"github.com/sinkerine/yeuta/client"
)

func Sidebar(model *Model) { SidebarWithNavigation(model, NewDetailsNavigation(), &FileDrops{}) }

func sidebarSource(state State, source *api.FilterSource) (api.Filter, *api.Sort) {
	filter, sort := state.Filter, state.Sort
	if sort != nil && sort.By == api.SortCustom && (source == nil || source.CollectionID == nil || state.Filter.Source == nil || state.Filter.Source.CollectionID == nil || *source.CollectionID != *state.Filter.Source.CollectionID) {
		sort = nil
	}
	filter.Source = source
	return filter, sort
}

func SidebarWithNavigation(model *Model, nav *DetailsNavigation, drops *FileDrops) {
	reload, busy, notice := ui.NewSignal(uint64(0)), ui.NewSignal(false), ui.NewSignal("")
	outcome := ui.NewSignalFunc(batchOutcome{}, func(batchOutcome, batchOutcome) bool { return false })
	confirm := ui.NewSignal((*sidebarConfirmation)(nil))
	key := func() detailsReadKey[bool] {
		return detailsReadKey[bool]{target: true, revision: model.State().Invalidation, reload: reload.Get()}
	}
	folders := detailsRead(model, key, func(ctx context.Context, _ bool) (api.ListLibraryFoldersResult, error) {
		return model.API().ListLibraryFolders(ctx, api.ListLibraryFoldersRequest{})
	})
	collections := detailsRead(model, key, func(ctx context.Context, _ bool) (api.ListCollectionsResult, error) {
		return model.API().ListCollections(ctx)
	})
	tags := detailsRead(model, key, func(ctx context.Context, _ bool) (api.ListTagsResult, error) { return model.API().ListTags(ctx) })
	actions := sidebarActions{model, nav, busy, notice, reload, confirm}
	selectSource := func(source *api.FilterSource) {
		filter, sort := sidebarSource(model.Snapshot(), source)
		model.SetQuery(filter, sort)
	}
	dropPhotos := func(ids []int64, action batchAction) {
		if busy.Peek() || !model.Snapshot().CanTargetSelection() || len(ids) == 0 {
			return
		}
		target := api.Target{PhotoIDs: slices.Clone(ids)}
		run := func() {
			if !model.Snapshot().CanTargetSelection() {
				return
			}
			model.editGeneration++
			busy.Set(true)
			notice.Set("")
			outcome.Set(batchOutcome{})
			StartAction(model, func(ctx context.Context, s API) (batchOutcome, error) {
				return batchExecute(ctx, s, target, false, action)
			}, func(result batchOutcome, err error) { actions.finish("", err); outcome.Set(result) })
		}
		if len(ids) <= api.MaxExplicitTargetPhotos {
			run()
			return
		}
		revision := model.Snapshot().QueryRevision
		confirm.Set(&sidebarConfirmation{fmt.Sprintf("Affect %d photos?", len(ids)), func() {
			if model.Snapshot().QueryRevision == revision {
				run()
			}
		}})
	}
	ui.Text("Library").Style(style.FontSize(17), style.FontWeight(style.Bold))
	ui.Text(notice.Get).Hidden(func() bool { return notice.Get() == "" })
	ui.Dynamic(func() {
		if p := confirm.Get(); p != nil {
			ui.Text(p.label)
			ui.Button("Confirm").OnClick(func() { confirm.Set(nil); p.apply() })
			ui.Button("Cancel").OnClick(func() { confirm.Set(nil) })
		}
	})
	ui.Dynamic(func() { batchOutcomeView(model, outcome.Get(), func() { outcome.Set(batchOutcome{}) }) })
	scroll := ui.ScrollView().Style(style.Height(style.Fill), style.MinHeight(0), style.Width(style.Fill))
	scroll.Children(func() {
		sidebarSourceButton("All photos", func() bool { return model.State().Filter.Source == nil }, func() { selectSource(nil); nav.ShowPhoto() })
		ui.Button("Browse folders").OnClick(nav.ShowFolders)
		ui.Button("View equipment").OnClick(nav.ShowEquipment)
		ui.Button("Browse jobs").OnClick(func() { nav.ShowJobs(0) })
		ui.Text("Folders").Style(style.FontWeight(style.Bold))
		detailsReadStatus(folders)
		ui.Dynamic(func() {
			all := folders.Get().value.Folders
			for _, entry := range all {
				folder := api.FolderRef{Root: entry.Root, Path: entry.Path}
				name := folderDisplayName(entry.Root, entry.Path)
				covered := !entry.Watched && folderCoveredBy(entry, all) != ""
				selected := func() bool {
					s := model.State().Filter.Source
					return s != nil && s.Folder != nil && s.Folder.Root == folder.Root && s.Folder.Path == folder.Path
				}
				sidebarSourceButton(name, selected, func() { selectSource(&api.FilterSource{Folder: &folder}); nav.ShowFolder(folder) })
				ui.Dynamic(func() {
					if selected() {
						switch {
						case entry.Watched:
							actions.folderButton("Unwatch", api.FolderActionUnwatch, folder)
							actions.folderButton("Rescan", api.FolderActionRescan, folder)
						case covered:
							actions.folderButton("Rescan", api.FolderActionRescan, folder)
						default:
							actions.folderButton("Watch", api.FolderActionWatch, folder)
						}
					}
				})
			}
		})
		ui.Text("Collections").Style(style.FontWeight(style.Bold))
		createName := ui.NewSignal("")
		ui.TextInput(createName).Placeholder("Collection name").Style(style.Width(style.Fill))
		ui.Button("Create manual").Disabled(func() bool { return busy.Get() || strings.TrimSpace(createName.Get()) == "" }).OnClick(func() {
			actions.collection(api.UpdateCollectionRequest{Action: api.CollectionActionCreate, Kind: api.CollectionKindManual, Name: strings.TrimSpace(createName.Peek())})
		})
		detailsReadStatus(collections)
		ui.Dynamic(func() {
			for _, collection := range collections.Get().value.Collections {
				selected := func() bool {
					s := model.State().Filter.Source
					return s != nil && s.CollectionID != nil && *s.CollectionID == collection.ID
				}
				hot := ui.NewSignal(false)
				row := ui.Column().Style(style.Width(style.Fill), style.Dynamic(func() style.Attr {
					if hot.Get() {
						return style.Background(style.Palette.Border)
					}
					return style.Attr{}
				}))
				if collection.Kind == api.CollectionKindManual {
					row.OnDragOver(func(_ GridPhotoDrag, in bool) { hot.Set(in) })
					row.OnDrop(func(d GridPhotoDrag, _ ui.Point) {
						dropPhotos(d.PhotoIDs, batchCollectionAction(collection, api.CollectionActionAdd))
					})
					if drops != nil {
						drops.uploadRegister(row, UploadTarget{CollectionID: collection.ID, CollectionName: collection.Name}, scroll.Bounds)
					}
				} else {
					if drops != nil {
						drops.uploadRegister(row, UploadTarget{Refusal: "Smart collections are defined by filters and cannot accept files."}, scroll.Bounds)
					}
					row.OnDragOver(func(_ GridPhotoDrag, in bool) {
						if in {
							notice.Set("Smart collections are defined by filters and cannot accept photos.")
						}
					})
					row.OnDrop(func(_ GridPhotoDrag, _ ui.Point) {
						notice.Set("Smart collections are defined by filters and cannot accept photos.")
					})
				}
				row.Children(func() {
					sidebarSourceButton(collection.Name, selected, func() { selectSource(&api.FilterSource{CollectionID: &collection.ID}); nav.ShowPhoto() })
					ui.Text("Drop to add photos").Hidden(func() bool { return !hot.Get() })
				})
				ui.Dynamic(func() {
					if selected() {
						actions.collectionEdit(collection)
					}
				})
			}
		})
		ui.Text("Tags").Style(style.FontWeight(style.Bold))
		detailsReadStatus(tags)
		ui.Dynamic(func() {
			for _, tag := range tags.Get().value.Tags {
				selected := func() bool { return slices.Contains(model.State().Filter.Tag, tag.Name) }
				hot := ui.NewSignal(false)
				ui.Column().Style(style.Width(style.Fill)).OnDragOver(func(_ GridPhotoDrag, in bool) { hot.Set(in) }).OnDrop(func(d GridPhotoDrag, _ ui.Point) {
					dropPhotos(d.PhotoIDs, batchPhotoAction(api.UpdatePhotosRequest{AddTags: []string{tag.Name}}))
				}).Children(func() {
					sidebarSourceButton(tag.Name, selected, func() {
						state := model.Snapshot()
						filter := state.Filter
						filter.Tag = slices.Clone(filter.Tag)
						if selected() {
							filter.Tag = slices.DeleteFunc(filter.Tag, func(v string) bool { return v == tag.Name })
						} else {
							filter.Tag = append(filter.Tag, tag.Name)
						}
						model.SetQuery(filter, state.Sort)
						nav.ShowPhoto()
					})
					ui.Text("Drop to tag photos").Hidden(func() bool { return !hot.Get() })
				})
				ui.Dynamic(func() {
					if selected() {
						actions.tagEdit(tag)
					}
				})
			}
		})
	})
}

func sidebarSourceButton(name string, selected func() bool, choose func()) {
	ui.Button(func() string {
		if selected() {
			return "✓ " + name
		}
		return name
	}).Style(style.Width(style.Fill)).OnClick(choose)
}

type sidebarConfirmation struct {
	label string
	apply func()
}
type sidebarActions struct {
	model   *Model
	nav     *DetailsNavigation
	busy    *ui.Signal[bool]
	notice  *ui.Signal[string]
	reload  *ui.Signal[uint64]
	confirm *ui.Signal[*sidebarConfirmation]
}

func (a sidebarActions) finish(message string, err error) {
	a.busy.Set(false)
	if err != nil {
		a.notice.Set(err.Error())
		return
	}
	a.notice.Set(message)
	a.reload.Set(a.reload.Peek() + 1)
}

func (a sidebarActions) folderButton(label, action string, folder api.FolderRef) {
	ui.Button(label).Disabled(a.busy.Get).OnClick(func() {
		a.busy.Set(true)
		a.model.editGeneration++
		StartAction(a.model, func(ctx context.Context, s API) (api.UpdateLibraryFolderResult, error) {
			return s.UpdateLibraryFolder(ctx, api.UpdateLibraryFolderRequest{Folder: folder, Action: action})
		}, func(r api.UpdateLibraryFolderResult, err error) {
			a.finish("Folder updated", err)
			if err == nil && r.JobID != nil {
				a.nav.ShowJobs(*r.JobID)
			}
		})
	})
}

func (a sidebarActions) collectionEdit(collection api.Collection) {
	name := ui.NewSignal("")
	ui.TextInput(name).Placeholder("New collection name").Style(style.Width(style.Fill))
	ui.Button("Rename collection").Disabled(func() bool { return a.busy.Get() || strings.TrimSpace(name.Get()) == "" }).OnClick(func() {
		a.collection(api.UpdateCollectionRequest{Action: api.CollectionActionRename, CollectionID: &collection.ID, BaseRevision: &collection.Revision, Name: strings.TrimSpace(name.Peek()), DryRun: true})
	})
	ui.Button("Delete collection").Disabled(a.busy.Get).OnClick(func() {
		a.collection(api.UpdateCollectionRequest{Action: api.CollectionActionDelete, CollectionID: &collection.ID, BaseRevision: &collection.Revision, DryRun: true})
	})
}

func (a sidebarActions) collection(req api.UpdateCollectionRequest) {
	if a.busy.Peek() {
		return
	}
	a.busy.Set(true)
	if !req.DryRun {
		a.model.editGeneration++
	}
	StartAction(a.model, func(ctx context.Context, s API) (client.ActionResult, error) { return s.UpdateCollection(ctx, req, 0) }, func(r client.ActionResult, err error) {
		if err != nil {
			a.finish("", err)
			return
		}
		if req.DryRun && r.Collection != nil {
			a.busy.Set(false)
			req.DryRun = false
			a.confirm.Set(&sidebarConfirmation{fmt.Sprintf("%s collection affecting %d photos?", req.Action, r.Collection.Count), func() { a.collection(req) }})
			return
		}
		if req.Action == api.CollectionActionDelete {
			state := a.model.Snapshot()
			source := state.Filter.Source
			if source != nil && source.CollectionID != nil && req.CollectionID != nil && *source.CollectionID == *req.CollectionID {
				filter, sort := sidebarSource(state, nil)
				a.model.SetQuery(filter, sort)
			}
		}
		a.finish("Collection updated", nil)
	})
}

func (a sidebarActions) tagEdit(tag api.Tag) {
	name := ui.NewSignal("")
	ui.TextInput(name).Placeholder("New tag name").Style(style.Width(style.Fill))
	ui.Button("Rename tag").Disabled(func() bool { return a.busy.Get() || strings.TrimSpace(name.Get()) == "" }).OnClick(func() {
		a.tag(api.UpdateTagRequest{Action: api.TagActionRename, TagID: tag.ID, Name: strings.TrimSpace(name.Peek()), DryRun: true}, tag.Name)
	})
	ui.Button("Delete tag").Disabled(a.busy.Get).OnClick(func() {
		a.tag(api.UpdateTagRequest{Action: api.TagActionDelete, TagID: tag.ID, DryRun: true}, tag.Name)
	})
}

func (a sidebarActions) tag(req api.UpdateTagRequest, former string) {
	if a.busy.Peek() {
		return
	}
	a.busy.Set(true)
	if !req.DryRun {
		a.model.editGeneration++
	}
	StartAction(a.model, func(ctx context.Context, s API) (api.UpdateTagResult, error) { return s.UpdateTag(ctx, req) }, func(r api.UpdateTagResult, err error) {
		if err != nil {
			a.finish("", err)
			return
		}
		if req.DryRun {
			a.busy.Set(false)
			req.DryRun = false
			a.confirm.Set(&sidebarConfirmation{fmt.Sprintf("%s tag affecting %d photos?", req.Action, r.Count), func() { a.tag(req, former) }})
			return
		}
		state := a.model.Snapshot()
		if slices.Contains(state.Filter.Tag, former) {
			filter := state.Filter
			filter.Tag = slices.DeleteFunc(slices.Clone(filter.Tag), func(v string) bool { return v == former })
			if req.Action == api.TagActionRename && !slices.Contains(filter.Tag, req.Name) {
				filter.Tag = append(filter.Tag, req.Name)
			}
			a.model.SetQuery(filter, state.Sort)
		}
		a.finish("Tag updated", nil)
	})
}
