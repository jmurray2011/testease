package main

import (
	"fmt"
	"sort"

	"github.com/jmurray2011/testease/internal/browse"
	"github.com/jmurray2011/testease/internal/readout"
	"github.com/jmurray2011/testease/internal/record"
)

// statusKind picks a status pill's colours. A status is what was measured, not
// a conclusion, so only the statuses that say the measurement itself went
// wrong are marked.
func statusKind(status string) pillKind {
	switch status {
	case string(record.StatusProbeFail), string(record.StatusInfraFail), browse.Unreadable:
		return pillBad
	case readout.StatusRunning:
		return pillActive
	default:
		return pillNeutral
	}
}

func verdictKind(v browse.Verdict) pillKind {
	switch {
	case !v.Current || !v.Shipped:
		return pillNeutral
	case v.Passed:
		return pillGood
	default:
		return pillBad
	}
}

// verdictSummary is the listing's verdict column: the record's own verdicts
// first, then any reached over earlier events.
func verdictSummary(vs []browse.Verdict) (string, pillKind) {
	if len(vs) == 0 {
		return "not judged", pillNeutral
	}
	ordered := append([]browse.Verdict(nil), vs...)
	sort.SliceStable(ordered, func(i, j int) bool { return ordered[i].Current && !ordered[j].Current })
	text := readout.VerdictLine(ordered[0])
	if len(ordered) > 1 {
		text += fmt.Sprintf(" · +%d", len(ordered)-1)
	}
	return text, verdictKind(ordered[0])
}
