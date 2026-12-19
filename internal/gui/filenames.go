package gui

import (
	"context"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"log"
	"path/filepath"
	"strconv"

	"dvsplit/internal/app"
	"dvsplit/internal/media"
	y "github.com/archeopternix/goyui"
)

type namingControls struct {
	sequence, stamp, frame, index y.Value[bool]
	start                         y.Value[string]
	digits, format, width, prefix y.Value[int]
	preview                       *y.Region
}

func newNamingControls() namingControls {
	return namingControls{
		sequence: y.NewValue(true), stamp: y.NewValue(false), frame: y.NewValue(false), index: y.NewValue(false),
		start: y.NewValue("1"), digits: y.NewValue(2), format: y.NewValue(0), width: y.NewValue(5), prefix: y.NewValue(0),
	}
}

func (c namingControls) stampOnly() bool {
	return c.stamp.Get() && !c.sequence.Get() && !c.frame.Get()
}

func (c namingControls) selection() (app.Naming, error) {
	var n app.Naming
	if c.sequence.Get() {
		start, err := strconv.Atoi(c.start.Get())
		if err != nil || start < 0 || start > 999999999 {
			return n, fmt.Errorf("Enter a start number from 0 to 999999999.")
		}
		n.Start, n.Digits = start, c.digits.Get()+1
	}
	if c.stamp.Get() {
		n.Timestamp = []string{"yyyyMMdd_hhmmss", "yyyy-MM-dd_hh-mm-ss", "yyyy-MM-dd hhmmss", "hh-mm-ss-'00'", "hhmmss"}[c.format.Get()]
		n.ClipIndex = c.stampOnly() && c.index.Get()
	}
	if c.frame.Get() {
		n.FrameDigits = c.width.Get() + 1
		n.Prefix = []string{"", "F", "fr"}[c.prefix.Get()]
	}
	if n.Digits == 0 && n.Timestamp == "" && n.FrameDigits == 0 {
		return n, fmt.Errorf("At least one way of naming the files must be selected. Nothing was started.")
	}
	return n, nil
}

func (c namingControls) showError(err error) {
	if e := c.preview.Replace(warning(err.Error())); e != nil {
		log.Print(e)
	}
}

func (w *wizard) preview() y.Component {
	c := w.names
	n, err := c.selection()
	if err != nil {
		return y.Text("Select a naming option and enter a valid start value.").Muted()
	}
	names, err := n.Preview(w.plan)
	lines := []y.Component{y.Text("Preview").Bold()}
	for _, name := range names {
		lines = append(lines, y.Text(name).Monospace().MiddleEllipsis())
	}
	if err != nil {
		lines = append(lines, warning(err.Error()))
	} else if c.stampOnly() && !n.ClipIndex {
		lines = append(lines, y.Text("Timestamps can repeat. Add the clip index to keep names unique.").Muted())
	}
	return y.Column().Gap(4).Align(y.Stretch).Children(lines...)
}

func (w *wizard) naming() y.Component {
	c := &w.names
	c.preview = y.NewRegion(w.preview())
	if w.cancel != nil {
		return panel(y.Text("Naming").Size(19).Bold(), c.preview)
	}
	index := y.NewRegion(y.Checkbox("Add a three-digit clip index", c.index))
	index.SetVisible(c.stampOnly())
	refresh := func() {
		index.SetVisible(c.stampOnly())
		if err := c.preview.Replace(w.preview()); err != nil {
			log.Print(err)
		}
	}
	// Observe the bindings once per page and detach when navigating away.
	ctx, cancel := context.WithCancel(context.Background())
	w.dispose = cancel
	for _, v := range []y.Value[bool]{c.sequence, c.stamp, c.frame, c.index} {
		v.Subscribe(ctx, func(bool) { refresh() })
	}
	for _, v := range []y.Value[int]{c.digits, c.format, c.width, c.prefix} {
		v.Subscribe(ctx, func(int) { refresh() })
	}
	c.start.Subscribe(ctx, func(string) { refresh() })
	digits := []string{"1", "2", "3", "4", "5", "6", "7", "8", "9", "10"}
	formats := []string{"20240511_143207", "2024-05-11_14-32-07", "2024-05-11 143207", "14-32-07-00", "143207"}
	fixed := func(width int, child y.Component) y.Component {
		return y.Box(y.BoxStyle{Width: width, Align: y.Stretch}, child)
	}
	return panel(y.Text("Naming").Size(19).Bold(),
		row(fixed(240, y.Checkbox("Sequential number", c.sequence)), y.Text("Start"), fixed(124, y.TextField("Start").HideLabel().MaxLength(9).Bind(c.start)), y.Text("Digits"), fixed(100, y.Dropdown("Digits", digits, c.digits))),
		row(fixed(240, y.Checkbox("Recording timestamp", c.stamp)), y.Text("Format"), y.Expanded(y.Dropdown("Format", formats, c.format))),
		row(fixed(240, y.Checkbox("Start frame number", c.frame)), y.Text("Digits"), fixed(110, y.Dropdown("Digits", digits, c.width)), y.Text("Prefix"), fixed(110, y.Dropdown("Prefix", []string{"None", "F", "fr"}, c.prefix))),
		index, y.Separator(), c.preview)
}

