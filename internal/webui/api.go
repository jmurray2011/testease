package webui

import (
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jmurray2011/testease/internal/browse"
	"github.com/jmurray2011/testease/internal/livebrowser"
	"github.com/jmurray2011/testease/internal/readout"
	"github.com/jmurray2011/testease/internal/record"
	"github.com/jmurray2011/testease/internal/scenario"
)

// Tones colour a pill. A status is what was measured, not a conclusion, so
// only a measurement that went wrong is marked bad; only a verdict says good.
const (
	toneNeutral = "neutral"
	toneGood    = "good"
	toneBad     = "bad"
	toneActive  = "active"
)

// outputLimit is how much of the end of a step's output a page is sent. The
// whole file is in the record.
const outputLimit = 512 << 10

// liveLimit is how much of a running step's output the live page shows.
const liveLimit = 128 << 10

func statusTone(status string) string {
	switch status {
	case string(record.StatusProbeFail), string(record.StatusInfraFail), browse.Unreadable:
		return toneBad
	case readout.StatusRunning:
		return toneActive
	default:
		return toneNeutral
	}
}

func verdictTone(v browse.Verdict) string {
	switch {
	case !v.Current || !v.Shipped:
		return toneNeutral
	case v.Passed:
		return toneGood
	default:
		return toneBad
	}
}

func outcomeTone(o readout.Outcome) string {
	switch o {
	case readout.Passed:
		return toneGood
	case readout.Failed, readout.Broken:
		return toneBad
	default:
		return toneNeutral
	}
}

type info struct {
	RunsDir      string `json:"runs_dir"`
	ScenarioRoot string `json:"scenario_root"`
	Testease     string `json:"testease"`
	Version      string `json:"version"`
}

func (s *Server) info(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, info{RunsDir: s.RunsDir, ScenarioRoot: s.ScenarioRoot, Testease: s.Testease, Version: s.Version})
}

// runRow is one record as the Runs page lists it.
type runRow struct {
	ID          string `json:"id"`
	Path        string `json:"path"`
	Scenario    string `json:"scenario"`
	TakenAt     string `json:"taken_at"`
	Measured    string `json:"measured"`
	Status      string `json:"status"`
	StatusTone  string `json:"status_tone"`
	Verdict     string `json:"verdict"`
	VerdictTone string `json:"verdict_tone"`
	Outcome     string `json:"outcome"`
	OutcomeTone string `json:"outcome_tone"`
	Fates       string `json:"fates"`
}

type historyRow struct {
	Scenario  string         `json:"scenario"`
	Runs      int            `json:"runs"`
	PassRate  *float64       `json:"pass_rate,omitempty"`
	Flakiness float64        `json:"flakiness"`
	Last      string         `json:"last"`
	Points    []historyPoint `json:"points"`
}

type historyPoint struct {
	ID      string `json:"id"`
	Path    string `json:"path"`
	Outcome string `json:"outcome"`
	Tone    string `json:"tone"`
}

func (s *Server) runRow(r browse.Run) runRow {
	status := readout.StatusOf(r)
	o := readout.OutcomeOf(r)
	row := runRow{
		ID: r.RunID, Path: s.relDir(r.Dir), Scenario: r.Scenario, TakenAt: readout.TakenAt(r.RunID),
		Measured: readout.MeasuredText(r), Status: status, StatusTone: statusTone(status),
		Outcome: o.String(), OutcomeTone: outcomeTone(o), Fates: readout.FatesText(r.Targets),
		Verdict: readout.VerdictText(r.Verdicts), VerdictTone: toneNeutral,
	}
	if len(r.Verdicts) > 0 {
		row.VerdictTone = verdictTone(readout.OrderVerdicts(r.Verdicts)[0])
	} else if r.Cells > 0 {
		// A matrix run with no verdict of its own may have judged cells.
		if d, err := browse.Open(r.Dir); err == nil {
			cells := readout.MatrixCells(d, false)
			if passed, failed := countJudged(cells); passed+failed > 0 {
				row.Verdict = fmt.Sprintf("cells: %d passed, %d failed", passed, failed)
				row.VerdictTone = toneGood
				if failed > 0 {
					row.VerdictTone = toneBad
				}
			}
		}
	}
	return row
}

