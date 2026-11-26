package gui

import (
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
	"github.com/gogpu/ui/core/textfield"
	"github.com/gogpu/ui/desktop"
	"github.com/gogpu/ui/dnd"
	"github.com/gogpu/ui/geometry"
	"github.com/gogpu/ui/primitives"
	"github.com/gogpu/ui/state"
	"github.com/gogpu/ui/theme/material3"
	"github.com/gogpu/ui/widget"
)

const defaultPattern = "<name>_0000"

type window struct {
	gpu   *gogpu.App
	ui    *app.App
	theme *material3.Theme

	source      string
	sourceLabel state.Signal[string]
	output      state.Signal[string]
	pattern     state.Signal[string]
	example     state.Signal[string]
	status      state.Signal[string]
	outputField *textfield.Widget
}

// Run opens the native desktop window and runs its event loop.
func Run() error {
	config := gogpu.DefaultConfig().
		WithTitle("dvsplit — Scene Splitter").
		WithSize(740, 520).
		WithMinSize(630, 490)
	if runtime.GOOS == "windows" && os.Getenv("GOGPU_GRAPHICS_API") == "" {
		config = config.WithGraphicsAPI(gogpu.GraphicsAPIVulkan)
	}
	gpu := gogpu.NewApp(config)
	theme := material3.New(widget.Hex(0x205D77))
	w := &window{
		gpu: gpu, theme: theme,
		sourceLabel: state.NewSignal("No source selected"),
		output:      state.NewSignal(""),
		pattern:     state.NewSignal(defaultPattern),
		example:     state.NewSignal(""),
		status:      state.NewSignal(""),
	}
	w.ui = app.New(
		app.WithWindowProvider(gpu),
		app.WithPlatformProvider(gpu),
		app.WithEventSource(gpu.EventSource()),
		app.WithTheme(theme.AsTheme()),
	)
	w.ui.SetRoot(w.mainView())
	w.ui.Window().DndManager().RegisterTarget(w, geometry.NewRect(0, 0, 65536, 65536))
	return desktop.Run(gpu, w.ui)
}

func (w *window) mainView() widget.Widget {
	w.outputField = textfield.New(
		textfield.ValueSignal(w.output),
		textfield.Placeholder("Source directory"),
		textfield.A11yLabel("Output directory"),
		textfield.OnChange(func(string) { w.settingsChanged() }),
		textfield.PainterOpt(material3.TextFieldPainter{Theme: w.theme}),
	)
	pattern := textfield.New(
		textfield.ValueSignal(w.pattern),
		textfield.A11yLabel("Output filename format"),
		textfield.OnChange(func(string) { w.settingsChanged() }),
		textfield.PainterOpt(material3.TextFieldPainter{Theme: w.theme}),
	)
	browse := w.button("Browse…", button.Outlined, w.browseSource)
	folder := w.button("Browse…", button.Outlined, w.browseOutput)

	drop := primitives.HBox(
		primitives.Expanded(primitives.Box(
			primitives.Text("Drop a DV or HDV recording here").Bold().FontSize(17),
			textLine(w.sourceLabel, 13),
		).Gap(4)),
		browse,
	).Padding(14).Gap(12).CrossAlign(primitives.CrossAxisCenter).
		Rounded(8).Background(widget.Hex(0xEDF4F8)).BorderStyle(1, widget.Hex(0xCCDDE7))

	actions := primitives.HBox(
		w.button("Simulation", button.Outlined, nil, button.Disabled(true)),
		w.button("Split files", button.Filled, nil, button.Disabled(true)),
		w.button("Cancel", button.TextOnly, nil, button.Disabled(true)),
	).Gap(10)

	logArea := primitives.Box(
		primitives.Text("Processing log").Bold(),
		primitives.Text("No runs yet").FontSize(13),
	).Padding(12).Gap(6).BorderStyle(1, widget.Hex(0xD9E1E7)).Rounded(8)

	return primitives.Box(
		drop,
		primitives.HBox(primitives.Text("Output").Bold(), primitives.Expanded(w.outputField), folder).
			Gap(10).CrossAlign(primitives.CrossAxisCenter),
		primitives.Text("Output filename format").Bold(),
		pattern,
		textLine(w.example, 13),
		actions,
		textLine(w.status, 14),
		primitives.Expanded(logArea),
	).Padding(20).Gap(9).Background(widget.Hex(0xFBFCFD))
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
	return primitives.HBox(primitives.Expanded(text)).Height(size + 7)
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
	info, err := os.Stat(path)
	if err != nil {
		w.status.Set(fmt.Sprintf("Open source: %v", err))
		return
	}
	if !filepath.IsAbs(path) || !info.Mode().IsRegular() ||
		(runtime.GOOS == "windows" && strings.HasPrefix(filepath.VolumeName(path), `\\`)) {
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

func (w *window) CanAccept(data dnd.DragData) bool { return data.Kind == dnd.KindFile }
func (w *window) DragEnter(dnd.DragData)           {}
func (w *window) DragLeave()                       {}
func (w *window) DragOver(dnd.DragData, geometry.Point) dnd.DropEffect {
	return dnd.DropCopy
}

func (w *window) Drop(data dnd.DragData, _ geometry.Point) bool {
	files, ok := data.Payload.(dnd.FilePayload)
	if ok {
		w.selectSource(files.Paths)
	}
	return ok
}
