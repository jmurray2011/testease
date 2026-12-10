package readout

import (
	"sort"

	"github.com/jmurray2011/testease/internal/browse"
	"github.com/jmurray2011/testease/internal/record"
)

// Outcome is what one run comes to in a scenario's history. Only a verdict
// says passed or failed; the rest say why there is no verdict to show.
type Outcome int

const (
	Unjudged   Outcome = iota // measured, and no shipped judge's verdict stands over it
	Passed                    // every current shipped verdict passed
	Failed                    // a current shipped verdict did not pass
	Broken                    // the measurement itself went wrong
	Incomplete                // stopped, or still being written
)

func (o Outcome) String() string {
	return [...]string{"not judged", "passed", "failed", "measurement broke", "did not finish"}[o]
}

// OutcomeOf reads a run's outcome. A verdict over earlier events, or one from
// an external judge whose pass set is its caller's to say, is not counted.
func OutcomeOf(r browse.Run) Outcome {
	switch r.Status {
	case string(record.StatusProbeFail), string(record.StatusInfraFail), browse.Unreadable:
		return Broken
	case string(record.StatusInterrupted), string(record.StatusUnfinished):
		return Incomplete
	}
	result := Unjudged
	for _, v := range r.Verdicts {
		if !v.Current || !v.Shipped {
			continue
		}
		if !v.Passed {
			return Failed
		}
		result = Passed
	}
	return result
}

// HistoryLength is how many runs a scenario's strip shows.
const HistoryLength = 20

type HistoryPoint struct {
	RunID, Dir string
	Outcome    Outcome
}

// ScenarioHistory is one scenario's runs, oldest first, with counts over all
// of them.
type ScenarioHistory struct {
	Scenario       string
	Points         []HistoryPoint // the newest historyLength runs
	Runs           int
	Judged, Passed int
	Changes        int    // judged outcomes that differ from the judged run before
	Last           string // when the newest run was taken, as its run id says
}

// PassRate is the share of judged runs that passed; ok is false when nothing
// was judged, because no rate is not a rate of zero.
func (h ScenarioHistory) PassRate() (rate float64, ok bool) {
	if h.Judged == 0 {
		return 0, false
	}
	return float64(h.Passed) / float64(h.Judged), true
}

// Flakiness is the share of chances a judged outcome had to change that it
// took: 0 is steady, 1 flips every time.
func (h ScenarioHistory) Flakiness() float64 {
	if h.Judged < 2 {
		return 0
	}
	return float64(h.Changes) / float64(h.Judged-1)
}

// Histories groups runs by scenario, the scenario run most recently first.
func Histories(runs []browse.Run) []ScenarioHistory {
	ordered := append([]browse.Run(nil), runs...)
	sort.SliceStable(ordered, func(i, j int) bool {
		a, b := TakenAt(ordered[i].RunID), TakenAt(ordered[j].RunID)
		if a != b {
			return a < b
		}
		return ordered[i].RunID < ordered[j].RunID
	})
	byName := map[string]*ScenarioHistory{}
	var names []string
	last := map[string]Outcome{}
	for _, r := range ordered {
		h, ok := byName[r.Scenario]
		if !ok {
			h = &ScenarioHistory{Scenario: r.Scenario}
			byName[r.Scenario] = h
			names = append(names, r.Scenario)
		}
		o := OutcomeOf(r)
		h.Runs++
		h.Points = append(h.Points, HistoryPoint{RunID: r.RunID, Dir: r.Dir, Outcome: o})
		if len(h.Points) > HistoryLength {
			h.Points = h.Points[1:]
		}
		if at := TakenAt(r.RunID); at != "" {
			h.Last = at
		}
		if o == Passed || o == Failed {
			h.Judged++
			if o == Passed {
				h.Passed++
			}
			if prev, seen := last[r.Scenario]; seen && prev != o {
				h.Changes++
			}
			last[r.Scenario] = o
		}
	}
	out := make([]ScenarioHistory, 0, len(names))
	for _, n := range names {
		out = append(out, *byName[n])
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Last > out[j].Last })
	return out
}
