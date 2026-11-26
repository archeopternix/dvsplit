package gui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	splitapp "dvsplit/internal/app"

	_ "github.com/gogpu/gg/gpu"
	"github.com/gogpu/gogpu"
	"github.com/gogpu/ui/app"
	"github.com/gogpu/ui/core/button"
	"github.com/gogpu/ui/core/dialog"
	"github.com/gogpu/ui/core/progress"
	"github.com/gogpu/ui/core/progressbar"
	"github.com/gogpu/ui/core/textfield"
	"github.com/gogpu/ui/desktop"
	"github.com/gogpu/ui/dnd"
	"github.com/gogpu/ui/event"
	"github.com/gogpu/ui/geometry"
	"github.com/gogpu/ui/plugin"
	"github.com/gogpu/ui/primitives"
	"github.com/gogpu/ui/state"
	"github.com/gogpu/ui/theme/material3"
	"github.com/gogpu/ui/widget"
	"golang.org/x/image/font/gofont/gomono"
)

const defaultPattern = "<name>_0000"

type window struct {
	gpu   *gogpu.App
	ui    *app.App
	theme *material3.Theme

	source      string
	sourceLabel *scrollLine
	output      state.Signal[string]
	pattern     state.Signal[string]
	example     state.Signal[string]
	status      *scrollLine
	outputField *textfield.Widget
	running     state.Signal[bool]
	fraction    state.Signal[float64]
	logPath     state.Signal[string]
	excerpt     [recentLines]state.Signal[string]
	spinner     *runSpinner

	run         *runUpdates
	runFrames   *gogpu.AnimationToken
	latest      runUpdate
	cancel      context.CancelFunc
	closePrompt *dialog.Widget
	cancelling  bool
	quitAfter   bool
	viewer      *logViewer
}

// Run opens the native desktop window and runs its event loop.
func Run() error {
	if err := plugin.NewDefaultPluginContext().Assets.LoadFont(monoFamily, gomono.TTF); err != nil {
		return fmt.Errorf("load log font: %w", err)
	}
	config := gogpu.DefaultConfig().
		WithTitle("dvsplit — Scene Splitter").
		WithSize(740, 540).
		WithMinSize(630, 535)
	if runtime.GOOS == "windows" && os.Getenv("GOGPU_GRAPHICS_API") == "" {
		config = config.WithGraphicsAPI(gogpu.GraphicsAPIVulkan)
	}
	gpu := gogpu.NewApp(config)
	theme := material3.New(widget.Hex(0x205D77))
	w := &window{
		gpu: gpu, theme: theme,
		sourceLabel: newScrollLine("No source selected"),
		output:      state.NewSignal(""),
		pattern:     state.NewSignal(defaultPattern),
		example:     state.NewSignal(""),
		status:      newScrollLine(""),
		running:     state.NewSignal(false),
		fraction:    state.NewSignal(0.0),
		logPath:     state.NewSignal(""),
	}
	w.ui = app.New(
		app.WithWindowProvider(gpu),
		app.WithPlatformProvider(gpu),
		app.WithEventSource(gpu.EventSource()),
		app.WithTheme(theme.AsTheme()),
	)
	w.ui.SetRoot(w.mainView())
	w.ui.Window().DndManager().RegisterTarget(w, geometry.NewRect(0, 0, 65536, 65536))
	var closeErr error
	gpu.OnSurfaceAvailable(func() {
		closeErr = installCloseHandler(gpu.PrimaryWindow(), w.requestClose)
		if closeErr != nil {
			gpu.Quit()
		}
	})
	gpu.OnUpdate(func(float64) { w.update() })
	gpu.OnResize(func(int, int) {
		if w.viewer != nil && w.viewer.follow {
			w.viewer.scheduleTail()
		}
	})
	err := desktop.Run(gpu, w.ui)
	if w.run != nil {
		w.cancel()
		<-w.run.finished
	}
	return errors.Join(closeErr, err)
}

