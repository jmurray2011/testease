package readout

import (
	"fmt"
	"io"
	"os"
	"regexp"
	"sort"
	"strings"

	"github.com/jmurray2011/testease/internal/browse"
	"github.com/jmurray2011/testease/internal/record"
)

// StatusRunning is shown for a record whose writer still holds it. It is not a
// status the record carries: it is what the lock says right now.
const StatusRunning = "running"

// StatusOf is what the run measured, or, for a record that has not closed,
// whether something is still writing it.
func StatusOf(r browse.Run) string {
	if r.Status == string(record.StatusUnfinished) {
		if held, err := record.WriterLocked(r.Dir); err == nil && held {
			return StatusRunning
		}
	}
	return r.Status
}

func VerdictName(v browse.Verdict) string {
	return v.Judge + "@" + v.Version
}

// VerdictLine is one verdict as a listing shows it. A verdict over other bytes
// is not this record's verdict and says so.
func VerdictLine(v browse.Verdict) string {
	line := VerdictName(v) + " " + v.Verdict
	if !v.Current {
		line += ", over earlier events"
	}
	return line
}

// FateText says what became of a target in words. An intent to release with no
// Outcome after it means the release was started and nobody recorded how it
// ended, which is not the same as released.
func FateText(action string) string {
	switch action {
	case "released":
		return "released"
	case "retained":
		return "kept"
	case "retain-failed":
		return "kept after failure"
	case "release-intended":
		return "release started, outcome not recorded"
	case "":
		return "not recorded"
	default:
		return action
	}
}

func FatesText(targets []browse.Target) string {
	if len(targets) == 0 {
		return "—"
	}
	seen := map[string]bool{}
	var fates []string
	for _, t := range targets {
		f := FateText(t.Fate)
		if !seen[f] {
			seen[f] = true
			fates = append(fates, f)
		}
	}
	return strings.Join(fates, ", ")
}

func MeasuredText(r browse.Run) string {
	switch {
	case r.Cells > 0:
		return Plural(r.Cells, "cell")
	case r.Status == browse.Unreadable:
		return "—"
	default:
		return Plural(r.Steps, "step")
	}
}

func Plural(n int, noun string) string {
	if n == 1 {
		return fmt.Sprintf("1 %s", noun)
	}
	for _, end := range []string{"ch", "sh", "s", "x"} {
		if strings.HasSuffix(noun, end) {
			return fmt.Sprintf("%d %ses", n, noun)
		}
	}
	return fmt.Sprintf("%d %ss", n, noun)
}

// stamp finds the UTC timestamp a run id carries by contract, so records sort
// by when they were taken whatever scenario they belong to. A batch's named
// run carries a suffix after it.
var stamp = regexp.MustCompile(`\d{8}T\d{6}Z`)

func TakenAt(runID string) string {
	return stamp.FindString(runID)
}

func StepStatus(s browse.Step) string {
	if s.Status == "" {
		return "no outcome"
	}
	return s.Status
}

// ReadTail reads the end of a file, from the first whole line inside the last
// limit bytes, and says when it has left the start out.
func ReadTail(path string, limit int64) string {
	f, err := os.Open(path)
	if err != nil {
		return fmt.Sprintf("(could not read: %v)", err)
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return fmt.Sprintf("(could not read: %v)", err)
	}
	size := info.Size()
	if size <= limit {
		body, err := io.ReadAll(f)
		if err != nil {
			return fmt.Sprintf("(could not read: %v)", err)
		}
		return string(body)
	}
	if _, err := f.Seek(size-limit, io.SeekStart); err != nil {
		return fmt.Sprintf("(could not read: %v)", err)
	}
	body, err := io.ReadAll(f)
	if err != nil {
		return fmt.Sprintf("(could not read: %v)", err)
	}
	if nl := strings.IndexByte(string(body), '\n'); nl >= 0 && nl+1 < len(body) {
		body = body[nl+1:]
	}
	return fmt.Sprintf("… showing the last %s of %s. The full file is in the record folder.\n%s",
		ByteSize(int64(len(body))), ByteSize(size), body)
}

func ByteSize(n int64) string {
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1f KB", float64(n)/(1<<10))
	default:
		return fmt.Sprintf("%d bytes", n)
	}
}

func ShortHash(h string) string {
	const prefix = "sha256:"
	if !strings.HasPrefix(h, prefix) || len(h) < len(prefix)+12 {
		return OrDash(h)
	}
	digest := h[len(prefix):]
	return prefix + digest[:4] + "…" + digest[len(digest)-4:]
}

func OrDash(s string) string {
	if s == "" {
		return "—"
	}
	return s
}

// Seconds is a duration as a person reads it.
func Seconds(s float64) string {
	switch {
	case s < 10:
		return fmt.Sprintf("%.1f s", s)
	case s < 120:
		return fmt.Sprintf("%.0f s", s)
	default:
		return fmt.Sprintf("%dm%02ds", int(s)/60, int(s)%60)
	}
}

func Shorten(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n-1]) + "…"
}

// OrderVerdicts puts the record's own verdicts first, then any reached over
// earlier events.
func OrderVerdicts(vs []browse.Verdict) []browse.Verdict {
	ordered := append([]browse.Verdict(nil), vs...)
	sort.SliceStable(ordered, func(i, j int) bool { return ordered[i].Current && !ordered[j].Current })
	return ordered
}

// VerdictText is the listing's verdict column: the record's own verdict
// first, and how many more there are.
func VerdictText(vs []browse.Verdict) string {
	if len(vs) == 0 {
		return "not judged"
	}
	ordered := OrderVerdicts(vs)
	text := VerdictLine(ordered[0])
	if len(ordered) > 1 {
		text += fmt.Sprintf(" · +%d", len(ordered)-1)
	}
	return text
}
