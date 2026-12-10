package readout

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/jmurray2011/testease/internal/record"
)

// LiveStep is a step whose record says it started and does not yet say how it
// ended: the step a run is in the middle of.
type LiveStep struct {
	// Cell is the matrix cell the step belongs to, or "" for a run without
	// cells.
	Cell string
	// Dir is the record the step writes to: the run's, or its cell's.
	Dir     string
	Seq     int
	Label   string
	Host    string
	Started time.Time
	// Out and Err are the step's output files, once the runner has made them.
	Out, Err string
}

// Name is the step as the pane's picker shows it.
func (s LiveStep) Name() string {
	n := fmt.Sprintf("%d · %s", s.Seq, s.Label)
	if s.Cell != "" {
		n = s.Cell + " · " + n
	}
	return n
}

// liveEvent is the part of an event a live pane reads.
type liveEvent struct {
	Kind record.Kind     `json:"kind"`
	TS   time.Time       `json:"ts"`
	Step int             `json:"step"`
	Data json.RawMessage `json:"data"`
}

// RunningSteps is every step of the record at dir that has started and not
// finished, in the run itself and in each of its cells, the most recently
// started first. It reads only the record, so a run started anywhere - this
// app, a terminal, a CI job writing to a shared folder - can be watched.
func RunningSteps(dir string) []LiveStep {
	steps := runningIn(dir, "")
	if entries, err := os.ReadDir(filepath.Join(dir, record.CellsDir)); err == nil {
		for _, e := range entries {
			if e.IsDir() {
				steps = append(steps, runningIn(filepath.Join(dir, record.CellsDir, e.Name()), e.Name())...)
			}
		}
	}
	sort.SliceStable(steps, func(i, j int) bool { return steps[i].Started.After(steps[j].Started) })
	return steps
}

// runningIn reads one events file for steps still in flight.
func runningIn(dir, cell string) []LiveStep {
	f, err := os.Open(filepath.Join(dir, record.EventsFile))
	if err != nil {
		return nil
	}
	defer func() { _ = f.Close() }()

	open := map[int]LiveStep{}
	sc := bufio.NewScanner(f)
	// An event line can carry a long argument list or claim.
	sc.Buffer(make([]byte, 64<<10), 16<<20)
	for sc.Scan() {
		var e liveEvent
		// The last line can be half written while the runner writes it; it
		// is read whole on the next look.
		if json.Unmarshal(sc.Bytes(), &e) != nil {
			continue
		}
		switch e.Kind {
		case record.KindStepStarted:
			var d struct {
				Label string `json:"label"`
				Host  string `json:"host"`
			}
			_ = json.Unmarshal(e.Data, &d)
			open[e.Step] = LiveStep{Cell: cell, Dir: dir, Seq: e.Step, Label: d.Label, Host: d.Host, Started: e.TS}
		case record.KindOperation:
			delete(open, e.Step)
		case record.KindRunFinished:
			return nil
		}
	}
	steps := make([]LiveStep, 0, len(open))
	for _, s := range open {
		s.Out = StepFile(dir, s.Seq, s.Label, ".out")
		s.Err = StepFile(dir, s.Seq, s.Label, ".err")
		steps = append(steps, s)
	}
	return steps
}

// StepFile finds the output file the runner is writing for a step. A resumed
// cell writes a second attempt beside the first as name.2.out and so on, so
// the newest of those is the one being written now.
func StepFile(dir string, seq int, label, ext string) string {
	out, _ := record.StepPaths(seq, label)
	base := filepath.Join(dir, filepath.FromSlash(strings.TrimSuffix(out, ".out")))
	matches, _ := filepath.Glob(globEscape(base) + "*" + ext)
	best, bestTime := "", time.Time{}
	for _, m := range matches {
		middle := strings.TrimSuffix(strings.TrimPrefix(m, base), ext)
		if middle != "" && !isAttempt(middle) {
			continue // another step whose label starts the same way
		}
		info, err := os.Stat(m)
		if err != nil {
			continue
		}
		if best == "" || info.ModTime().After(bestTime) {
			best, bestTime = m, info.ModTime()
		}
	}
	return best
}

// isAttempt says whether s is ".N", the mark a later attempt's file carries.
func isAttempt(s string) bool {
	if len(s) < 2 || s[0] != '.' {
		return false
	}
	for _, r := range s[1:] {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// globEscape keeps a path's own brackets and stars from being read as a
// pattern.
func globEscape(p string) string {
	r := strings.NewReplacer("[", "[[]", "*", "[*]", "?", "[?]")
	return r.Replace(p)
}

// RunsDirsOf is where a record's drive workspaces can be: beside the run, and
// for a cell, beside the run the cell belongs to.
func RunsDirsOf(recordDir string) []string {
	parent := filepath.Dir(recordDir)
	dirs := []string{parent}
	if filepath.Base(parent) == record.CellsDir {
		dirs = append(dirs, filepath.Dir(filepath.Dir(parent)))
	}
	return dirs
}