func (w *window) mainView() widget.Widget {
	w.outputField = textfield.New(
		textfield.ValueSignal(w.output),
		textfield.Placeholder("Source directory"),
		textfield.A11yLabel("Output directory"),
		textfield.OnChange(func(string) { w.settingsChanged() }),
		textfield.DisabledFn(w.running.Get),
		textfield.PainterOpt(material3.TextFieldPainter{Theme: w.theme}),
	)
	pattern := textfield.New(
		textfield.ValueSignal(w.pattern),
		textfield.A11yLabel("Output filename format"),
		textfield.OnChange(func(string) { w.settingsChanged() }),
		textfield.DisabledFn(w.running.Get),
		textfield.PainterOpt(material3.TextFieldPainter{Theme: w.theme}),
	)
	browse := w.button("Browse…", button.Outlined, w.browseSource, button.DisabledSignal(w.running))
	folder := w.button("Browse…", button.Outlined, w.browseOutput, button.DisabledSignal(w.running))

	drop := primitives.HBox(
		primitives.Expanded(primitives.Box(
			primitives.Text("Drop a DV or HDV recording here").Bold().FontSize(17),
			w.sourceLabel.view(),
		).Gap(4)),
		browse,
	).Padding(14).Gap(12).CrossAlign(primitives.CrossAxisCenter).
		Rounded(8).Background(widget.Hex(0xEDF4F8)).BorderStyle(1, widget.Hex(0xCCDDE7))

	noStart := state.NewComputed(func() bool { return w.source == "" || w.running.Get() }, w.sourceLabel.value, w.running)
	noCancel := state.NewComputed(func() bool { return !w.running.Get() }, w.running)
	actions := primitives.HBox(
		w.button("Simulation", button.Outlined, func() { w.start(true) }, button.DisabledReadonlySignal(noStart)),
		w.button("Split files", button.Filled, func() { w.start(false) }, button.DisabledReadonlySignal(noStart)),
		w.button("Cancel", button.TextOnly, w.cancelRun, button.DisabledReadonlySignal(noCancel)),
	).Gap(10)

	spinner := progress.New(progress.Size(16), progress.Indeterminate(true))
	spinner.SetRepaintBoundary(false)
	w.spinner = &runSpinner{
		Widget: spinner,
		active: func() bool { return w.running.Get() && w.latest.total == 0 },
	}
	logArea := w.logPanel()
	w.closePrompt = dialog.New(
		dialog.Title("Cancel the run and close dvsplit?"),
		dialog.Actions(
			dialog.Action{Label: "Keep running", Default: true, Variant: dialog.VariantTextOnly},
			dialog.Action{Label: "Cancel and close", OnClick: func() {
				w.quitAfter = true
				w.cancelRun()
			}},
		),
	)

	return primitives.Box(
		drop,
		primitives.HBox(primitives.Text("Output").Bold(), primitives.Expanded(w.outputField), folder).
			Gap(10).CrossAlign(primitives.CrossAxisCenter),
		primitives.Text("Output filename format").Bold(),
		pattern,
		textLine(w.example, 13),
		actions,
		primitives.HBox(w.spinner, primitives.Expanded(w.status.view())).Gap(6).
			CrossAlign(primitives.CrossAxisCenter),
		progressbar.New(progressbar.ValueSignal(w.fraction), progressbar.Height(4)),
		primitives.Expanded(logArea),
	).Padding(16).Gap(8).Background(widget.Hex(0xFBFCFD))
}

func (w *window) button(label string, variant button.Variant, action func(), extra ...button.Option) *button.Widget {
	options := []button.Option{
		button.TextOpt(label),
		button.VariantOpt(variant),
		button.OnClick(action),
		button.PainterOpt(material3.ButtonPainter{Theme: w.theme}),
	}
	return button.New(append(options, extra...)...)
}

func textLine(value state.Signal[string], size float32) *primitives.BoxWidget {
	text := primitives.Text("").ContentSignal(value).FontSize(size)
	return primitives.HBox(primitives.Expanded(&clippedText{text})).Height(size + 7)
}

type clippedText struct{ *primitives.TextWidget }

