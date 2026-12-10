package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"fyne.io/fyne/v2/test"

	"github.com/jmurray2011/testease/internal/browse"
	"github.com/jmurray2011/testease/internal/judge"
	"github.com/jmurray2011/testease/internal/readout"
	"github.com/jmurray2011/testease/internal/record"
)

// A matrix run reads as a grid: its first axis down the side, the rest
// across, each cell coloured by what it came to.

func cellAt(h readout.Heatmap, row, col string) readout.MatrixCell {
	r, c := slices.Index(h.Rows, row), slices.Index(h.Cols, col)
	if r < 0 || c < 0 {
		return readout.MatrixCell{}
	}
	return h.Cells[r][c]
}

func TestAMatrixIsLaidOutByItsAxes(t *testing.T) {
	m := &record.Matrix{Axes: map[string][]string{
		"version": {"7.2.6", "7.3.0"},
		"docs":    {"1.0.10", "1.1.0"},
		"os":      {"rhel9"},
	}}
	cells := []readout.MatrixCell{
		{Key: "1.0.10+rhel9+7.2.6", Outcome: readout.Passed, Present: true},
		{Key: "1.1.0+rhel9+7.3.0", Outcome: readout.Failed, Present: true},
	}
	h := readout.BuildHeatmap(m, cells)
	// Axes are taken in name order, as the runner files them: docs, os,
	// version. The first goes down the side.
	if h.RowAxis != "docs" || !slices.Equal(h.ColAxes, []string{"os", "version"}) {
		t.Fatalf("axes %q by %q", h.RowAxis, h.ColAxes)
	}
	if !slices.Equal(h.Rows, []string{"1.0.10", "1.1.0"}) || !slices.Equal(h.Cols, []string{"rhel9 · 7.2.6", "rhel9 · 7.3.0"}) {
		t.Fatalf("rows %q cols %q", h.Rows, h.Cols)
	}
	if got := cellAt(h, "1.0.10", "rhel9 · 7.2.6"); got.Outcome != readout.Passed || !got.Present {
		t.Errorf("passed cell %+v", got)
	}
	if got := cellAt(h, "1.1.0", "rhel9 · 7.3.0"); got.Outcome != readout.Failed {
		t.Errorf("failed cell %+v", got)
	}
	if got := cellAt(h, "1.0.10", "rhel9 · 7.3.0"); got.Present {
		t.Errorf("a cell that never ran is shown as run: %+v", got)
	}
}

func TestAValueACellKeyCannotHoldIsFiledAsTheRunnerFilesIt(t *testing.T) {
	m := &record.Matrix{Axes: map[string][]string{"image": {"ubuntu:24.04"}}}
	h := readout.BuildHeatmap(m, []readout.MatrixCell{{Key: "ubuntu-24.04", Outcome: readout.Passed, Present: true}})
	if got := cellAt(h, "ubuntu:24.04", ""); !got.Present {
		t.Errorf("cell not placed: rows %q cols %q unplaced %+v", h.Rows, h.Cols, h.Unplaced)
	}
}

func TestACellOutsideTheScopeIsListedNotLost(t *testing.T) {
	m := &record.Matrix{Axes: map[string][]string{"v": {"1"}}}
	h := readout.BuildHeatmap(m, []readout.MatrixCell{{Key: "1", Present: true}, {Key: "2", Present: true}})
	if len(h.Unplaced) != 1 || h.Unplaced[0].Key != "2" {
		t.Errorf("unplaced %+v", h.Unplaced)
	}
}

func TestAMatrixWithNoScopeListsItsCellsByKey(t *testing.T) {
	h := readout.BuildHeatmap(nil, []readout.MatrixCell{{Key: "a", Present: true}, {Key: "b", Present: true}})
	if !slices.Equal(h.Rows, []string{"a", "b"}) || len(h.Cols) != 1 {
		t.Errorf("rows %q cols %q", h.Rows, h.Cols)
	}
}

func TestAMatrixIsCountedByOutcome(t *testing.T) {
	cells := []readout.MatrixCell{
		{Present: true, Outcome: readout.Passed},
		{Present: true, Outcome: readout.Passed},
		{Present: true, Outcome: readout.Failed},
		{Present: true, Outcome: readout.Broken},
	}
	if got, want := readout.Tally(cells), "4 cells: 2 passed, 1 failed, 1 measurement broke"; got != want {
		t.Errorf("tally %q, want %q", got, want)
	}
}

