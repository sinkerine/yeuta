package library

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/sinkerine/yeuta/api"
)

const filterbarDebounce = 250 * time.Millisecond

type filterbarEditor struct {
	model       *Model
	draft       *ui.Signal[api.Filter]
	disabled    map[string]*ui.Signal[bool]
	paused      *ui.Signal[bool]
	timer       *time.Timer
	editVersion uint64
	problem     *ui.Signal[string]
}

type filterbarField struct {
	key, label string
	clear      func(*api.Filter)
	controls   func(*filterbarEditor, *ui.Signal[[]api.FilterValue])
}

func (e *filterbarEditor) apply() {
	e.editVersion++
	if e.timer != nil {
		e.timer.Stop()
		e.timer = nil
	}
	s := e.model.Snapshot()
	filter := e.query(s.Filter.Source)
	if !reflect.DeepEqual(filter, s.Filter) {
		e.model.SetQuery(filter, s.Sort)
	}
}

func (e *filterbarEditor) query(source *api.FilterSource) api.Filter {
	filter := e.draft.Peek()
	filter.Source = source
	if e.paused.Peek() {
		return api.Filter{Version: api.FilterVersion, Source: source}
	}
	for _, field := range filterbarFields() {
		if e.disabled[field.key].Peek() {
			field.clear(&filter)
		}
	}
	return filter
}

func (e *filterbarEditor) edit(debounce bool, change func(*api.Filter)) {
	draft := e.draft.Peek()
	change(&draft)
	if reflect.DeepEqual(draft, e.draft.Peek()) {
		return
	}
	e.draft.Set(draft)
	if !debounce {
		e.apply()
		return
	}
	if e.timer != nil {
		e.timer.Stop()
	}
	e.editVersion++
	version := e.editVersion
	e.timer = time.AfterFunc(filterbarDebounce, func() {
		e.model.dispatch(func() {
			if e.model.ctx.Err() == nil && e.editVersion == version {
				e.apply()
			}
		})
	})
}

// FilterBar owns the predicates; callers may change the source via Model.SetQuery.
func FilterBar(model *Model) {
	fields := filterbarFields()
	editor := &filterbarEditor{model: model, draft: ui.NewSignalFunc(model.Snapshot().Filter, filterbarEqual),
		paused: ui.NewSignal(false), disabled: make(map[string]*ui.Signal[bool]), problem: ui.NewSignal("")}
	labels := make(map[string]string)
	options := make([]string, 0, len(fields))
	for _, field := range fields {
		labels[field.key] = field.label
		options = append(options, field.key)
		editor.disabled[field.key] = ui.NewSignal(false)
	}
	ui.OnCleanup(func() {
		editor.editVersion++
		if editor.timer != nil {
			editor.timer.Stop()
		}
	})
	expanded := ui.NewSignal(false)
	selected := ui.NewSignal(options[0])
	saving, saveStatus, name := ui.NewSignal(false), ui.NewSignal(""), ui.NewSignal("")
	ui.Column().Style(style.Width(style.Fill), style.MinWidth(0), style.Gap(6)).Children(func() {
		ui.Row().Style(style.Wrap(true), style.Gap(8), style.Align(style.Center)).Children(func() {
			ui.Button("Filters").OnClick(func() { expanded.Set(!expanded.Peek()) })
			ui.Text(func() string {
				s := model.State()
				if s.Searching && !s.Loaded {
					return "Searching…"
				}
				if !s.Loaded {
					return ""
				}
				return fmt.Sprintf("%d photos", s.Total)
			})
		})
		ui.Text(func() string { return model.State().SearchError }).Hidden(func() bool { return model.State().SearchError == "" }).Style(style.Width(style.Fill))
		ui.Show(expanded, func() {
			ui.ScrollView().Style(style.Width(style.Fill), style.MaxHeight(188)).Children(func() {
				ui.Column().Style(style.Width(style.Fill), style.Gap(6), style.Padding(0, 6, 4, 0)).Children(func() {
					ui.Row().Style(style.Wrap(true), style.Align(style.Center), style.Gap(5)).Children(func() {
						ui.Button(func() string {
							if editor.paused.Get() {
								return "Resume filters"
							}
							return "Pause filters"
						}).OnClick(func() { editor.paused.Set(!editor.paused.Peek()); editor.apply() })
						ui.Button("Clear filters").OnClick(func() {
							editor.paused.Set(false)
							for _, signal := range editor.disabled {
								signal.Set(false)
							}
							editor.draft.Set(api.Filter{Version: api.FilterVersion})
							editor.problem.Set("")
							expanded.Set(false)
							editor.apply()
						})
						ui.SelectNamed(selected, options, func(key string) string { return labels[key] }).Label("Filter field").Style(style.Width(144))
					})
					ui.Watch(selected.Get, func(_, _ string) { editor.problem.Set("") })
					ui.DynamicOn(selected.Get, func(key string) {
						for _, field := range fields {
							if field.key == key {
								filterbarFieldView(editor, field)
								break
							}
						}
					})
					ui.Text(editor.problem).Hidden(func() bool { return editor.problem.Get() == "" }).Style(style.Width(style.Fill))
					ui.Row().Style(style.Wrap(true), style.Align(style.Center), style.Gap(5)).Children(func() {
						filterbarSort(editor)
						ui.TextInput(name).Label("Smart collection name").Placeholder("Collection name").Style(style.Width(132))
						ui.Button("Save smart collection").Disabled(func() bool { return saving.Get() || strings.TrimSpace(name.Get()) == "" || editor.problem.Get() != "" }).OnClick(func() {
							editor.apply()
							filter, collectionName := model.Snapshot().Filter, strings.TrimSpace(name.Peek())
							saving.Set(true)
							saveStatus.Set("")
							model.editGeneration++
							StartAction(model, func(ctx context.Context, service API) (api.Collection, error) {
								return filterbarSave(ctx, service, filter, collectionName)
							}, func(result api.Collection, err error) {
								saving.Set(false)
								if err != nil {
									saveStatus.Set(err.Error())
									return
								}
								saveStatus.Set("Saved “" + result.Name + "”")
								if strings.TrimSpace(name.Peek()) == collectionName {
									name.Set("")
								}
							})
						})
					})
					ui.Text(saveStatus).Hidden(func() bool { return saveStatus.Get() == "" }).Style(style.Width(style.Fill))
				})
			})
		})
	})
}

