package gui

import (
	"bytes"
	"errors"
	"io"
	"os"
	"strings"
	"unicode/utf8"

	"github.com/gogpu/gogpu"
	"github.com/gogpu/ui/core/button"
	"github.com/gogpu/ui/core/scrollview"
	"github.com/gogpu/ui/event"
	"github.com/gogpu/ui/geometry"
	"github.com/gogpu/ui/primitives"
	"github.com/gogpu/ui/state"
	"github.com/gogpu/ui/widget"
)

const (
	logPageBytes = 32 << 10
	monoFamily   = "Go Mono"
	logRowHeight = 18
)

func (w *window) logPanel() widget.Widget {
	rows := make([]widget.Widget, 0, recentLines)
	for i := range w.excerpt {
		w.excerpt[i] = state.NewSignal("")
		text := primitives.Text("").ContentSignal(w.excerpt[i]).FontFamily(monoFamily).FontSize(12)
		rows = append(rows, primitives.HBox(primitives.Expanded(&clippedText{text})).Height(16))
	}
	w.excerpt[0].Set("No runs yet")
	noLog := state.NewComputed(func() bool { return w.logPath.Get() == "" }, w.logPath)
	panel := primitives.Box(
		primitives.HBox(
			primitives.Expanded(primitives.Text("Processing log").Bold()),
			w.button("Open full log", button.TextOnly, w.openLog, button.DisabledReadonlySignal(noLog), button.SizeOpt(button.Small)),
		).CrossAlign(primitives.CrossAxisCenter),
		textLine(w.logPath, 12),
		primitives.Box(rows...),
	).Padding(8).Gap(2).BorderStyle(1, widget.Hex(0xD9E1E7)).Rounded(8)
	return &clickableLog{BoxWidget: panel, open: w.openLog}
}

type logViewer struct {
	window      *window
	path        string
	root        widget.Widget
	text        *logText
	scroll      *scrollview.Widget
	x, y        state.Signal[float32]
	previousOff state.Signal[bool]
	nextOff     state.Signal[bool]
	message     state.Signal[string]
	page        logPage
	follow      bool
	revision    uint64
	tail        *gogpu.AnimationToken
}

func (w *window) openLog() {
	path := w.logPath.Get()
	if path == "" || w.viewer != nil {
		return
	}
	v := &logViewer{
		window: w, path: path, text: newLogText(),
		x: state.NewSignal(float32(0)), y: state.NewSignal(float32(0)),
		previousOff: state.NewSignal(true), nextOff: state.NewSignal(true), message: state.NewSignal(""),
		follow: true, revision: w.latest.logRevision,
	}
	v.scroll = scrollview.New(v.text,
		scrollview.DirectionOpt(scrollview.Both),
		scrollview.ScrollXSignal(v.x), scrollview.ScrollYSignal(v.y),
		scrollview.OnScroll(func(_, y float32) {
			v.follow = v.nextOff.Get() && y >= v.maxY()-1
			if !v.follow {
				v.stopTail()
			}
		}),
	)
	v.root = primitives.Box(
		primitives.HBox(
			primitives.Expanded(primitives.Text("Processing log").FontSize(19).Bold()),
			w.button("Copy log", button.Outlined, v.copy),
			w.button("Close", button.Filled, w.closeLog),
		).Gap(8).CrossAlign(primitives.CrossAxisCenter),
		newScrollLine(path).view(),
		primitives.Expanded(v.scroll),
		primitives.HBox(
			w.button("Earlier", button.Outlined, func() { v.load(v.page.start, true) }, button.DisabledSignal(v.previousOff)),
			w.button("Later", button.Outlined, func() { v.load(v.page.end, false) }, button.DisabledSignal(v.nextOff)),
			w.button("Follow latest", button.TextOnly, func() { v.follow = true; v.load(-1, true) }),
			primitives.Expanded(textLine(v.message, 12)),
		).Gap(8).CrossAlign(primitives.CrossAxisCenter),
	).Padding(18).Gap(8).Background(widget.Hex(0xFBFCFD))
	w.viewer = v
	w.ui.Window().Context().OverlayManager().PushOverlay(v.root, w.closeLog)
	v.load(-1, true)
}

func (w *window) closeLog() {
	v := w.viewer
	if v != nil {
		v.stopTail()
		w.viewer = nil
		w.ui.Window().Context().OverlayManager().RemoveOverlay(v.root)
	}
}

func (v *logViewer) load(edge int64, backwards bool) {
	if edge >= 0 {
		v.follow = false
		v.stopTail()
	}
	page, err := readLogPage(v.path, edge, backwards)
	if err != nil {
		v.page = logPage{}
		v.text.set(nil)
		v.previousOff.Set(true)
		v.nextOff.Set(true)
		v.message.Set("Cannot read log: " + err.Error())
	} else {
		v.page = page
		v.text.set(page.lines)
		v.previousOff.Set(page.start == 0)
		v.nextOff.Set(page.end == page.size)
		v.message.Set("")
	}
	if v.follow {
		v.scheduleTail()
	} else {
		v.y.Set(0)
		v.x.Set(0)
	}
	v.window.ui.Window().Context().Invalidate()
}