func (t *clippedText) Draw(ctx widget.Context, canvas widget.Canvas) {
	canvas.PushClip(t.Bounds())
	t.TextWidget.Draw(ctx, canvas)
	canvas.PopClip()
}

type runSpinner struct {
	*progress.Widget
	active func() bool
}

func (s *runSpinner) Draw(ctx widget.Context, canvas widget.Canvas) {
	if s.active() {
		s.Widget.Draw(ctx, canvas)
	} else {
		canvas.DrawRect(s.Bounds(), widget.Hex(0xFBFCFD))
	}
}

func (w *window) browseSource() {
	paths, err := w.gpu.ShowOpenFileDialog(gogpu.FileDialogOptions{
		Title: "Choose a DV or HDV recording",
		Filters: []gogpu.FileTypeFilter{
			{Name: "DV and HDV recordings", Extensions: []string{"avi", "m2t", "ts", "mts", "m2ts", "mpg", "mpeg"}},
			{Name: "All files", Extensions: []string{"*"}},
		},
	})
	if err != nil {
		w.status.Set(err.Error())
		return
	}
	if len(paths) != 0 {
		w.selectSource(paths)
	}
}

func (w *window) browseOutput() {
	paths, err := w.gpu.ShowOpenFileDialog(gogpu.FileDialogOptions{
		Title: "Choose an output directory", Directory: true, InitialDirectory: w.output.Get(),
	})
	if err != nil {
		w.status.Set(err.Error())
		return
	}
	if len(paths) == 1 {
		w.outputField.SetText(paths[0])
		w.settingsChanged()
	}
}