func (w *wizard) filenames(message string) {
	if w.dispose != nil {
		w.dispose()
		w.dispose = nil
	}
	w.progress = y.NewRegion(w.timeline(0))
	items := []y.Component{w.naming()}
	if message != "" {
		items = append(items, warning(message))
	}
	f := w.plan.Format
	metadata := fmt.Sprintf("%s   •   %s   •   %d × %d   •   %.2f fps", f.Container, f.Codec, f.Width, f.Height, float64(f.FPSNum)/float64(f.FPSDen))
	items = append(items, panel(y.Text("Source and progress").Size(19).Bold(),
		row(y.Expanded(y.Text(filepath.Base(w.plan.Source)).MiddleEllipsis()), y.Text(metadata).Muted()), w.progress))
	actions := []y.Component{y.Button("Back").OnClick(func() { w.dispose(); w.dispose = nil; w.source("") }), spacer(),
		y.Button("Simulation").OnClick(func() { w.execute(true) }), y.Button("Split files").Primary().OnClick(func() { w.execute(false) })}
	if w.cancel != nil {
		actions = []y.Component{spacer(), y.BoundLabel(w.percent), y.Button("Cancel").OnClick(w.stop)}
	}
	w.show("Step 2 of 3    /    Filenames", y.Column().Padding(20).Gap(16).Align(y.Stretch).Children(items...), actions...)
}

func timecode(frame int64, f media.Format) string {
	seconds := frame * int64(f.FPSDen) / int64(f.FPSNum)
	return fmt.Sprintf("%02d:%02d:%02d", seconds/3600, seconds/60%60, seconds%60)
}

func (w *wizard) timeline(done int) y.Component {
	f, scenes := w.plan.Format, w.plan.Scenes
	done = min(done, len(scenes))
	var frame int64
	if done > 0 {
		frame = scenes[done-1].EndFrame
	}
	const width = 1200
	strip := image.NewRGBA(image.Rect(0, 0, width, 66))
	paint := func(x, y, right, bottom int, c color.RGBA) {
		draw.Draw(strip, image.Rect(x, y, right, bottom), image.NewUniform(c), image.Point{}, draw.Src)
	}
	dark := color.RGBA{16, 18, 22, 255}
	gold := color.RGBA{255, 182, 58, 255}
	pos := func(frame int64) int { return int(frame * (width - 1) / f.Frames) }
	paint(0, 0, width, 66, dark)
	paint(0, 13, width, 53, color.RGBA{57, 64, 76, 255})
	paint(0, 13, pos(frame), 53, color.RGBA{164, 105, 24, 255})
	for x := 6; x < width; x += 20 {
		for _, top := range []int{3, 56} {
			paint(x, top, x+11, top+7, color.RGBA{112, 119, 128, 255})
		}
	}
	for _, s := range scenes {
		x := pos(s.StartFrame)
		paint(x, 13, x+2, 53, dark)
		paint(x, 13, x+2, 23, gold)
	}
	x := pos(frame)
	paint(x-2, 0, x+3, 66, gold)
	for i := 0; i < 10; i++ {
		paint(x-10+i, i, x+11-i, i+1, gold)
	}
	return y.Column().Gap(10).Align(y.Stretch).Children(y.Image(strip, "Scene boundaries and verified progress", 2400, 72, 5),
		row(y.Text(timecode(frame, f)+"  /  "+timecode(f.Frames, f)).Monospace(), spacer(), y.Text(fmt.Sprintf("%d scenes     %d written     %d remaining", len(scenes), done, len(scenes)-done))))
}
