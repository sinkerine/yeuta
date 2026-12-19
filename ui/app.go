// Package ui mounts Yeuta's platform-independent mygo app.
package ui

import (
	"context"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/sinkerine/yeuta/client"
	"github.com/sinkerine/yeuta/ui/library"
)

func Run(c *client.Client, drops *library.FileDrops) error {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	mygo.App.WhenReady(func() {
		model := library.NewModel(ctx, c, mygo.RunOnMain)
		mygo.NewWindow(mygo.WindowOptions{Title: "Yeuta", Width: 1120, Height: 720, Content: ui.View(shellWithFileDrops(model, drops))})
		go func() {
			events := c.WatchEvents(ctx)
			defer events.Close()
			for range events.Ready() {
				update := events.Take()
				mygo.RunOnMain(func() {
					if ctx.Err() == nil {
						model.HandleEvents(update)
					}
				})
			}
		}()
	})
	return mygo.App.Run()
}

func Shell(model *library.Model) func() { return shellWithFileDrops(model, &library.FileDrops{}) }

func shellWithFileDrops(model *library.Model, drops *library.FileDrops) func() {
	return func() {
		navigation := library.NewDetailsNavigation()
		gridOptions := library.Culling(model)
		gridOptions.FileDrops = drops
		size := ui.Current().Size()
		sidebarWidth := func() float32 {
			if size.Get().Width < 940 {
				return 152
			}
			return 184
		}
		detailsWidth := func() float32 {
			if size.Get().Width < 940 {
				return 158
			}
			return 234
		}
		sidebarPadding := func() float32 {
			if size.Get().Width < 940 {
				return 9
			}
			return 18
		}
		surface := style.Background(style.Palette.Surface)
		shell := ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill), style.Background(style.Palette.Background))
		drops.Register(shell, library.UploadTarget{Refusal: "Drop files on the photo grid or a manual collection to upload them."})
		shell.Children(func() {
			ui.Row().Style(surface, style.Padding(14, 20), style.Align(style.Center), style.Gap(20)).Children(func() {
				ui.Text("Yeuta").Style(style.FontSize(21), style.FontWeight(style.Bold), style.Grow(1))
				ui.Text(func() string {
					switch model.State().Connection {
					case client.Connected:
						return "Connected"
					case client.Reconnecting:
						return "Reconnecting"
					default:
						return "Connecting to server…"
					}
				}).Style(style.TextColor(style.Palette.TextMuted))
			})
			ui.Text(func() string {
				if model.State().Connection == client.Reconnecting {
					return "Cannot reach the server. Check that yeutad is running and that the address is correct."
				}
				return ""
			}).Style(style.Padding(8, 20)).Hidden(func() bool { return model.State().Connection != client.Reconnecting })
			ui.Row().Style(style.Grow(1), style.Gap(1)).Children(func() {
				ui.Column().Style(surface, style.Width(sidebarWidth), style.Height(style.Fill), style.Padding(sidebarPadding)).Children(func() {
					library.SidebarWithNavigation(model, navigation, drops)
				})
				ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Height(style.Fill)).Children(func() {
					ui.Row().Style(surface, style.Padding(8, 12)).Children(func() { library.FilterBar(model) })
					ui.Column().Style(style.Grow(1), style.MinHeight(0), style.Padding(10, 12), style.Gap(5)).Children(func() {
						library.Batch(model)
						library.Upload(model, drops)
						library.GridWithOptions(model, gridOptions)
					})
				})
				ui.Column().Style(surface, style.Width(detailsWidth), style.Height(style.Fill), style.Padding(sidebarPadding), style.Gap(8)).Children(func() { library.DetailsWithNavigation(model, navigation) })
			})
		})
	}
}
