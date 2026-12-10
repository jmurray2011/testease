package webui

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jmurray2011/testease/internal/judge"
	"github.com/jmurray2011/testease/internal/record"
)

// The web interface reads records the way every other view does, and it
// answers only its own pages: a request from another site, or for a file
// outside the runs directory, is refused whatever it asks for.

const runID = "install-check-20261123T171533Z"

func emit(t *testing.T, w *record.Writer, kind record.Kind, step int, data any) {
	t.Helper()
	if _, err := w.Emit(kind, step, data); err != nil {
		t.Fatalf("Emit %s: %v", kind, err)
	}
}

// installCheck writes a two-step record whose second step broke, with its
// first step's output on disk, and judges it.
func installCheck(t *testing.T, runs string) string {
	t.Helper()
	dir := filepath.Join(runs, runID)
	w, err := record.Open(dir)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	emit(t, w, record.KindRunStarted, 0, record.RunStarted{
		RunID:    runID,
		Scenario: record.ScenarioRef{Name: "install-check", Hash: "sha256:abc"},
		Tool:     record.ToolRef{Version: "0.9.2", Commit: "c0ffee"},
		Driver:   record.DriverManifest,
		Params:   map[string]string{"version": "1.2.3", "admin_password": "hunter2"},
		Host:     record.HostRef{User: "josh", Hostname: "workstation"},
	})
	out, errPath := record.StepPaths(1, "install package")
	emit(t, w, record.KindStepStarted, 1, record.StepStarted{Label: "install package", Host: "app", Probe: "probes/install.sh"})
	emit(t, w, record.KindOperation, 1, record.Operation{RC: 0, DurationS: 3.5, Stdout: out, Stderr: errPath, Status: record.StatusMeasured})
	version := "1.2.3-1.el9"
	emit(t, w, record.KindFact, 1, record.Fact{Key: "package.version", Value: &version})
	emit(t, w, record.KindStepStarted, 2, record.StepStarted{Label: "check service", Host: "app", Probe: "probes/service.sh"})
	emit(t, w, record.KindOperation, 2, record.Operation{RC: 1, DurationS: 12.4, Status: record.StatusProbeFail})
	emit(t, w, record.KindRunFinished, 0, record.RunFinished{Status: record.StatusProbeFail, DurationS: 16})
	if err := w.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, out)), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, out), []byte("installed 1.2.3\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	body, err := os.ReadFile(filepath.Join(dir, record.EventsFile))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := judge.Save(dir, judge.Verdict{
		Schema: judge.Schema, Judge: "expect", Version: "3", Verdict: "regressed",
		JudgedAt: time.Date(2026, 11, 23, 17, 22, 0, 0, time.UTC),
		Evidence: judge.Evidence{Events: record.HashBytes(body)},
	}); err != nil {
		t.Fatalf("Save: %v", err)
	}
	return dir
}

func serve(t *testing.T) (*Server, string) {
	t.Helper()
	runs := t.TempDir()
	installCheck(t, runs)
	return &Server{RunsDir: runs}, runs
}

func get(t *testing.T, s *Server, target string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:7357"+target, nil)
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	return rec
}

func decode[T any](t *testing.T, rec *httptest.ResponseRecorder) T {
	t.Helper()
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body)
	}
	var v T
	if err := json.Unmarshal(rec.Body.Bytes(), &v); err != nil {
		t.Fatalf("decode: %v: %s", err, rec.Body)
	}
	return v
}

func TestTheRunsListSaysWhatEachRecordMeasuredAndWhatItsJudgeSaid(t *testing.T) {
	s, _ := serve(t)
	got := decode[struct {
		Runs []runRow `json:"runs"`
	}](t, get(t, s, "/api/runs"))
	if len(got.Runs) != 1 {
		t.Fatalf("runs = %+v", got.Runs)
	}
	r := got.Runs[0]
	if r.ID != runID || r.Path != runID || r.Status != "probe-fail" || r.StatusTone != toneBad {
		t.Errorf("row = %+v", r)
	}
	if r.Verdict != "expect@3 regressed" || r.VerdictTone != toneBad || r.Outcome != "measurement broke" {
		t.Errorf("verdict = %q (%s), outcome %q", r.Verdict, r.VerdictTone, r.Outcome)
	}
}

