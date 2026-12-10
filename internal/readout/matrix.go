package readout

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/jmurray2011/testease/internal/browse"
	"github.com/jmurray2011/testease/internal/judge"
	"github.com/jmurray2011/testease/internal/record"
)

// MatrixCell is one cell of a matrix run as the grid shows it. Present is
// false for a slot in the scope that has no cell: excluded, or not reached.
type MatrixCell struct {
	Key, Dir, Status string
	Outcome          Outcome
	Present          bool
	// Word is what the judge said of the cell, when one did, and By names
	// the judge: a cell's own verdict, or its matrix run's verdict of it.
	Word, By string
}

// Heatmap is a matrix run laid out by its axes: the first axis by name down
// the side, the others combined across, as the runner enumerates them.
type Heatmap struct {
	RowAxis  string
	ColAxes  []string
	Rows     []string
	Cols     []string
	Cells    [][]MatrixCell
	Unplaced []MatrixCell
}

// keyUnsafe is what a cell key cannot hold, and keyPart files a value the way
// the runner does: the record's matrix scope keeps the values, and a cell's
// folder is named by them, filed.
var keyUnsafe = regexp.MustCompile(`[^A-Za-z0-9._+-]+`)

func KeyPart(value string) string {
	return strings.Trim(keyUnsafe.ReplaceAllString(value, "-"), "-")
}

type combo struct{ label, key string }

// BuildHeatmap places each cell by its key. A run with no recorded scope is
// a column of its cells by key; a cell the scope has no slot for is kept in
// Unplaced, not dropped.
func BuildHeatmap(m *record.Matrix, cells []MatrixCell) Heatmap {
	var h Heatmap
	used := make([]bool, len(cells))
	find := func(key string) MatrixCell {
		for i, c := range cells {
			if c.Key == key && !used[i] {
				used[i] = true
				return c
			}
		}
		return MatrixCell{Key: key}
	}
	if m == nil || len(m.Axes) == 0 {
		h.Cols = []string{""}
		for i, c := range cells {
			h.Rows = append(h.Rows, c.Key)
			h.Cells = append(h.Cells, []MatrixCell{c})
			used[i] = true
		}
		return h
	}

	names := make([]string, 0, len(m.Axes))
	for n := range m.Axes {
		names = append(names, n)
	}
	sort.Strings(names)
	h.RowAxis, h.ColAxes = names[0], names[1:]

	combos := []combo{{}}
	for _, n := range h.ColAxes {
		var next []combo
		for _, c := range combos {
			for _, v := range m.Axes[n] {
				label, key := v, KeyPart(v)
				if c.key != "" {
					label, key = c.label+" · "+v, c.key+"+"+key
				}
				next = append(next, combo{label, key})
			}
		}
		combos = next
	}
	for _, c := range combos {
		h.Cols = append(h.Cols, c.label)
	}
	for _, rv := range m.Axes[h.RowAxis] {
		h.Rows = append(h.Rows, rv)
		row := make([]MatrixCell, len(combos))
		for j, c := range combos {
			key := KeyPart(rv)
			if c.key != "" {
				key += "+" + c.key
			}
			row[j] = find(key)
		}
		h.Cells = append(h.Cells, row)
	}
	for i, c := range cells {
		if !used[i] {
			h.Unplaced = append(h.Unplaced, c)
		}
	}
	return h
}

// Tally counts a matrix's cells by what they came to.
func Tally(cells []MatrixCell) string {
	counts := map[Outcome]int{}
	n := 0
	for _, c := range cells {
		if c.Present {
			counts[c.Outcome]++
			n++
		}
	}
	var parts []string
	for _, o := range []Outcome{Passed, Failed, Broken, Unjudged, Incomplete} {
		if counts[o] > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", counts[o], o))
		}
	}
	if len(parts) == 0 {
		return Plural(n, "cell")
	}
	return Plural(n, "cell") + ": " + strings.Join(parts, ", ")
}

// MatrixVerdictLines is the Verdicts panel of a matrix run that has no
// verdict of its own but whose cells were judged one by one. Nothing is said
// when no cell has a verdict either: the run is then simply not judged.
func MatrixVerdictLines(cells []MatrixCell) []string {
	judgedCells := 0
	for _, c := range cells {
		if c.Present && (c.Outcome == Passed || c.Outcome == Failed) {
			judgedCells++
		}
	}
	if judgedCells == 0 {
		return nil
	}
	counts := Tally(cells)
	if _, after, ok := strings.Cut(counts, ": "); ok {
		counts = after
	}
	return []string{
		"The run as a whole is not judged.",
		"Its cells were judged individually: " + counts + ".",
	}
}

