package main

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/widget"

	"github.com/jmurray2011/testease/internal/livebrowser"
	"github.com/jmurray2011/testease/internal/readout"
	"github.com/jmurray2011/testease/internal/record"
)

// liveEvery is how often a live pane looks at the record again. A step's
// output reaches its file as the probe prints it, so this is the whole delay
// between the target saying something and the screen showing it.
const liveEvery = time.Second

// liveLimit is how much of the end of a running step's output is on screen.
// The pane follows what is happening now; the whole file is in the record.
const liveLimit = 128 << 10

// liveView follows the step a run is in the middle of: its output as it is
// written, and which step it is. It reads the record and nothing else.
type liveView struct {
	mu      sync.Mutex
	dir     string
	stopped bool
	ticking bool
	// onUI runs a look on the app's goroutine; tests run it inline.
	onUI func(func())

	heading   *widget.Label
	picker    *widget.Select
	stdout    *widget.TextGrid
	stderr    *widget.TextGrid
	outScroll *container.Scroll
	errScroll *container.Scroll
	tabs      *container.AppTabs
	content   fyne.CanvasObject

	steps []readout.LiveStep
	// chosen is the step the person picked, by name; "" follows whichever
	// step started last.
	chosen          string
	shownOut        string
	shownErr        string
	lastOut, lastEr fileMark

	// The browser tab: the newest frame a drive step's page saved.
	frame     *canvas.Image
	frameNote *widget.Label
	lastFrame fileMark
	frameStep string
	// last is the step shown most recently, kept on screen after it ends so
	// its final lines stay readable between steps.
	last *readout.LiveStep
}

// fileMark is enough of a file's state to tell that it changed.
type fileMark struct {
	path string
	size int64
	mod  time.Time
}

func newLiveView() *liveView {
	v := &liveView{onUI: fyne.Do}
	v.heading = widget.NewLabel("Waiting for the run to start a step…")
	v.heading.Truncation = fyne.TextTruncateEllipsis
	v.picker = widget.NewSelect(nil, func(name string) {
		v.mu.Lock()
		if len(v.steps) > 0 && name == v.steps[0].Name() {
			name = "" // the newest step: keep following
		}
		v.chosen = name
		v.mu.Unlock()
		v.update()
	})
	v.picker.Hide()
	v.stdout = widget.NewTextGrid()
	v.stdout.Scroll = fyne.ScrollNone
	v.stderr = widget.NewTextGrid()
	v.stderr.Scroll = fyne.ScrollNone
	v.outScroll = container.NewScroll(container.NewPadded(v.stdout))
	v.errScroll = container.NewScroll(container.NewPadded(v.stderr))
	v.tabs = container.NewAppTabs(
		container.NewTabItem("stdout", v.outScroll),
		container.NewTabItem("stderr", v.errScroll),
		container.NewTabItem("Browser", v.browserPane()),
	)
	v.content = container.NewBorder(
		container.NewBorder(nil, nil, nil, v.picker, v.heading), nil, nil, nil, v.tabs,
	)
	return v
}

// watch starts following the record at dir. It is safe to call again with
// the same dir.
func (v *liveView) watch(dir string) {
	v.mu.Lock()
	if v.dir == dir && !v.stopped {
		v.mu.Unlock()
		return
	}
	v.dir, v.stopped, v.ticking = dir, false, true
	v.mu.Unlock()
	v.update()
	go func() {
		t := time.NewTicker(liveEvery)
		defer t.Stop()
		for range t.C {
			v.mu.Lock()
			stop := v.stopped
			v.mu.Unlock()
			if stop {
				break
			}
			v.onUI(v.update)
			// A record whose writer has let go will not change again: one
			// last look has shown its end.
			if held, err := record.WriterLocked(dir); err == nil && !held {
				break
			}
		}
		v.mu.Lock()
		v.ticking = false
		v.mu.Unlock()
	}()
}

// stop ends the following, for a screen the person has left.
func (v *liveView) stop() {
	v.mu.Lock()
	v.stopped = true
	v.mu.Unlock()
}

// update looks at the record again and shows what changed. It runs on the UI
// goroutine.
func (v *liveView) update() {
	v.mu.Lock()
	dir := v.dir
	v.mu.Unlock()
	if dir == "" {
		return
	}
	steps := readout.RunningSteps(dir)
	v.mu.Lock()
	v.steps = steps
	chosen := v.chosen
	v.mu.Unlock()

	names := make([]string, len(steps))
	for i, s := range steps {
		names[i] = s.Name()
	}
	if len(steps) > 1 {
		v.picker.Options = names
		v.picker.Show()
	} else {
		v.picker.Hide()
	}

	var cur *readout.LiveStep
	for i := range steps {
		if chosen == "" || steps[i].Name() == chosen {
			cur = &steps[i]
			break
		}
	}
	if cur == nil && len(steps) > 0 {
		cur = &steps[0]
	}
	if len(steps) > 1 && cur != nil && v.picker.Selected != cur.Name() {
		v.picker.SetSelected(cur.Name())
	}

	running := cur != nil
	if cur == nil {
		cur = v.last
	} else {
		c := *cur
		v.last = &c
	}
	if cur == nil {
		if held, err := record.WriterLocked(dir); err == nil && !held {
			v.heading.SetText("The run is not running a step now.")
		}
		return
	}

	head := cur.Name()
	if cur.Host != "" {
		head += " · on " + cur.Host
	}
	if running {
		head = "Now: " + head + " · " + time.Since(cur.Started).Round(time.Second).String()
	} else {
		head = "Last: " + head + " · finished"
	}
	v.heading.SetText(head)

	v.follow(cur.Out, &v.lastOut, &v.shownOut, v.stdout, v.outScroll)
	v.follow(cur.Err, &v.lastEr, &v.shownErr, v.stderr, v.errScroll)
	v.showFrame(*cur, running)
}