func TestARecordShowsItsStepsAndKeepsSecretsOffScreen(t *testing.T) {
	s, _ := serve(t)
	d := decode[detail](t, get(t, s, "/api/run?path="+runID))
	if len(d.Steps) != 2 || d.Steps[1].Tone != toneBad || d.Steps[0].Facts[0].Value != "1.2.3-1.el9" {
		t.Errorf("steps = %+v", d.Steps)
	}
	if d.Params["admin_password"] == "hunter2" || d.Params["version"] != "1.2.3" {
		t.Errorf("params = %v, want the password hidden", d.Params)
	}
	if d.Runner != "josh@workstation" || len(d.Verdicts) != 1 {
		t.Errorf("runner %q, verdicts %+v", d.Runner, d.Verdicts)
	}

	out := get(t, s, "/api/output?path="+runID+"&file="+d.Steps[0].Stdout)
	if out.Code != http.StatusOK || out.Body.String() != "installed 1.2.3\n" {
		t.Errorf("output %d %q", out.Code, out.Body)
	}
}

func TestNothingOutsideTheRunsDirectoryIsRead(t *testing.T) {
	s, runs := serve(t)
	if err := os.WriteFile(filepath.Join(filepath.Dir(runs), "secret.txt"), []byte("no"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, target := range []string{
		"/api/run?path=..",
		"/api/run?path=../" + filepath.Base(runs),
		"/api/run?path=" + filepath.ToSlash(filepath.Join(runs, runID)),
		"/api/output?path=" + runID + "&file=../../secret.txt",
		"/api/output?path=" + runID + "&file=" + filepath.ToSlash(filepath.Join(runs, "..", "secret.txt")),
	} {
		if rec := get(t, s, target); rec.Code == http.StatusOK {
			t.Errorf("%s answered: %q", target, rec.Body)
		}
	}
}

func TestOnlyItsOwnPagesAreAnswered(t *testing.T) {
	s, _ := serve(t)
	h := s.Handler()

	// DNS rebinding: another site's name pointed at this machine.
	req := httptest.NewRequest(http.MethodGet, "http://evil.example:7357/api/runs", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Errorf("foreign Host answered %d", rec.Code)
	}

	// A form on another site can post, but cannot add the header.
	body := `{"kind":"judge","path":"` + runID + `"}`
	req = httptest.NewRequest(http.MethodPost, "http://127.0.0.1:7357/api/jobs", strings.NewReader(body))
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Errorf("post without %s answered %d", changeHeader, rec.Code)
	}

	req = httptest.NewRequest(http.MethodPost, "http://127.0.0.1:7357/api/jobs", strings.NewReader(body))
	req.Header.Set(changeHeader, "1")
	req.Header.Set("Origin", "http://evil.example")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Errorf("cross-origin post answered %d", rec.Code)
	}

	for _, host := range []string{"localhost:7357", "127.0.0.1", "[::1]:80"} {
		if !loopbackHost(host) {
			t.Errorf("%s refused", host)
		}
	}
}

func TestTheServerListensOnlyOnThisMachine(t *testing.T) {
	for _, addr := range []string{"0.0.0.0:7357", ":7357", "192.0.2.4:80", "example.com:80"} {
		if CheckAddr(addr, false) == nil {
			t.Errorf("%s allowed without sign-in", addr)
		}
		if err := CheckAddr(addr, true); err != nil {
			t.Errorf("%s refused with sign-in: %v", addr, err)
		}
	}
	for _, addr := range []string{"127.0.0.1:7357", "localhost:0", "[::1]:7357"} {
		if err := CheckAddr(addr, false); err != nil {
			t.Errorf("%s: %v", addr, err)
		}
	}
}

