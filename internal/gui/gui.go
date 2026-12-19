package gui

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/png"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	"dvsplit/img"
	"dvsplit/internal/app"
	y "github.com/archeopternix/goyui"
)

const amber = 0xffb541

type wizard struct {
	desktop         *y.App
	icon            image.Image
	picker          *y.PathPicker
	plan            *app.SplitResult
	cancel, dispose context.CancelFunc
	done            chan struct{}
	names           namingControls
	progress        *y.Region
	percent         y.Value[string]
}

// Run opens the desktop wizard and waits for pending exports on shutdown.
func Run() error {
	icon, err := png.Decode(bytes.NewReader(img.Icon))
	if err != nil {
		return fmt.Errorf("decode icon: %w", err)
	}
	d := y.NewDesktop("dvsplit", 960, 800, 760, 580)
	if err := d.UseTheme(y.Fluent, true, amber); err != nil {
		return err
	}
	w := &wizard{desktop: d, icon: icon, names: newNamingControls()}
	path := y.NewValue("")
	w.picker = y.FilePicker(d, "Browse files…", path)
	defer w.picker.AcceptWindowDrops(w.accepting)()
	defer path.SubscribeForever(func(file string) {
		if file != "" && w.accepting() {
			path.Set("")
			w.read(file)
		}
	})()
	w.source("")
	if err := d.Post(context.Background(), func() {
		if err := installWindowHooks(w); err != nil {
			log.Print(err)
		}
	}); err != nil {
		return err
	}
	err = d.Run()
	if w.dispose != nil {
		w.dispose()
	}
	if w.cancel != nil {
		w.cancel()
		<-w.done
	}
	return err
}

func (w *wizard) accepting() bool { return w.plan == nil && w.cancel == nil }

func (w *wizard) browse() {
	if w.accepting() {
		if err := w.picker.Choose(); err != nil {
			w.source(err.Error())
		}
	}
}

func (w *wizard) stop() {
	if w.cancel != nil {
		w.cancel()
	}
}

func row(items ...y.Component) y.Component {
	return y.Row().Gap(14).Align(y.Center).Children(items...)
}

func spacer() y.Component { return y.Expanded(y.Text("")) }

func panel(items ...y.Component) y.Component {
	return y.Box(y.BoxStyle{Surface: y.Raised, Border: true, Radius: 12, PaddingX: 20, PaddingY: 16, Gap: 10, Align: y.Stretch}, items...)
}

func warning(message string) y.Component {
	var lines []y.Component
	line := ""
	for _, word := range strings.Fields(message) {
		if len(line)+len(word) > 74 && line != "" {
			lines = append(lines, y.Text(line).MiddleEllipsis())
			line = ""
		}
		line = strings.TrimSpace(line + " " + word)
	}
	lines = append(lines, y.Text(line).MiddleEllipsis())
	return y.Box(y.BoxStyle{Surface: y.AccentTint, Border: true, BorderColor: y.RGB(amber), Radius: 8, PaddingX: 14, PaddingY: 10}, lines...)
}

func (w *wizard) show(step string, body y.Component, actions ...y.Component) {
	var content []y.Component
	if step != "" {
		content = append(content, y.Box(y.BoxStyle{PaddingX: 24, PaddingY: 12, Horizontal: true, Align: y.Center, Gap: 12},
			y.Image(w.icon, "dvsplit", 38, 38, 8), y.Text("dvsplit").Bold().Size(21), spacer(), y.Text(step).Muted()), y.Separator())
		body = y.ScrollContent(body, false, nil)
	}
	bar := y.Box(y.BoxStyle{Surface: y.Raised, Horizontal: true, Align: y.Center, PaddingX: 24, PaddingY: 14, Gap: 12}, actions...)
	content = append(content, y.Expanded(body), y.Separator(), bar)
	if err := w.desktop.SetContent(y.Column().Align(y.Stretch).Children(content...)); err != nil {
		w.desktop.ShowError("Build wizard", err)
	}
}

func (w *wizard) source(message string) {
	w.plan = nil
	heading := "Drop a recording here"
	if w.cancel != nil {
		heading = "Reading container…"
	}
	title := y.Text(heading).Bold().Size(28)
	if !wholeWindowClick {
		title.OnActivate(w.browse)
	}
	center := func(c y.Component) y.Component { return row(spacer(), c, spacer()) }
	items := []y.Component{spacer(), center(y.Image(w.icon, "Split film strip", 128, 128, 24)), center(title)}
	if w.cancel == nil {
		items = append(items, center(y.Text("Click anywhere to browse").Size(17).Muted()))
	}
	if message != "" {
		items = append(items, warning(message))
	}
	items = append(items, center(y.Text("DV25 AVI   •   HDV transport stream  (M2T, MTS, M2TS, TS, MPG, MPEG)").Muted()), spacer())
	target := y.Box(y.BoxStyle{Dashed: true, Border: true, Radius: 18, Gap: 16, Align: y.Center, BorderColor: y.RGB(amber)}, items...)
	w.show("", y.Column().Padding(24).Align(y.Stretch).Children(y.Expanded(target)), spacer(), y.Button("Browse files…").Primary().Disabled(w.cancel != nil).OnClick(w.browse))
}