func filterbarFieldView(editor *filterbarEditor, field filterbarField) {
	ui.Row().Style(style.Wrap(true), style.Align(style.Center), style.Gap(5)).Children(func() {
		disabled := editor.disabled[field.key]
		ui.Button(func() string {
			if disabled.Get() {
				return "Enable " + field.label
			}
			return "Disable " + field.label
		}).OnClick(func() { disabled.Set(!disabled.Peek()); editor.apply() })
		values := ui.NewSignalFunc([]api.FilterValue(nil), filterbarEqual)
		if field.key != "text" {
			filterbarFacets(editor.model, field.key, values)
		}
		field.controls(editor, values)
	})
}

type filterbarFacetKey struct {
	filter   api.Filter
	revision uint64
}

func filterbarFacets(model *Model, field string, values *ui.Signal[[]api.FilterValue]) {
	var cancel context.CancelFunc
	problem := ui.NewSignal("")
	loading := ui.NewSignal(false)
	ui.OnCleanup(func() {
		if cancel != nil {
			cancel()
		}
	})
	ui.WatchFunc(func() filterbarFacetKey { s := model.State(); return filterbarFacetKey{s.Filter, s.Invalidation} }, func(key, _ filterbarFacetKey) {
		if cancel != nil {
			cancel()
		}
		ctx, stop := context.WithCancel(model.ctx)
		cancel = stop
		loading.Set(true)
		problem.Set("")
		values.Set(nil)
		go func() {
			result, err := model.API().GetFilterValues(ctx, api.GetFilterValuesRequest{Filter: key.filter, Field: field})
			model.dispatch(func() {
				s := model.Snapshot()
				if ctx.Err() != nil || key.revision != s.Invalidation || !reflect.DeepEqual(key.filter, s.Filter) {
					return
				}
				loading.Set(false)
				if err != nil {
					problem.Set(err.Error())
					return
				}
				values.Set(result.Values)
			})
		}()
	}, filterbarEqual)
	ui.Text("Loading values…").Hidden(func() bool { return !loading.Get() })
	ui.Text(problem).Hidden(func() bool { return problem.Get() == "" }).Style(style.Width(style.Fill))
}