func countJudged(cells []readout.MatrixCell) (passed, failed int) {
	for _, c := range cells {
		switch {
		case !c.Present:
		case c.Outcome == readout.Passed:
			passed++
		case c.Outcome == readout.Failed:
			failed++
		}
	}
	return passed, failed
}

func (s *Server) runs(w http.ResponseWriter, _ *http.Request) {
	list, err := browse.List(s.RunsDir)
	if errors.Is(err, os.ErrNotExist) {
		writeJSON(w, map[string]any{"runs": []runRow{}, "histories": []historyRow{}})
		return
	}
	if err != nil {
		fail(w, http.StatusInternalServerError, err)
		return
	}
	rows := make([]runRow, 0, len(list))
	for _, r := range list {
		rows = append(rows, s.runRow(r))
	}
	// Newest first, whatever the scenario.
	sort.SliceStable(rows, func(i, j int) bool {
		if rows[i].TakenAt != rows[j].TakenAt {
			return rows[i].TakenAt > rows[j].TakenAt
		}
		return rows[i].ID > rows[j].ID
	})
	var hist []historyRow
	for _, h := range readout.Histories(list) {
		hr := historyRow{Scenario: h.Scenario, Runs: h.Runs, Flakiness: h.Flakiness(), Last: h.Last}
		if rate, ok := h.PassRate(); ok {
			hr.PassRate = &rate
		}
		for _, p := range h.Points {
			hr.Points = append(hr.Points, historyPoint{ID: p.RunID, Path: s.relDir(p.Dir), Outcome: p.Outcome.String(), Tone: outcomeTone(p.Outcome)})
		}
		hist = append(hist, hr)
	}
	writeJSON(w, map[string]any{"runs": rows, "histories": hist})
}

// detail is one record as its page shows it.
type detail struct {
	runRow
	Parent     string                 `json:"parent,omitempty"`
	Running    bool                   `json:"running"`
	EventsHash string                 `json:"events_hash"`
	Tool       string                 `json:"tool"`
	Runner     string                 `json:"runner"`
	Params     map[string]string      `json:"params"`
	Inputs     []record.InputResolved `json:"inputs,omitempty"`
	Verdicts   []verdictRow           `json:"verdicts"`
	CellLines  []string               `json:"cell_verdict_lines,omitempty"`
	Targets    []targetRow            `json:"targets,omitempty"`
	Notes      []string               `json:"notes,omitempty"`
	Steps      []stepRow              `json:"steps"`
	Matrix     *matrixView            `json:"matrix,omitempty"`
}

type verdictRow struct {
	Name     string `json:"name"`
	Verdict  string `json:"verdict"`
	Tone     string `json:"tone"`
	Current  bool   `json:"current"`
	Shipped  bool   `json:"shipped"`
	JudgedAt string `json:"judged_at"`
}

type targetRow struct {
	Host string `json:"host"`
	Ref  string `json:"ref"`
	Fate string `json:"fate"`
}

type stepRow struct {
	Seq      int        `json:"seq"`
	Label    string     `json:"label"`
	Host     string     `json:"host"`
	Probe    string     `json:"probe,omitempty"`
	Status   string     `json:"status"`
	Tone     string     `json:"tone"`
	RC       *int       `json:"rc,omitempty"`
	Duration string     `json:"duration"`
	Stdout   string     `json:"stdout,omitempty"`
	Stderr   string     `json:"stderr,omitempty"`
	Claim    string     `json:"claim,omitempty"`
	Facts    []factView `json:"facts,omitempty"`
}

type factView struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}

type matrixView struct {
	Summary  string       `json:"summary"`
	RowAxis  string       `json:"row_axis"`
	ColAxes  []string     `json:"col_axes"`
	Rows     []string     `json:"rows"`
	Cols     []string     `json:"cols"`
	Cells    [][]cellView `json:"cells"`
	Unplaced []cellView   `json:"unplaced,omitempty"`
}

