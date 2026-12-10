package webui

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jmurray2011/testease/internal/launch"
)

// jobs is every command this server started, for as long as it runs. They
// are not remembered across restarts: what a run did is in its record.
type jobs struct {
	mu   sync.Mutex
	next int
	all  []*webJob
}

type webJob struct {
	ID      string
	Title   string
	Kind    string
	Args    []string
	Started time.Time
	// Record is the record a judge job reads; a run names its own once it
	// has started.
	Record string
	// By is who started it, on a server people sign in to.
	By  string
	job *launch.Job
}

func newJobs() *jobs { return &jobs{} }

func (js *jobs) add(j *webJob) {
	js.mu.Lock()
	defer js.mu.Unlock()
	js.next++
	j.ID = strconv.Itoa(js.next)
	js.all = append(js.all, j)
}

func (js *jobs) get(id string) *webJob {
	js.mu.Lock()
	defer js.mu.Unlock()
	for _, j := range js.all {
		if j.ID == id {
			return j
		}
	}
	return nil
}

func (js *jobs) list() []*webJob {
	js.mu.Lock()
	defer js.mu.Unlock()
	return append([]*webJob(nil), js.all...)
}

// jobRequest is what a page asks to start.
type jobRequest struct {
	Kind     string            `json:"kind"` // run, doctor or judge
	Scenario string            `json:"scenario"`
	Params   map[string]string `json:"params"`
	Matrix   map[string]string `json:"matrix"`
	Target   string            `json:"target"`
	Keep     bool              `json:"keep"`
	Extra    string            `json:"extra"`
	// Path is the record a judge job judges.
	Path string `json:"path"`
	// Inputs binds each of the scenario's inputs to an upload in the
	// library, as name@sha256:<hex>.
	Inputs map[string]string `json:"inputs"`
}

type jobView struct {
	ID       string        `json:"id"`
	Title    string        `json:"title"`
	Kind     string        `json:"kind"`
	Command  string        `json:"command"`
	Started  string        `json:"started"`
	By       string        `json:"by,omitempty"`
	Done     bool          `json:"done"`
	Stopping bool          `json:"stopping"`
	Exit     int           `json:"exit"`
	Status   string        `json:"status"`
	RunID    string        `json:"run_id,omitempty"`
	Record   string        `json:"record,omitempty"`
	Steps    []launch.Step `json:"steps"`
	Log      string        `json:"log"`
}

func (s *Server) view(j *webJob, full bool) jobView {
	st := j.job.State()
	v := jobView{
		ID: j.ID, Title: j.Title, Kind: j.Kind, Command: "testease " + strings.Join(j.Args, " "),
		Started: j.Started.UTC().Format(time.RFC3339), By: j.By, Done: st.Done, Stopping: st.Stopping,
		Exit: st.Exit, Status: st.Status, RunID: st.RunID, Record: j.Record, Steps: []launch.Step{},
	}
	if v.Record == "" && st.RunID != "" {
		if _, err := s.recordDir(st.RunID); err == nil {
			v.Record = st.RunID
		}
	}
	if full {
		v.Steps = append(v.Steps, st.Steps...)
		v.Log = st.Log
	}
	return v
}

func (s *Server) listJobs(w http.ResponseWriter, _ *http.Request) {
	all := s.jobs.list()
	out := make([]jobView, 0, len(all))
	// Newest first.
	for i := len(all) - 1; i >= 0; i-- {
		out = append(out, s.view(all[i], false))
	}
	writeJSON(w, out)
}

func (s *Server) getJob(w http.ResponseWriter, r *http.Request) {
	j := s.jobs.get(r.PathValue("id"))
	if j == nil {
		fail(w, http.StatusNotFound, errors.New("no such job"))
		return
	}
	writeJSON(w, s.view(j, true))
}