// MatrixCells reads each cell of a matrix run: its own record says what it
// came to, verdicts included. A cell a matrix judge read from the parent has
// its verdict in the parent's verdict, which counts where the cell has none
// of its own. A cell with no record yet has only its status.
func MatrixCells(d browse.Detail, running bool) []MatrixCell {
	judged := CensusVerdicts(d.Dir)
	out := make([]MatrixCell, 0, len(d.CellList))
	for _, c := range d.CellList {
		mc := MatrixCell{Key: c.Key, Dir: c.Dir, Status: c.Status, Present: true}
		if cd, err := browse.Open(c.Dir); err == nil {
			mc.Outcome = OutcomeOf(cd.Run)
			if mc.Outcome == Failed {
				mc.Word = AttentionWord(cd.Run)
			}
		} else {
			status := c.Status
			if status == "" {
				status = string(record.StatusUnfinished)
			}
			mc.Outcome = OutcomeOf(browse.Run{Status: status})
		}
		if cj, ok := judged[c.Key]; ok && mc.Outcome == Unjudged {
			mc.Outcome, mc.Word, mc.By = Failed, cj.Verdict, cj.Judge
			if cj.Passed {
				mc.Outcome = Passed
			}
		}
		mc.Word = CellWord(mc, running)
		out = append(out, mc)
	}
	return out
}

// CellWord is what a cell's tile says: the judge's own word for a failure,
// and "running" only while the matrix run is still being written.
func CellWord(c MatrixCell, running bool) string {
	switch c.Outcome {
	case Failed:
		if c.Word != "" {
			return c.Word
		}
		return "failed"
	case Broken:
		return "broke"
	case Incomplete:
		if running && c.Status == "" {
			return "running"
		}
		return "unfinished"
	default:
		return c.Outcome.String()
	}
}

// CellJudgment is a matrix judge's verdict of one cell, as the parent
// record keeps it.
type CellJudgment struct {
	Judge, Verdict string
	Passed         bool
	Because        []string
}

// CensusVerdicts reads the per-cell verdicts a shipped judge wrote into a
// matrix run's own record. A verdict counts only over the events on disk
// now: the parent's, and the cell's where the verdict pinned them. Where two
// judges speak of one cell, one that did not pass is the one kept.
func CensusVerdicts(dir string) map[string]CellJudgment {
	body, err := os.ReadFile(filepath.Join(dir, record.EventsFile))
	if err != nil {
		return nil
	}
	events := record.HashBytes(body)
	entries, err := os.ReadDir(filepath.Join(dir, judge.VerdictsDir))
	if err != nil {
		return nil
	}
	out := map[string]CellJudgment{}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(dir, judge.VerdictsDir, e.Name()))
		if err != nil {
			continue
		}
		var v judge.Verdict
		if json.Unmarshal(raw, &v) != nil || v.Judge == "" || v.Evidence.Events != events {
			continue
		}
		if _, err := judge.ByName(v.Judge); err != nil {
			continue
		}
		for key, sv := range v.Cells {
			if pinned := v.Evidence.Cells[key]; pinned != "" && filepath.IsLocal(key) {
				cell, err := os.ReadFile(filepath.Join(dir, record.CellsDir, key, record.EventsFile))
				if err != nil || record.HashBytes(cell) != pinned {
					continue
				}
			}
			cj := CellJudgment{Judge: v.Judge + "@" + v.Version, Verdict: sv.Verdict, Passed: judge.Passed(sv.Verdict), Because: sv.Because}
			if was, ok := out[key]; ok && !was.Passed {
				continue
			}
			out[key] = cj
		}
	}
	return out
}

// CellVerdictLines says what a matrix run's judge said of a cell, for the
// cell's own record, when the cell sits under a matrix run.
func CellVerdictLines(dir string) []string {
	parent := filepath.Dir(filepath.Dir(dir))
	if filepath.Base(filepath.Dir(dir)) != record.CellsDir {
		return nil
	}
	cj, ok := CensusVerdicts(parent)[filepath.Base(dir)]
	if !ok {
		return nil
	}
	lines := []string{cj.Judge + " " + cj.Verdict + ", judged as a cell of " + filepath.Base(parent)}
	return append(lines, cj.Because...)
}

// AttentionWord is what the record itself says went wrong: the failing
// judge's verdict, or the status a broken measurement recorded.
func AttentionWord(r browse.Run) string {
	for _, v := range r.Verdicts {
		if v.Current && v.Shipped && !v.Passed {
			return v.Verdict
		}
	}
	return r.Status
}