func docsCompat(t *testing.T, runs string) string {
	t.Helper()
	id := "docs-compat-20261106T001452Z"
	dir := recorded(t, runs, id, func(w *record.Writer) {
		emit(t, w, record.KindRunStarted, 0, record.RunStarted{
			RunID: id, Scenario: record.ScenarioRef{Name: "docs-compat"},
			Matrix: &record.Matrix{Axes: map[string][]string{"version": {"7.2.6", "7.3.0"}, "docs": {"1.0.10"}}},
		})
		for _, k := range []string{"1.0.10+7.2.6", "1.0.10+7.3.0"} {
			emit(t, w, record.KindCellStarted, 0, record.CellStarted{Key: k})
			emit(t, w, record.KindCellFinished, 0, record.CellFinished{Key: k, Status: record.StatusMeasured})
		}
		emit(t, w, record.KindRunFinished, 0, record.RunFinished{Status: record.StatusMeasured})
	})
	cells := filepath.Join(dir, record.CellsDir)
	for i, k := range []string{"1.0.10+7.2.6", "1.0.10+7.3.0"} {
		cell := recorded(t, cells, k, func(w *record.Writer) {
			emit(t, w, record.KindRunStarted, 0, record.RunStarted{RunID: id + "/" + k, Scenario: record.ScenarioRef{Name: "docs-compat"}})
			emit(t, w, record.KindRunFinished, 0, record.RunFinished{Status: record.StatusMeasured})
		})
		verdict := "pass"
		if i == 1 {
			verdict = "fail"
		}
		judged(t, cell, verdict, true)
	}
	return dir
}

func TestAMatrixRecordShowsItsGridAndATappedCellOpens(t *testing.T) {
	test.NewTempApp(t)
	dir := docsCompat(t, t.TempDir())
	v, err := newDetailView(dir, func() {})
	if err != nil {
		t.Fatal(err)
	}
	if v.heat == nil {
		t.Fatal("no grid on a matrix record")
	}
	h := v.heat.h
	pass := cellAt(h, "1.0.10", "7.2.6")
	fail := cellAt(h, "1.0.10", "7.3.0")
	if pass.Outcome != readout.Passed || fail.Outcome != readout.Failed {
		t.Errorf("outcomes %v %v", pass.Outcome, fail.Outcome)
	}
	if !strings.Contains(v.heat.summary.Text, "1 passed, 1 failed") {
		t.Errorf("summary %q", v.heat.summary.Text)
	}
	var opened string
	v.onOpenCell = func(d string) { opened = d }
	v.heat.open(fail)
	if want := filepath.Join(dir, record.CellsDir, "1.0.10+7.3.0"); opened != want {
		t.Errorf("opened %q, want %q", opened, want)
	}
}

