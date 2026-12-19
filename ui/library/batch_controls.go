package library

import (
	"context"
	"strconv"
	"strings"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/sinkerine/yeuta/api"
)

func batchControls(model *Model, folderMode, recursive, narrow *ui.Signal[bool], tag *ui.Signal[string], start func(batchAction, bool), disabled func() bool) {
	rating, flag, label := ui.NewSignal("0"), ui.NewSignal(string(api.FlagPick)), ui.NewSignal(string(api.ColorNone))
	ui.Dynamic(func() {
		source := model.State().Filter.Source
		if source != nil && source.Folder != nil {
			ui.Row().Style(style.Gap(5), style.Wrap(true)).Children(func() {
				ui.Checkbox(folderMode, "Target folder")
				if folderMode.Get() {
					ui.Checkbox(recursive, "Include subfolders")
					ui.Checkbox(narrow, "Use current filters")
				}
			})
		}
	})
	ui.Row().Style(style.Gap(5), style.Wrap(true)).Children(func() {
		text := func(v string) string { return v }
		ui.Row().Style(style.Gap(5)).Children(func() {
			ui.SelectNamed(rating, []string{"0", "1", "2", "3", "4", "5"}, text).Label("Batch rating")
			ui.Button("Set rating").Disabled(disabled).OnClick(func() {
				value, _ := strconv.Atoi(rating.Peek())
				start(batchPhotoAction(api.UpdatePhotosRequest{Rating: &value}), false)
			})
		})
		ui.Row().Style(style.Gap(5)).Children(func() {
			ui.SelectNamed(flag, []string{string(api.FlagNone), string(api.FlagPick), string(api.FlagReject)}, text).Label("Batch flag")
			ui.Button("Set flag").Disabled(disabled).OnClick(func() {
				value := api.Flag(flag.Peek())
				start(batchPhotoAction(api.UpdatePhotosRequest{Flag: &value}), false)
			})
		})
		ui.Row().Style(style.Gap(5)).Children(func() {
			ui.SelectNamed(label, []string{string(api.ColorNone), string(api.ColorRed), string(api.ColorYellow), string(api.ColorGreen), string(api.ColorBlue), string(api.ColorPurple)}, text).Label("Batch color label")
			ui.Button("Set label").Disabled(disabled).OnClick(func() {
				value := api.ColorLabel(label.Peek())
				start(batchPhotoAction(api.UpdatePhotosRequest{ColorLabel: &value}), false)
			})
		})
	})
	ui.Row().Style(style.Gap(5), style.Wrap(true)).Children(func() {
		ui.TextInput(tag).Placeholder("Tag name").Style(style.Width(130))
		unavailable := func() bool { return disabled() || strings.TrimSpace(tag.Get()) == "" }
		ui.Button("Add tag").Disabled(unavailable).OnClick(func() {
			start(batchPhotoAction(api.UpdatePhotosRequest{AddTags: []string{strings.TrimSpace(tag.Peek())}}), false)
		})
		ui.Button("Remove tag").Disabled(unavailable).OnClick(func() {
			start(batchPhotoAction(api.UpdatePhotosRequest{RemoveTags: []string{strings.TrimSpace(tag.Peek())}}), false)
		})
	})
	collections := detailsRead(model, func() detailsReadKey[bool] {
		return detailsReadKey[bool]{target: true, revision: model.State().Invalidation}
	}, func(ctx context.Context, _ bool) (api.ListCollectionsResult, error) {
		return model.API().ListCollections(ctx)
	})
	chosen := ui.NewSignal("")
	ui.Dynamic(func() {
		result := collections.Get()
		detailsReadStatus(collections)
		manual := make(map[string]api.Collection)
		options := []string{""}
		for _, c := range result.value.Collections {
			if c.Kind == api.CollectionKindManual {
				id := strconv.FormatInt(c.ID, 10)
				manual[id] = c
				options = append(options, id)
			}
		}
		if len(manual) == 0 {
			return
		}
		ui.Row().Style(style.Gap(5), style.Wrap(true)).Children(func() {
			ui.SelectNamed(chosen, options, func(id string) string {
				if c, ok := manual[id]; ok {
					return c.Name
				}
				return "Choose collection"
			}).Label("Batch collection")
			for _, item := range []struct{ label, action string }{{"Add to collection", api.CollectionActionAdd}, {"Remove from collection", api.CollectionActionRemove}} {
				ui.Button(item.label).Disabled(func() bool {
					_, ok := manual[chosen.Get()]
					return !ok || disabled()
				}).OnClick(func() {
					if c, ok := manual[chosen.Peek()]; ok {
						start(batchCollectionAction(c, item.action), item.action == api.CollectionActionRemove)
					}
				})
			}
		})
	})
}