func TestAJobIsTheCommandAPersonWouldType(t *testing.T) {
	s, runs := serve(t)
	s.ScenarioRoot = "/scenarios"

	_, args, err := s.args(context.Background(), jobRequest{Kind: "judge", Path: runID})
	if err != nil || strings.Join(args, " ") != "--runs-dir "+runs+" judge "+filepath.Join(runs, runID) {
		t.Errorf("judge args %v, %v", args, err)
	}
	_, args, err = s.args(context.Background(), jobRequest{Kind: "run", Scenario: "hello", Params: map[string]string{"image": "debian:12"}, Matrix: map[string]string{"size": "s,l"}})
	want := "--runs-dir " + runs + " --scenario-root /scenarios run hello --output json --progress json --param image=debian:12 --matrix size=s,l"
	if err != nil || strings.Join(args, " ") != want {
		t.Errorf("run args\n got %v, %v\nwant %s", args, err, want)
	}
	for _, bad := range []jobRequest{
		{Kind: "run", Scenario: "../etc"},
		{Kind: "run", Scenario: "a/b"},
		{Kind: "judge", Path: "../x"},
		{Kind: "rm"},
		{Kind: "run", Scenario: "hello", Extra: "not-a-flag"},
	} {
		if _, _, err := s.args(context.Background(), bad); err == nil {
			t.Errorf("%+v allowed", bad)
		}
	}
}

func TestCompareNeedsTwoRuns(t *testing.T) {
	s, _ := serve(t)
	if rec := get(t, s, "/api/compare?path="+runID); rec.Code != http.StatusBadRequest {
		t.Errorf("one run compared: %d", rec.Code)
	}
	v := decode[compareView](t, get(t, s, "/api/compare?path="+runID+"&path="+runID))
	if len(v.Runs) != 2 || len(v.In) == 0 || v.Out == nil {
		t.Errorf("compare = %+v", v)
	}
}

func TestThePagesAreServed(t *testing.T) {
	s, _ := serve(t)
	for _, p := range []string{"/", "/app.js", "/app.css", "/icon.svg"} {
		rec := get(t, s, p)
		if rec.Code != http.StatusOK || rec.Body.Len() == 0 {
			t.Errorf("%s: %d", p, rec.Code)
		}
		if csp := rec.Header().Get("Content-Security-Policy"); !strings.Contains(csp, "default-src 'self'") {
			t.Errorf("%s: CSP %q", p, csp)
		}
	}
}

// fakeEnv makes this test binary act as testease for a job a test starts.
const fakeEnv = "TESTEASE_WEBUI_FAKE"

func TestMain(m *testing.M) {
	switch os.Getenv(fakeEnv) {
	case "judge":
		fmt.Println(`{"status":"judged"}`)
		os.Exit(0)
	case "hang":
		// Stands for a run in flight: it ends when interrupted, as testease does.
		time.Sleep(time.Minute)
		os.Exit(12)
	}
	os.Exit(m.Run())
}

func post(t *testing.T, h http.Handler, target, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:7357"+target, strings.NewReader(body))
	req.Header.Set(changeHeader, "1")
	req.Header.Set("Origin", "http://127.0.0.1:7357")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestAJobStartedFromAPageIsFollowedToItsEnd(t *testing.T) {
	s, _ := serve(t)
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	s.Testease = self
	t.Setenv(fakeEnv, "judge")
	h := s.Handler()

	rec := post(t, h, "/api/jobs", `{"kind":"judge","path":"`+runID+`"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("start: %d %s", rec.Code, rec.Body)
	}
	var started jobView
	if err := json.Unmarshal(rec.Body.Bytes(), &started); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(20 * time.Second)
	for {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "http://127.0.0.1:7357/api/jobs/"+started.ID, nil))
		v := decode[jobView](t, rec)
		if v.Done {
			if v.Exit != 0 || v.Status != "judged" || v.Record != runID {
				t.Errorf("job = %+v", v)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("job never finished")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if s.Running() != 0 {
		t.Errorf("%d still running", s.Running())
	}
}

func TestStoppingTheServerStopsWhatItStarted(t *testing.T) {
	if os.PathSeparator == '\\' {
		t.Skip("the fake run does not read Ctrl+Break")
	}
	s, _ := serve(t)
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	s.Testease = self
	t.Setenv(fakeEnv, "hang")
	if rec := post(t, s.Handler(), "/api/jobs", `{"kind":"judge","path":"`+runID+`"}`); rec.Code != http.StatusCreated {
		t.Fatalf("start: %d %s", rec.Code, rec.Body)
	}
	if s.Running() != 1 {
		t.Fatalf("running = %d", s.Running())
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	s.StopJobs(ctx)
	if ctx.Err() != nil || s.Running() != 0 {
		t.Errorf("still running after stop: %d", s.Running())
	}
}