func (w *window) selectSource(paths []string) {
	if len(paths) != 1 {
		w.status.Set("Select exactly one local recording.")
		return
	}
	path := paths[0]
	volume := filepath.VolumeName(path)
	extendedDrive := strings.HasPrefix(volume, `\\?\`) && len(volume) == 6 && volume[5] == ':'
	if !filepath.IsAbs(path) || (runtime.GOOS == "windows" && strings.HasPrefix(volume, `\\`) && !extendedDrive) {
		w.status.Set("Select a regular local file.")
		return
	}
	info, err := os.Stat(path)
	if err != nil {
		w.status.Set(fmt.Sprintf("Open source: %v", err))
		return
	}
	if !info.Mode().IsRegular() {
		w.status.Set("Select a regular local file.")
		return
	}
	w.source = path
	w.sourceLabel.Set(path)
	w.outputField.SetText(filepath.Dir(path))
	w.settingsChanged()
}

func (w *window) settingsChanged() {
	w.status.Set("")
	w.fraction.Set(0)
	w.latest.result = nil
	if w.source == "" {
		return
	}
	extension := ".avi"
	switch strings.ToLower(filepath.Ext(w.source)) {
	case ".m2t", ".ts", ".mts", ".m2ts", ".mpg", ".mpeg":
		extension = ".m2t"
	}
	name, err := splitapp.ExampleFilename(w.pattern.Get(), w.source, extension)
	if err != nil {
		w.example.Set(err.Error())
		return
	}
	w.example.Set("Example: " + name)
}

func (w *window) CanAccept(data dnd.DragData) bool {
	return data.Kind == dnd.KindFile && w.run == nil && w.viewer == nil
}
func (w *window) DragEnter(dnd.DragData) {}
func (w *window) DragLeave()             {}
func (w *window) DragOver(dnd.DragData, geometry.Point) dnd.DropEffect {
	return dnd.DropCopy
}

func (w *window) Drop(data dnd.DragData, _ geometry.Point) bool {
	if !w.CanAccept(data) {
		return false
	}
	files, ok := data.Payload.(dnd.FilePayload)
	if ok {
		w.selectSource(files.Paths)
	}
	return ok
}

func (w *window) start(simulation bool) {
	if w.run != nil || w.source == "" {
		return
	}
	output, pattern := w.output.Get(), w.pattern.Get()
	if strings.TrimSpace(output) == "" {
		w.status.Set("Enter an output directory.")
		return
	}
	absolute, err := filepath.Abs(output)
	if err != nil {
		w.status.Set(err.Error())
		return
	}
	w.settingsChanged()
	w.cancelling = false
	w.running.Set(true)
	w.logPath.Set("")
	for _, line := range w.excerpt {
		line.Set("")
	}
	w.status.Set("Scanning metadata…")
	w.spinner.SetNeedsRedraw(true)
	w.latest = runUpdate{}

	ctx, cancel := context.WithCancel(context.Background())
	w.cancel = cancel
	w.run = &runUpdates{finished: make(chan struct{})}
	w.runFrames = w.gpu.StartAnimation()
	go run(ctx, runSettings{w.source, absolute, pattern, simulation}, w.run)
}

func (w *window) update() {
	if w.run != nil {
		if latest, dirty := w.run.take(); dirty {
			w.latest = latest
			w.logPath.Set(latest.logPath)
			for i, line := range latest.recent {
				w.excerpt[i].Set(line)
			}
			if latest.total > 0 {
				w.spinner.SetNeedsRedraw(true)
				w.fraction.Set(float64(latest.completed) / float64(latest.total))
				if !w.cancelling {
					if latest.stage == "writing" {
						w.status.Set(fmt.Sprintf("Writing scene %d of %d · %d verified", latest.completed+1, latest.total, latest.completed))
					} else {
						w.status.Set(fmt.Sprintf("Verified %d of %d scenes", latest.completed, latest.total))
					}
				}
			}
			if latest.done {
				w.finishRun(latest)
			}
		}
	}
	if w.viewer != nil {
		w.viewer.update(w.latest.logRevision)
	}
}

func (w *window) finishRun(latest runUpdate) {
	w.cancel()
	w.cancel, w.run = nil, nil
	w.runFrames.Stop()
	w.runFrames = nil
	w.running.Set(false)
	w.spinner.SetNeedsRedraw(true)
	if w.closePrompt.IsOpen() {
		w.closePrompt.Close(w.ui.Window().Context())
	}
	switch {
	case latest.cancelled:
		w.status.Set(fmt.Sprintf("Cancelled · %d verified scenes", latest.completed))
	case latest.err != nil:
		w.status.Set(fmt.Sprintf("Run failed · %d verified · %s", latest.completed, latest.err))
	default:
		result := latest.result
		planned := 0
		for _, scene := range result.Scenes {
			if scene.OutputFile != "" {
				if planned == 0 {
					w.example.Set("First planned file: " + filepath.Base(scene.OutputFile))
				}
				planned++
			}
		}
		status := fmt.Sprintf("%d detected · %d planned", result.Detected, planned)
		if latest.total > 0 {
			status = fmt.Sprintf("%d detected · %d verified", result.Detected, latest.completed)
		}
		if len(result.PreflightIssues) > 0 {
			status += fmt.Sprintf(" · %d preflight issues in the log", len(result.PreflightIssues))
		}
		if len(result.Warnings) > 0 {
			status += fmt.Sprintf(" · %d warnings in the log", len(result.Warnings))
		}
		w.status.Set(status)
	}
	if w.quitAfter {
		w.quitAfter = false
		if latest.err == nil || latest.cancelled {
			w.gpu.Quit()
		}
	}
}

func (w *window) cancelRun() {
	if w.cancel != nil {
		w.cancelling = true
		w.cancel()
		w.status.Set("Cancelling…")
	}
}

func (w *window) requestClose() bool {
	if w.run == nil {
		return true
	}
	if !w.quitAfter {
		w.closePrompt.Show(w.ui.Window().Context())
		w.gpu.RequestRedraw()
	}
	return false
}

type clickableLog struct {
	*primitives.BoxWidget
	open func()
}

func (p *clickableLog) Event(ctx widget.Context, e event.Event) bool {
	if p.BoxWidget.Event(ctx, e) {
		return true
	}
	if mouse, ok := e.(*event.MouseEvent); ok && mouse.MouseType == event.MouseRelease &&
		mouse.Button == event.ButtonLeft && p.Bounds().Contains(mouse.Position) {
		p.open()
		return true
	}
	return false
}