// matrixJudgedInParent is a matrix run whose cells have no verdicts of their
// own: the matrix judge writes each cell's verdict into the parent record.
func matrixJudgedInParent(t *testing.T, runs string, staleCell bool) string {
	t.Helper()
	id := "docs-vtapi-compat-20261106T041701Z"
	keys := []string{"1.0.10+7.2.6", "1.0.10+7.4.3"}
	dir := recorded(t, runs, id, func(w *record.Writer) {
		emit(t, w, record.KindRunStarted, 0, record.RunStarted{
			RunID: id, Scenario: record.ScenarioRef{Name: "docs-vtapi-compat"},
			Matrix: &record.Matrix{Axes: map[string][]string{"version": {"7.2.6", "7.4.3"}, "docs": {"1.0.10"}}},
		})
		for _, k := range keys {
			emit(t, w, record.KindCellStarted, 0, record.CellStarted{Key: k})
			emit(t, w, record.KindCellFinished, 0, record.CellFinished{Key: k, Status: record.StatusMeasured})
		}
		emit(t, w, record.KindRunFinished, 0, record.RunFinished{Status: record.StatusMeasured})
	})
	cellHashes := map[string]string{}
	for _, k := range keys {
		c := recorded(t, filepath.Join(dir, record.CellsDir), k, func(w *record.Writer) {
			emit(t, w, record.KindRunStarted, 0, record.RunStarted{RunID: k, Scenario: record.ScenarioRef{Name: "docs-vtapi-compat"}})
			emit(t, w, record.KindRunFinished, 0, record.RunFinished{Status: record.StatusMeasured})
		})
		body, err := os.ReadFile(filepath.Join(c, record.EventsFile))
		if err != nil {
			t.Fatal(err)
		}
		cellHashes[k] = record.HashBytes(body)
	}
	if staleCell {
		cellHashes[keys[1]] = "sha256:other"
	}
	body, err := os.ReadFile(filepath.Join(dir, record.EventsFile))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := judge.Save(dir, judge.Verdict{
		Schema: judge.Schema, Judge: "matrix", Version: "3", Verdict: "regressed",
		JudgedAt: time.Date(2026, 11, 6, 5, 0, 0, 0, time.UTC),
		Evidence: judge.Evidence{Events: record.HashBytes(body), Cells: cellHashes},
		Cells: map[string]judge.StepVerdict{
			keys[0]: {Verdict: "pass"},
			keys[1]: {Verdict: "regressed", Because: []string{"check health: http.status 503, expected 200"}},
		},
	}); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestACellJudgedInItsMatrixRunShowsThatVerdict(t *testing.T) {
	test.NewTempApp(t)
	dir := matrixJudgedInParent(t, t.TempDir(), false)
	d, err := browse.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	cells := readout.MatrixCells(d, false)
	h := readout.BuildHeatmap(&record.Matrix{Axes: map[string][]string{"version": {"7.2.6", "7.4.3"}, "docs": {"1.0.10"}}}, cells)
	pass, bad := cellAt(h, "1.0.10", "7.2.6"), cellAt(h, "1.0.10", "7.4.3")
	if pass.Outcome != readout.Passed || bad.Outcome != readout.Failed {
		t.Errorf("outcomes %v %v", pass.Outcome, bad.Outcome)
	}
	if bad.Word != "regressed" || bad.By != "matrix@3" {
		t.Errorf("failed cell says %q by %q", bad.Word, bad.By)
	}
}

func TestACellVerdictOverOtherCellEventsIsNotShown(t *testing.T) {
	test.NewTempApp(t)
	dir := matrixJudgedInParent(t, t.TempDir(), true)
	d, err := browse.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range readout.MatrixCells(d, false) {
		if c.Key == "1.0.10+7.4.3" && c.Outcome != readout.Unjudged {
			t.Errorf("a verdict over other events counted: %+v", c)
		}
	}
}

func TestAnOpenedCellSaysWhatItsMatrixRunsJudgeSaid(t *testing.T) {
	test.NewTempApp(t)
	dir := matrixJudgedInParent(t, t.TempDir(), false)
	v, err := newDetailView(filepath.Join(dir, record.CellsDir, "1.0.10+7.4.3"), func() {})
	if err != nil {
		t.Fatal(err)
	}
	got := strings.Join(v.verdicts, "\n")
	if !strings.Contains(got, "matrix@3") || !strings.Contains(got, "regressed") || !strings.Contains(got, "http.status 503") {
		t.Errorf("verdicts %q", got)
	}
}

func TestACellOfAStoppedMatrixRunIsNotCalledRunning(t *testing.T) {
	m := readout.MatrixCell{Present: true, Outcome: readout.Incomplete}
	if got := readout.CellWord(m, false); got != "unfinished" {
		t.Errorf("word %q", got)
	}
	if got := readout.CellWord(m, true); got != "running" {
		t.Errorf("word while the run is written %q", got)
	}
}

// A matrix run no judge has read as a whole still has its cells' verdicts.
// The Verdicts panel says so, and what they came to, rather than "not judged"
// beside a grid of passes and failures.
func TestAMatrixRunsVerdictsPanelAgreesWithItsGrid(t *testing.T) {
	test.NewTempApp(t)
	v, err := newDetailView(docsCompat(t, t.TempDir()), func() {})
	if err != nil {
		t.Fatal(err)
	}
	got := v.verdictsText()
	if strings.Contains(got, "Not judged yet") || !strings.Contains(got, "1 passed, 1 failed") || !strings.Contains(got, "as a whole") {
		t.Errorf("verdicts %q", got)
	}
}

// A cell's status pill is as wide as its word: the list's rows are made for
// an empty pill, and are laid out again for the word they show.
func TestACellsPillIsNotCutOff(t *testing.T) {
	test.NewTempApp(t)
	v, err := newDetailView(docsCompat(t, t.TempDir()), func() {})
	if err != nil {
		t.Fatal(err)
	}
	w := test.NewWindow(v.content)
	defer w.Close()
	w.Resize(openingSize)
	found := false
	for _, o := range test.LaidOutObjects(v.cells) {
		if p, ok := o.(*pill); ok && p.Text != "" {
			found = true
			if p.Size().Width < p.MinSize().Width {
				t.Errorf("pill %q is %v wide, needs %v", p.Text, p.Size().Width, p.MinSize().Width)
			}
		}
	}
	if !found {
		t.Error("no cell pill on screen")
	}
}

// A matrix run with no verdict of its own but judged cells says on the Runs
// list what the cells came to, not "not judged".
func TestTheRunsListSaysWhatAMatrixRunsCellsCameTo(t *testing.T) {
	runs := t.TempDir()
	docsCompat(t, runs)
	v := newRunsView(runs, func(string) {})
	if got := v.cellText(0, colVerdict); got != "cells: 1 passed, 1 failed" {
		t.Errorf("verdict column = %q", got)
	}
	if _, kind, isPill := v.cell(0, colVerdict); !isPill || kind != pillBad {
		t.Errorf("verdict column kind = %v, pill %v; want a bad pill", kind, isPill)
	}
}