func (v *logViewer) update(revision uint64) {
	if v.revision != revision {
		v.revision = revision
		if v.follow {
			v.load(-1, true)
		} else {
			v.nextOff.Set(false)
		}
	}
	if v.tail != nil && v.scroll.Bounds().Height() > 0 {
		v.y.Set(v.maxY())
		v.x.Set(min(v.x.Get(), max(0, v.text.size.Width-v.scroll.Bounds().Width())))
		v.stopTail()
	}
}

func (v *logViewer) maxY() float32 {
	return max(0, v.text.size.Height-v.scroll.Bounds().Height())
}

func (v *logViewer) scheduleTail() {
	if v.tail == nil {
		v.tail = v.window.gpu.StartAnimation()
	}
}

func (v *logViewer) stopTail() {
	if v.tail != nil {
		v.tail.Stop()
		v.tail = nil
	}
}

func (v *logViewer) copy() {
	data, err := os.ReadFile(v.path)
	if err == nil {
		err = v.window.gpu.ClipboardWrite(string(data))
	}
	if err != nil {
		v.message.Set("Cannot copy log: " + err.Error())
		return
	}
	v.message.Set("Log copied")
}

type logPage struct {
	start, end, size int64
	lines            []string
}

// Page around a byte offset so navigation and live tailing use bounded reads.
// Align page edges to newlines where possible and to UTF-8 otherwise.
func readLogPage(path string, edge int64, backwards bool) (logPage, error) {
	f, err := os.Open(path)
	if err != nil {
		return logPage{}, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return logPage{}, err
	}
	size := info.Size()
	if edge < 0 {
		edge = size
	}
	edge = min(edge, size)
	start, end := edge, min(edge+logPageBytes, size)
	if backwards {
		start, end = max(0, edge-logPageBytes), edge
	}
	data := make([]byte, end-start)
	n, err := f.ReadAt(data, start)
	if err != nil && !errors.Is(err, io.EOF) {
		return logPage{}, err
	}
	data = data[:n]
	end = start + int64(n)
	if backwards && start > 0 {
		first := 0
		if nl := bytes.IndexByte(data, '\n'); nl >= 0 && nl+1 < len(data) {
			first = nl + 1
		}
		for first < len(data) && !utf8.RuneStart(data[first]) {
			first++
		}
		data, start = data[first:], start+int64(first)
	} else if !backwards && end < size {
		last := len(data)
		if nl := bytes.LastIndexByte(data, '\n'); nl >= 0 {
			last = nl + 1
		} else if last > 0 {
			startOfRune := last - 1
			for startOfRune > 0 && !utf8.RuneStart(data[startOfRune]) {
				startOfRune--
			}
			if !utf8.FullRune(data[startOfRune:]) {
				last = startOfRune
			}
		}
		data, end = data[:last], start+int64(last)
	}
	var lines []string
	if len(data) != 0 {
		lines = strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
	}
	return logPage{start: start, end: end, size: size, lines: lines}, nil
}

// A page is painted by one widget so large logs do not produce a widget per line.
type logText struct {
	widget.WidgetBase
	lines []string
	size  geometry.Size
}

func newLogText() *logText {
	t := &logText{}
	t.SetVisible(true)
	t.SetEnabled(true)
	return t
}

func (t *logText) set(lines []string) {
	t.lines = lines
	columns := 0
	for _, line := range lines {
		columns = max(columns, utf8.RuneCountInString(line))
	}
	t.size = geometry.Sz(float32(columns)*7.3+12, float32(len(lines))*logRowHeight)
	t.MarkNeedsLayout()
	t.SetNeedsRedraw(true)
}

func (t *logText) Layout(_ widget.Context, c geometry.Constraints) geometry.Size {
	return c.Constrain(t.size)
}

func (t *logText) Draw(_ widget.Context, canvas widget.Canvas) {
	bounds := t.Bounds()
	style := widget.TextStyle{FontFamily: monoFamily, FontSize: 12, Color: widget.Hex(0x203344)}
	styled, hasFont := canvas.(widget.StyledTextDrawer)
	for i, line := range t.lines {
		row := geometry.NewRect(bounds.Min.X+6, bounds.Min.Y+float32(i)*logRowHeight, bounds.Width(), logRowHeight)
		if hasFont {
			styled.DrawStyledText(line, row, style)
		} else {
			canvas.DrawText(line, row, style.FontSize, style.Color, false, style.Align)
		}
	}
}

func (*logText) Event(widget.Context, event.Event) bool { return false }
func (*logText) Children() []widget.Widget              { return nil }

type scrollLine struct {
	value state.Signal[string]
	x     state.Signal[float32]
	text  *logText
}

func newScrollLine(value string) *scrollLine {
	line := &scrollLine{
		value: state.NewSignal(""), x: state.NewSignal(float32(0)), text: newLogText(),
	}
	line.Set(value)
	return line
}

func (l *scrollLine) Set(value string) {
	if value == l.value.Get() {
		return
	}
	text := strings.ReplaceAll(value, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\n", " · ")
	l.text.set([]string{text})
	l.x.Set(0)
	l.value.Set(value)
}

func (l *scrollLine) view() widget.Widget {
	return primitives.Box(scrollview.New(l.text,
		scrollview.DirectionOpt(scrollview.Horizontal),
		scrollview.ScrollXSignal(l.x),
	)).Height(24)
}
