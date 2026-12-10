package launch

import (
	"fmt"
	"sort"
	"strings"
)

// Request is what a person asked a run or a doctor for. It lives as long
// as the form it was typed into: nothing in it is remembered, because what
// changes a measurement is typed each time, as on the command line.
type Request struct {
	RunsDir, ScenarioRoot, Scenario string
	// Params are k=v; Matrix is k=v1,v2 for an axis. An empty value is the
	// scenario's own default and is not passed.
	Params map[string]string
	Matrix map[string]string
	Target string
	Keep   bool
	// Extra is more flags, one a line, passed as typed.
	Extra string
}

func (r Request) common(verb string) ([]string, error) {
	args := []string{"--runs-dir", r.RunsDir, "--scenario-root", r.ScenarioRoot, verb, r.Scenario}
	if verb == "run" {
		args = append(args, "--output", "json", "--progress", "json")
	}
	for _, k := range sortedKeys(r.Params) {
		if v := strings.TrimSpace(r.Params[k]); v != "" {
			args = append(args, "--param", k+"="+v)
		}
	}
	for _, k := range sortedKeys(r.Matrix) {
		if v := strings.TrimSpace(r.Matrix[k]); v != "" {
			args = append(args, "--matrix", k+"="+v)
		}
	}
	if t := strings.TrimSpace(r.Target); t != "" {
		args = append(args, "--target", t)
	}
	return args, nil
}

// ExtraFlags is the ExtraFlags flags, one a line. There is no shell: a line is one
// argument exactly as typed, and one that is not a flag is refused rather
// than guessed at.
func (r Request) ExtraFlags() ([]string, error) {
	var out []string
	for _, line := range strings.Split(r.Extra, "\n") {
		line = strings.TrimSpace(strings.TrimSuffix(line, "\r"))
		if line == "" {
			continue
		}
		if !strings.HasPrefix(line, "-") {
			return nil, fmt.Errorf("%q is not a flag: put one flag a line, like --docker-context=remote", line)
		}
		out = append(out, line)
	}
	return out, nil
}

func RunArgs(r Request) ([]string, error) {
	args, err := r.common("run")
	if err != nil {
		return nil, err
	}
	if r.Keep {
		args = append(args, "--keep")
	}
	extra, err := r.ExtraFlags()
	if err != nil {
		return nil, err
	}
	return append(args, extra...), nil
}

// DoctorArgs asks doctor about the run the form describes. --keep is a run's
// alone, and doctor reports in text.
func DoctorArgs(r Request) ([]string, error) {
	args, err := r.common("doctor")
	if err != nil {
		return nil, err
	}
	extra, err := r.ExtraFlags()
	if err != nil {
		return nil, err
	}
	return append(args, extra...), nil
}

func sortedKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// JudgeArgs reads a saved record again. With no --judge, testease uses the
// judge the record names, and judging alone never moves a baseline.
func JudgeArgs(runsDir, record string) []string {
	return []string{"--runs-dir", runsDir, "judge", record}
}

func WithScenarioRoot(runsDir, scenarioRoot string) []string {
	args := []string{"--runs-dir", runsDir}
	if scenarioRoot != "" {
		args = append(args, "--scenario-root", scenarioRoot)
	}
	return args
}