type cellView struct {
	Key     string `json:"key"`
	Path    string `json:"path,omitempty"`
	Present bool   `json:"present"`
	Word    string `json:"word"`
	Outcome string `json:"outcome"`
	Tone    string `json:"tone"`
	By      string `json:"by,omitempty"`
}

func (s *Server) run(w http.ResponseWriter, r *http.Request) {
	dir, err := s.recordDir(r.URL.Query().Get("path"))
	if err != nil {
		fail(w, http.StatusNotFound, err)
		return
	}
	d, err := browse.Open(dir)
	if err != nil {
		fail(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, s.detail(d))
}

func (s *Server) detail(d browse.Detail) detail {
	out := detail{
		runRow:     s.runRow(d.Run),
		EventsHash: d.EventsHash,
		Tool:       d.Tool.Version,
		Params:     map[string]string{},
		Steps:      []stepRow{},
		Verdicts:   []verdictRow{},
		Inputs:     d.Inputs,
	}
	// A build from a checkout is named by its commit already.
	if c := d.Tool.Commit; c != "" && c != "unknown" && !strings.HasPrefix(c, strings.TrimSuffix(d.Tool.Version, "-dirty")) {
		out.Tool += " (" + c[:min(len(c), 8)] + ")"
	}
	out.Running = out.Status == readout.StatusRunning
	if d.Runner.User != "" || d.Runner.Hostname != "" {
		out.Runner = d.Runner.User + "@" + d.Runner.Hostname
	}
	if filepath.Base(filepath.Dir(d.Dir)) == record.CellsDir {
		out.Parent = s.relDir(filepath.Dir(filepath.Dir(d.Dir)))
		out.CellLines = readout.CellVerdictLines(d.Dir)
	}
	for k, v := range d.Params {
		out.Params[k] = readout.Shown(k, v)
	}
	for _, v := range readout.OrderVerdicts(d.Verdicts) {
		out.Verdicts = append(out.Verdicts, verdictRow{
			Name: readout.VerdictName(v), Verdict: v.Verdict, Tone: verdictTone(v),
			Current: v.Current, Shipped: v.Shipped, JudgedAt: v.JudgedAt.UTC().Format(time.RFC3339),
		})
	}
	for _, t := range d.Targets {
		out.Targets = append(out.Targets, targetRow{Host: t.Host, Ref: t.Ref, Fate: readout.FateText(t.Fate)})
	}
	for _, rep := range d.Reports {
		out.Notes = append(out.Notes, rep.About+": "+rep.Message)
	}
	for _, warn := range d.Warnings {
		out.Notes = append(out.Notes, warn.About+": "+warn.Message)
	}
	for _, st := range d.StepList {
		row := stepRow{
			Seq: st.Seq, Label: st.Label, Host: st.Host, Probe: st.Probe, RC: st.RC,
			Status: readout.StepStatus(st), Tone: statusTone(st.Status),
			Stdout: st.Stdout, Stderr: st.Stderr, Claim: st.Claim,
		}
		if st.Status != "" {
			row.Duration = readout.Seconds(st.DurationS)
		}
		for _, f := range st.Facts {
			v := "no reading"
			switch {
			case f.Value != nil:
				v = readout.Shown(f.Key, *f.Value)
			case f.Error != "":
				v = "error: " + f.Error
			}
			row.Facts = append(row.Facts, factView{Key: f.Key, Value: v})
		}
		out.Steps = append(out.Steps, row)
	}
	if len(d.CellList) > 0 {
		out.Matrix = s.matrix(d, out.Running)
		if len(d.Verdicts) == 0 {
			out.CellLines = readout.MatrixVerdictLines(readout.MatrixCells(d, out.Running))
		}
	}
	return out
}

func (s *Server) matrix(d browse.Detail, running bool) *matrixView {
	var m *record.Matrix
	if side, err := readout.LoadSide(d.Dir); err == nil {
		m = side.Started.Matrix
	}
	cells := readout.MatrixCells(d, running)
	h := readout.BuildHeatmap(m, cells)
	view := func(c readout.MatrixCell) cellView {
		cv := cellView{Key: c.Key, Present: c.Present, Word: "—", Tone: "empty"}
		if c.Present {
			cv.Path, cv.Word, cv.Outcome, cv.By = s.relDir(c.Dir), c.Word, c.Outcome.String(), c.By
			cv.Tone = outcomeTone(c.Outcome)
			if c.Outcome == readout.Broken {
				cv.Tone = "broken"
			}
			if cv.Word == "running" {
				cv.Tone = toneActive
			}
		}
		return cv
	}
	out := &matrixView{Summary: readout.Tally(cells), RowAxis: h.RowAxis, ColAxes: h.ColAxes, Rows: h.Rows, Cols: h.Cols}
	for _, row := range h.Cells {
		var vr []cellView
		for _, c := range row {
			vr = append(vr, view(c))
		}
		out.Cells = append(out.Cells, vr)
	}
	for _, c := range h.Unplaced {
		out.Unplaced = append(out.Unplaced, view(c))
	}
	return out
}

// output is the end of one of a record's files, named relative to the record.
// A name that leaves the record is not followed, whatever the record says.
func (s *Server) output(w http.ResponseWriter, r *http.Request) {
	dir, err := s.recordDir(r.URL.Query().Get("path"))
	if err != nil {
		fail(w, http.StatusNotFound, err)
		return
	}
	rel := r.URL.Query().Get("file")
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	if rel == "" || !filepath.IsLocal(filepath.FromSlash(rel)) {
		http.Error(w, fmt.Sprintf("(%q is outside the record folder, so it is not shown)", rel), http.StatusBadRequest)
		return
	}
	path := filepath.Join(dir, filepath.FromSlash(rel))
	info, err := os.Stat(path)
	switch {
	case errors.Is(err, os.ErrNotExist):
		_, _ = fmt.Fprintf(w, "(%s is missing from the record)", rel)
	case err != nil:
		_, _ = fmt.Fprintf(w, "(could not read %s: %v)", rel, err)
	case info.Size() == 0:
		_, _ = fmt.Fprint(w, "(empty)")
	default:
		_, _ = fmt.Fprint(w, readout.ReadTail(path, outputLimit))
	}
}

type compareView struct {
	Runs []compareRun      `json:"runs"`
	Rows []readout.DiffRow `json:"rows"`
	In   []string          `json:"went_in"`
	Out  []string          `json:"came_out"`
}

type compareRun struct {
	ID       string `json:"id"`
	Path     string `json:"path"`
	Scenario string `json:"scenario"`
}

func (s *Server) compare(w http.ResponseWriter, r *http.Request) {
	paths := r.URL.Query()["path"]
	if len(paths) < 2 {
		fail(w, http.StatusBadRequest, errors.New("pick two or more runs to compare"))
		return
	}
	var sides []readout.Side
	for _, p := range paths {
		dir, err := s.recordDir(p)
		if err != nil {
			fail(w, http.StatusNotFound, err)
			return
		}
		side, err := readout.LoadSide(dir)
		if err != nil {
			fail(w, http.StatusInternalServerError, err)
			return
		}
		sides = append(sides, side)
	}
	// Oldest first, so a change reads in the order it happened.
	sort.SliceStable(sides, func(i, j int) bool {
		return readout.TakenAt(sides[i].D.RunID) < readout.TakenAt(sides[j].D.RunID)
	})
	rows := readout.DiffRuns(sides)
	in, out := readout.Explain(rows, len(sides))
	view := compareView{Rows: rows, In: append([]string{}, in...), Out: append([]string{}, out...)}
	for _, sd := range sides {
		view.Runs = append(view.Runs, compareRun{ID: sd.D.RunID, Path: s.relDir(sd.D.Dir), Scenario: sd.D.Scenario})
	}
	writeJSON(w, view)
}

type liveView struct {
	Running bool       `json:"running"`
	Status  string     `json:"status"`
	Steps   []liveStep `json:"steps"`
}

type liveStep struct {
	Name    string     `json:"name"`
	Cell    string     `json:"cell,omitempty"`
	Path    string     `json:"path"`
	Seq     int        `json:"seq"`
	Label   string     `json:"label"`
	Host    string     `json:"host"`
	Elapsed string     `json:"elapsed"`
	Stdout  string     `json:"stdout"`
	Stderr  string     `json:"stderr"`
	Frame   *liveFrame `json:"frame,omitempty"`
}

type liveFrame struct {
	URL string `json:"url"`
	At  string `json:"at"`
	Ago string `json:"ago"`
}

// live is the steps a record says are in flight, with the end of what each
// has printed so far. It reads only the record, so a run started anywhere
// that writes to this runs directory can be watched.
func (s *Server) live(w http.ResponseWriter, r *http.Request) {
	dir, err := s.recordDir(r.URL.Query().Get("path"))
	if err != nil {
		fail(w, http.StatusNotFound, err)
		return
	}
	d, err := browse.Open(dir)
	if err != nil {
		fail(w, http.StatusInternalServerError, err)
		return
	}
	status := readout.StatusOf(d.Run)
	out := liveView{Running: status == readout.StatusRunning, Status: status, Steps: []liveStep{}}
	now := time.Now()
	for _, st := range readout.RunningSteps(dir) {
		ls := liveStep{
			Name: st.Name(), Cell: st.Cell, Path: s.relDir(st.Dir), Seq: st.Seq, Label: st.Label, Host: st.Host,
			Elapsed: now.Sub(st.Started).Round(time.Second).String(),
		}
		if st.Out != "" {
			ls.Stdout = readout.ReadTail(st.Out, liveLimit)
		}
		if st.Err != "" {
			ls.Stderr = readout.ReadTail(st.Err, liveLimit)
		}
		if f, ok := s.findFrame(st.Dir, st.Seq); ok {
			ls.Frame = &liveFrame{URL: f.URL, At: f.At.UTC().Format(time.RFC3339Nano), Ago: now.Sub(f.At).Round(time.Second).String()}
		}
		out.Steps = append(out.Steps, ls)
	}
	writeJSON(w, out)
}

func (s *Server) findFrame(recordDir string, seq int) (livebrowser.Frame, bool) {
	for _, runs := range readout.RunsDirsOf(recordDir) {
		if f, ok := livebrowser.Find(runs, recordDir, seq); ok {
			return f, true
		}
	}
	return livebrowser.Frame{}, false
}

// frame is the newest picture a running drive step's browser saved.
func (s *Server) frame(w http.ResponseWriter, r *http.Request) {
	dir, err := s.recordDir(r.URL.Query().Get("path"))
	if err != nil {
		fail(w, http.StatusNotFound, err)
		return
	}
	seq, err := strconv.Atoi(r.URL.Query().Get("seq"))
	if err != nil {
		fail(w, http.StatusBadRequest, errors.New("seq must be a step number"))
		return
	}
	f, ok := s.findFrame(dir, seq)
	if !ok {
		http.NotFound(w, r)
		return
	}
	body, err := os.ReadFile(f.Path)
	if err != nil || len(body) == 0 {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", http.DetectContentType(body))
	_, _ = w.Write(body)
}

type scenarioView struct {
	Name     string      `json:"name"`
	Question string      `json:"question"`
	Problem  string      `json:"problem,omitempty"`
	Params   []paramView `json:"params"`
	Inputs   []inputDecl `json:"inputs"`
}

type inputDecl struct {
	Name string `json:"name"`
	Kind string `json:"kind"`
}

type paramView struct {
	Name    string `json:"name"`
	Values  string `json:"values,omitempty"`
	Default string `json:"default,omitempty"`
	Axis    bool   `json:"axis"`
	Secret  bool   `json:"secret"`
}

func (s *Server) scenarios(w http.ResponseWriter, r *http.Request) {
	out := map[string]any{"root": s.ScenarioRoot, "scenarios": []scenarioView{}}
	if s.ScenarioRoot == "" {
		writeJSON(w, out)
		return
	}
	if s.Scenarios != nil {
		out["root"] = s.Scenarios.Root()
		if err := s.pullScenarios(r.Context(), false); err != nil {
			out["problem"] = err.Error()
		}
	}
	names, err := scenario.Names(s.ScenarioRoot)
	if err != nil {
		out["problem"] = err.Error()
		writeJSON(w, out)
		return
	}
	list := make([]scenarioView, 0, len(names))
	for _, n := range names {
		sv := scenarioView{Name: n, Params: []paramView{}, Inputs: []inputDecl{}}
		m, err := scenario.Load(filepath.Join(s.ScenarioRoot, n))
		if err != nil {
			sv.Problem = err.Error()
			list = append(list, sv)
			continue
		}
		sv.Question = strings.TrimSpace(m.Question)
		for name, p := range m.Params {
			pv := paramView{Name: name, Values: p.Values, Axis: p.Axis, Secret: readout.LooksSecret(name)}
			if !pv.Secret {
				pv.Default = p.Default
			}
			sv.Params = append(sv.Params, pv)
		}
		sort.Slice(sv.Params, func(i, j int) bool { return sv.Params[i].Name < sv.Params[j].Name })
		for name, in := range m.Inputs {
			sv.Inputs = append(sv.Inputs, inputDecl{Name: name, Kind: in.Kind})
		}
		sort.Slice(sv.Inputs, func(i, j int) bool { return sv.Inputs[i].Name < sv.Inputs[j].Name })
		list = append(list, sv)
	}
	out["scenarios"] = list
	writeJSON(w, out)
}

func (s *Server) batches(w http.ResponseWriter, _ *http.Request) {
	list, err := browse.Batches(s.RunsDir)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		fail(w, http.StatusInternalServerError, err)
		return
	}
	type testRow struct {
		Name     string `json:"name"`
		Scenario string `json:"scenario"`
		Status   string `json:"status"`
		Verdict  string `json:"verdict"`
		Path     string `json:"path,omitempty"`
	}
	type batchRow struct {
		ID       string    `json:"id"`
		Status   string    `json:"status"`
		Judged   string    `json:"judged"`
		Problem  string    `json:"problem,omitempty"`
		Tests    int       `json:"tests"`
		TestRows []testRow `json:"test_rows"`
	}
	rows := []batchRow{}
	for _, b := range list {
		br := batchRow{ID: b.ID, Status: b.Status, Problem: b.Problem, Tests: len(b.Tests), Judged: "not judged", TestRows: []testRow{}}
		if b.Judged {
			br.Judged = b.JudgmentStatus
		}
		for _, t := range b.Tests {
			tr := testRow{Name: t.Name, Scenario: t.Scenario, Status: t.Status, Verdict: t.Verdict}
			if t.RunID != "" {
				if _, err := s.recordDir(t.RunID); err == nil {
					tr.Path = t.RunID
				}
			}
			br.TestRows = append(br.TestRows, tr)
		}
		rows = append(rows, br)
	}
	writeJSON(w, rows)
}

func (s *Server) campaigns(w http.ResponseWriter, _ *http.Request) {
	list, err := browse.Campaigns(s.RunsDir)
	if err != nil {
		fail(w, http.StatusInternalServerError, err)
		return
	}
	type campaignRow struct {
		ID       string   `json:"id"`
		Name     string   `json:"name"`
		Scenario string   `json:"scenario"`
		Status   string   `json:"status"`
		Started  string   `json:"started"`
		Runs     []string `json:"runs"`
		Problem  string   `json:"problem,omitempty"`
	}
	rows := []campaignRow{}
	for _, c := range list {
		cr := campaignRow{ID: c.ID, Name: c.Name, Scenario: c.Scenario, Status: c.Status, Problem: c.Problem, Runs: []string{}}
		if !c.Started.IsZero() {
			cr.Started = c.Started.UTC().Format(time.RFC3339)
		}
		for _, id := range c.Runs {
			if _, err := s.recordDir(id); err == nil {
				cr.Runs = append(cr.Runs, id)
			}
		}
		rows = append(rows, cr)
	}
	writeJSON(w, rows)
}