// Workers return a UI callback so all widget mutations stay on the event loop.
func (w *wizard) start(work func(context.Context) func()) {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	w.cancel, w.done = cancel, done
	go func() {
		defer close(done)
		finish := work(ctx)
		if err := w.desktop.Post(context.Background(), func() {
			cancel()
			w.cancel = nil
			finish()
		}); err != nil {
			cancel()
		}
	}()
}

func (w *wizard) read(file string) {
	w.start(func(ctx context.Context) func() {
		var result *app.SplitResult
		info, err := os.Stat(file)
		if err == nil {
			switch {
			case !info.Mode().IsRegular():
				err = fmt.Errorf("Choose a regular recording file.")
			case strings.Trim(filepath.Ext(file), ".") == "":
				err = fmt.Errorf("Missing file extension.")
			case info.Size() < 12:
				err = fmt.Errorf("The recording is empty or truncated.")
			default:
				result, err = app.Simulate(ctx, file, optionsFor(file))
			}
		}
		return func() {
			if err != nil {
				w.source(err.Error())
				return
			}
			w.plan = result
			w.filenames("")
		}
	})
	w.source("")
}

func (w *wizard) execute(sim bool) {
	if w.cancel != nil {
		return
	}
	n, err := w.names.selection()
	if err == nil {
		_, err = n.Preview(w.plan)
	}
	if err != nil {
		w.names.showError(err)
		return
	}
	settings := runSettings{source: w.plan.Source, output: w.plan.Output, naming: n, simulation: sim}
	w.percent = y.NewValue("Reading container…   0%")
	w.start(func(ctx context.Context) func() {
		started := time.Now()
		result, err := run(ctx, settings, func(p app.Progress) error {
			if p.Stage == "verified" {
				return w.desktop.Post(ctx, func() {
					w.percent.Set(fmt.Sprintf("%d%%", 100*p.Scene.Index/p.Total))
					if err := w.progress.Replace(w.timeline(p.Scene.Index)); err != nil {
						log.Print(err)
					}
				})
			}
			return ctx.Err()
		})
		elapsed := time.Since(started).Round(time.Millisecond)
		var size int64
		if err == nil && !sim {
			for _, s := range result.Scenes {
				info, e := os.Stat(s.OutputFile)
				if e != nil {
					err = fmt.Errorf("read output size: %w", e)
					break
				}
				size += info.Size()
			}
		}
		return func() {
			switch {
			case onlyCancellation(err):
				w.filenames("Cancelled. Verified files were kept.")
			case err != nil:
				w.filenames(err.Error())
			default:
				w.result(result, sim, size, elapsed)
			}
		}
	})
	w.filenames("")
}

func (w *wizard) result(r *app.SplitResult, sim bool, size int64, elapsed time.Duration) {
	title := fmt.Sprintf("%d clips written   •   %d bytes", len(r.Scenes), size)
	actions := []y.Component{spacer(), y.Button("Exit").Primary().OnClick(w.desktop.Close)}
	if sim {
		title = fmt.Sprintf("Simulation   •   %d clips planned   •   No media saved", len(r.Scenes))
		actions = []y.Component{y.Button("Back").Primary().OnClick(func() { w.filenames("") }), spacer()}
	}
	items := []y.Component{y.Text(title).Bold().Size(23), y.Text(fmt.Sprintf("Source length  %s      Run time  %s", timecode(r.Format.Frames, r.Format), elapsed)), y.Text(r.Output).Muted().MiddleEllipsis()}
	for _, issue := range r.PreflightIssues {
		items = append(items, warning(issue.Error()))
	}
	for _, s := range r.Scenes {
		items = append(items, row(y.Text(fmt.Sprintf("%03d", s.Index)).Muted(), y.Expanded(y.Text(filepath.Base(s.OutputFile)).MiddleEllipsis()), y.Text(s.Status).Muted()))
	}
	w.show("Step 3 of 3    /    Result", y.Column().Padding(24).Gap(12).Align(y.Stretch).Children(items...), actions...)
}