// follow shows the end of one output file if it changed since the last look,
// and keeps the view at the bottom if that is where the person left it.
func (v *liveView) follow(path string, mark *fileMark, shown *string, grid *widget.TextGrid, scroll *container.Scroll) {
	var now fileMark
	now.path = path
	if path != "" {
		if info, err := os.Stat(path); err == nil {
			now.size, now.mod = info.Size(), info.ModTime()
		}
	}
	if now == *mark {
		return
	}
	*mark = now
	var text string
	switch {
	case path == "":
		text = "(nothing written yet)"
	case now.size == 0:
		text = "(nothing written yet)"
	default:
		text = readout.ReadTail(path, liveLimit)
	}
	if text == *shown {
		return
	}
	atBottom := scroll.Offset.Y >= scroll.Content.MinSize().Height-scroll.Size().Height-8
	*shown = text
	grid.SetText(text)
	if atBottom {
		scroll.ScrollToBottom()
	}
}

// liveScreen is a running record's live pane on a screen of its own, for a
// run this app did not start: one from a terminal, a batch or a campaign.
type liveScreen struct {
	live    *liveView
	content fyne.CanvasObject
}

func newLiveScreen(dir, backLabel string, back func()) *liveScreen {
	v := &liveScreen{live: newLiveView()}
	top := backHeader(backLabel, back, filepath.Base(dir)+" · live", container.NewCenter(newPill(readout.StatusRunning, pillActive)), openFolderButton(dir))
	v.content = container.NewBorder(
		container.NewVBox(container.NewPadded(top), widget.NewSeparator()),
		container.NewVBox(widget.NewSeparator(), note("This reads the record as the run writes it, so it works for runs started anywhere that write to this folder. To stop the run, stop it where it was started.")),
		nil, nil, container.NewPadded(v.live.content),
	)
	v.live.watch(dir)
	return v
}

// noFrames is what the browser tab says when a step has no frames to show.
const noFrames = "No browser frames for this step. A Playwright step shows its page here about once a second " +
	"when live browser is on. Runs started from this app have it on; from a terminal, use " +
	"testease run --live-browser. Frames are not saved in the record."

func (v *liveView) browserPane() fyne.CanvasObject {
	v.frame = canvas.NewImageFromResource(nil)
	v.frame.FillMode = canvas.ImageFillContain
	v.frame.ScaleMode = canvas.ImageScaleSmooth
	v.frameNote = widget.NewLabel(noFrames)
	v.frameNote.Wrapping = fyne.TextWrapWord
	v.frameNote.Importance = widget.LowImportance
	return container.NewBorder(nil, v.frameNote, nil, nil, v.frame)
}

// showFrame shows the newest frame the step's browser saved, if it changed.
func (v *liveView) showFrame(s readout.LiveStep, running bool) {
	if v.frameStep != s.Name() {
		// Another step: the last one's picture is not this one's.
		v.frameStep, v.lastFrame = s.Name(), fileMark{}
		v.frame.Resource = nil
		v.frame.Refresh()
	}
	f, ok := livebrowser.Frame{}, false
	if running {
		for _, runs := range readout.RunsDirsOf(s.Dir) {
			if f, ok = livebrowser.Find(runs, s.Dir, s.Seq); ok {
				break
			}
		}
	}
	if !ok {
		if v.lastFrame.path != "" && !running {
			// The step ended and its workspace went with its frames: the
			// last one stays, said to be the last.
			v.frameNote.SetText("The step has finished. This is its last frame. Frames are not saved in the record.")
			return
		}
		if v.lastFrame.path == "" {
			v.frameNote.SetText(noFrames)
		}
		return
	}
	mark := fileMark{path: f.Path, mod: f.At}
	note := "Page: " + readout.OrDash(f.URL) + " · " + time.Since(f.At).Round(time.Second).String() + " ago"
	v.frameNote.SetText(note)
	if mark == v.lastFrame {
		return
	}
	body, err := os.ReadFile(f.Path)
	if err != nil || len(body) == 0 {
		return
	}
	v.lastFrame = mark
	v.frame.Resource = fyne.NewStaticResource(fmt.Sprintf("frame-%d.jpg", f.At.UnixNano()), body)
	v.frame.Refresh()
}