func filterbarSave(ctx context.Context, service API, filter api.Filter, name string) (api.Collection, error) {
	if source := filter.Source; source != nil && source.CollectionID != nil {
		list, err := service.ListCollections(ctx)
		if err != nil {
			return api.Collection{}, err
		}
		manual := false
		for _, collection := range list.Collections {
			if collection.ID == *source.CollectionID {
				manual = collection.Kind == api.CollectionKindManual
				break
			}
		}
		if !manual {
			return api.Collection{}, fmt.Errorf("a smart collection cannot use another smart collection as its source; switch to a folder, manual collection, or the whole library")
		}
	}
	result, err := service.UpdateCollection(ctx, api.UpdateCollectionRequest{Action: api.CollectionActionCreate, Kind: api.CollectionKindSmart, Name: name, Filter: &filter}, 0)
	if err != nil {
		return api.Collection{}, err
	}
	if result.Collection == nil || result.Collection.Collection == nil {
		return api.Collection{}, fmt.Errorf("server did not return the saved collection")
	}
	return *result.Collection.Collection, nil
}

func filterbarSort(editor *filterbarEditor) {
	model := editor.model
	manual := ui.NewSignal(false)
	problem := ui.NewSignal("")
	type sourceKey struct {
		id       int64
		revision uint64
	}
	var cancel context.CancelFunc
	ui.OnCleanup(func() {
		if cancel != nil {
			cancel()
		}
	})
	ui.Watch(func() sourceKey {
		s := model.State()
		if source := s.Filter.Source; source != nil && source.CollectionID != nil {
			return sourceKey{*source.CollectionID, s.Invalidation}
		}
		return sourceKey{}
	}, func(key, old sourceKey) {
		if cancel != nil {
			cancel()
		}
		if key.id != old.id {
			manual.Set(false)
		}
		problem.Set("")
		if key.id == 0 {
			return
		}
		ctx, stop := context.WithCancel(model.ctx)
		cancel = stop
		go func() {
			result, err := model.API().ListCollections(ctx)
			model.dispatch(func() {
				if ctx.Err() != nil {
					return
				}
				available := false
				if err != nil {
					problem.Set(err.Error())
				} else {
					for _, collection := range result.Collections {
						if collection.ID == key.id && collection.Kind == api.CollectionKindManual {
							available = true
							break
						}
					}
				}
				manual.Set(available)
			})
		}()
	})
	labels := map[string]string{string(api.SortCaptured): "Capture time", string(api.SortImported): "Import time", string(api.SortEdited): "Edit time", string(api.SortRating): "Rating", string(api.SortFileName): "File name", string(api.SortCustom): "Custom order"}
	field := ui.NewSignal(string(api.SortCaptured))
	sortNow := func() api.Sort {
		if sort := model.Snapshot().Sort; sort != nil {
			return *sort
		}
		return api.DefaultSort()
	}
	ui.Watch(func() api.Sort {
		if sort := model.State().Sort; sort != nil {
			return *sort
		}
		return api.DefaultSort()
	}, func(sort, _ api.Sort) { field.Set(string(sort.By)) })
	ui.Watch(field.Get, func(by, _ string) {
		sort := sortNow()
		if string(sort.By) != by {
			sort.By = api.SortField(by)
			model.SetQuery(editor.query(model.Snapshot().Filter.Source), &sort)
		}
	})
	ui.SelectNamed(field, func() []string {
		options := []string{string(api.SortCaptured), string(api.SortImported), string(api.SortEdited), string(api.SortRating), string(api.SortFileName)}
		if manual.Get() {
			options = append(options, string(api.SortCustom))
		}
		return options
	}, func(value string) string { return labels[value] }).Label("Sort by").Style(style.Width(120))
	ui.Button(func() string {
		if sort := model.State().Sort; sort != nil && sort.Desc {
			return "Sort direction: Descending"
		}
		return "Sort direction: Ascending"
	}).OnClick(func() {
		sort := sortNow()
		sort.Desc = !sort.Desc
		model.SetQuery(editor.query(model.Snapshot().Filter.Source), &sort)
	})
	ui.Text(problem).Hidden(func() bool { return problem.Get() == "" }).Style(style.Width(style.Fill))
}

func filterbarToggle[T comparable](values []T, value T) []T {
	result := make([]T, 0, len(values)+1)
	found := false
	for _, old := range values {
		if old == value {
			found = true
			continue
		}
		result = append(result, old)
	}
	if !found {
		result = append(result, value)
	}
	if len(result) == 0 {
		return nil
	}
	return result
}

func filterbarEqual[T any](a, b T) bool { return reflect.DeepEqual(a, b) }