func (s *Server) stopJob(w http.ResponseWriter, r *http.Request) {
	j := s.jobs.get(r.PathValue("id"))
	if j == nil {
		fail(w, http.StatusNotFound, errors.New("no such job"))
		return
	}
	if !personOf(r.Context()).may(permissionFor(j.Kind)) {
		fail(w, http.StatusForbidden, errors.New("your account may not stop this"))
		return
	}
	if err := j.job.Stop(); err != nil {
		fail(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, s.view(j, false))
}

// args builds the command a request asks for: the same flags a person would
// type, so the run's record is the same as one started at a terminal.
func (s *Server) args(ctx context.Context, req jobRequest) (title string, args []string, err error) {
	switch req.Kind {
	case "judge":
		dir, err := s.recordDir(req.Path)
		if err != nil {
			return "", nil, err
		}
		return "Judge " + req.Path, launch.JudgeArgs(s.RunsDir, dir), nil
	case "run", "doctor":
		if s.ScenarioRoot == "" {
			return "", nil, errors.New("no scenario root: start the server with --scenario-root or TESTEASE_SCENARIO_ROOT")
		}
		if req.Scenario == "" || strings.ContainsAny(req.Scenario, `/\`) || req.Scenario == ".." {
			return "", nil, fmt.Errorf("%q is not a scenario name", req.Scenario)
		}
		// A run starts from what is in S3 now, not what was pulled a while ago.
		root := s.ScenarioRoot
		if s.Scenarios != nil {
			if err := s.pullScenarios(ctx, true); err != nil {
				return "", nil, err
			}
			if root, err = s.snapshot(req.Scenario); err != nil {
				return "", nil, err
			}
		}
		r := launch.Request{
			RunsDir: s.RunsDir, ScenarioRoot: root, Scenario: req.Scenario,
			Params: req.Params, Matrix: req.Matrix, Target: req.Target, Keep: req.Keep, Extra: req.Extra,
		}
		title = "Run " + req.Scenario
		if req.Kind == "doctor" {
			title = "Doctor " + req.Scenario
			args, err = launch.DoctorArgs(r)
		} else {
			args, err = launch.RunArgs(r)
		}
		if err != nil {
			return "", nil, err
		}
		bundle, err := s.bundleFor(ctx, req.Inputs)
		if err != nil {
			return "", nil, err
		}
		if bundle != "" {
			args = append(args, "--input-bundle", bundle)
		}
		return title, append(args, s.awsFlags()...), nil
	default:
		return "", nil, fmt.Errorf("unknown job kind %q", req.Kind)
	}
}

func (s *Server) startJob(w http.ResponseWriter, r *http.Request) {
	var req jobRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
		fail(w, http.StatusBadRequest, fmt.Errorf("read request: %w", err))
		return
	}
	who := personOf(r.Context())
	if !who.may(permissionFor(req.Kind)) {
		fail(w, http.StatusForbidden, fmt.Errorf("your account may not %s here: ask to be made an operator", map[bool]string{true: "judge", false: "start runs"}[req.Kind == "judge"]))
		return
	}
	if s.Testease == "" {
		fail(w, http.StatusPreconditionFailed, errors.New("no testease binary to start runs with"))
		return
	}
	title, args, err := s.args(r.Context(), req)
	if err != nil {
		fail(w, http.StatusBadRequest, err)
		return
	}
	j := &webJob{Title: title, Kind: req.Kind, Args: args, Started: time.Now(), By: who.Email}
	if req.Kind == "judge" {
		j.Record = req.Path
	}
	j.job, err = launch.Start(s.Testease, args, launch.Env(os.Environ()), func() {})
	if err != nil {
		fail(w, http.StatusInternalServerError, err)
		return
	}
	s.jobs.add(j)
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	_ = json.NewEncoder(w).Encode(s.view(j, false))
}

// StopJobs asks every command still running to stop, the way Ctrl+C does,
// and waits for them until ctx ends. A run stopped this way closes its record
// interrupted and releases its targets; one cut off when the server exits
// would leave its record unfinished and its targets standing.
func (s *Server) StopJobs(ctx context.Context) {
	if s.jobs == nil {
		return
	}
	var running []*webJob
	for _, j := range s.jobs.list() {
		if !j.job.State().Done {
			running = append(running, j)
			_ = j.job.Stop()
		}
	}
	for _, j := range running {
		select {
		case <-j.job.Exited():
		case <-ctx.Done():
			return
		}
	}
}

// Running is how many commands this server started are still going.
func (s *Server) Running() int {
	if s.jobs == nil {
		return 0
	}
	n := 0
	for _, j := range s.jobs.list() {
		if !j.job.State().Done {
			n++
		}
	}
	return n
}

// awsFlags names the server's AWS account on every run and doctor it starts,
// so the inputs it lists are the ones the run can fetch.
func (s *Server) awsFlags() []string {
	var out []string
	if s.AWSProfile != "" {
		out = append(out, "--aws-profile", s.AWSProfile)
	}
	if s.AWSRegion != "" {
		out = append(out, "--aws-region", s.AWSRegion)
	}
	return out
}
