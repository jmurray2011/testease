package webui

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/jmurray2011/testease/internal/library"
	"github.com/jmurray2011/testease/internal/scenario"
)

// A scenario edited on a page is checked the way a run loads it before
// anything on disk changes, and the version it replaced is kept.

func editing(t *testing.T) *Server {
	t.Helper()
	s, _ := serve(t)
	s.ScenarioRoot = t.TempDir()
	return s
}

func saveFile(t *testing.T, s *Server, req saveRequest) (int, string) {
	t.Helper()
	body, _ := json.Marshal(req)
	rec := post(t, s.Handler(), "/api/scenario-files", string(body))
	return rec.Code, rec.Body.String()
}

func filesOf(t *testing.T, s *Server, name string) map[string]scenarioFile {
	t.Helper()
	out := map[string]scenarioFile{}
	for _, f := range decode[[]scenarioFile](t, get(t, s, "/api/scenario-files?name="+name)) {
		out[f.Path] = f
	}
	return out
}

func TestANewScenarioLoadsAsARunWouldLoadIt(t *testing.T) {
	s := editing(t)
	if code, body := saveFile(t, s, saveRequest{Name: "disk-check", Create: true}); code != http.StatusCreated {
		t.Fatalf("create: %d %s", code, body)
	}
	if _, err := scenario.Load(filepath.Join(s.ScenarioRoot, "disk-check")); err != nil {
		t.Fatalf("the new scenario does not load: %v", err)
	}
	files := filesOf(t, s, "disk-check")
	if _, ok := files["probes/check.sh"]; !ok || len(files) != 2 {
		t.Errorf("files = %v", files)
	}
	// Windows has no executable bit to look at.
	if info, err := os.Stat(filepath.Join(s.ScenarioRoot, "disk-check", "probes", "check.sh")); err != nil || (runtime.GOOS != "windows" && info.Mode().Perm()&0o100 == 0) {
		t.Errorf("probe is not executable: %v %v", info, err)
	}
	if code, _ := saveFile(t, s, saveRequest{Name: "disk-check", Create: true}); code != http.StatusConflict {
		t.Errorf("created twice: %d", code)
	}
	if v := decode[map[string]any](t, get(t, s, "/api/scenarios")); len(v["scenarios"].([]any)) != 1 {
		t.Errorf("the history folder was listed as a scenario: %v", v)
	}
}

func TestAnEditThatDoesNotLoadChangesNothing(t *testing.T) {
	s := editing(t)
	saveFile(t, s, saveRequest{Name: "disk-check", Create: true})
	manifest := filesOf(t, s, "disk-check")[scenario.File]

	for name, content := range map[string]string{
		"bad yaml":      "schema: 1\nname: [",
		"unknown field": manifest.Content + "retries: 3\n",
		"missing probe": strings.Replace(manifest.Content, "probes/check.sh", "probes/gone.sh", 1),
		"other name":    strings.Replace(manifest.Content, "name: disk-check", "name: other", 1),
	} {
		code, body := saveFile(t, s, saveRequest{Name: "disk-check", Path: scenario.File, Content: content, Base: manifest.Hash})
		if code != http.StatusUnprocessableEntity {
			t.Errorf("%s: %d %s", name, code, body)
		}
		if strings.Contains(body, os.TempDir()) {
			t.Errorf("%s: the error names the scratch copy: %s", name, body)
		}
	}
	if now := filesOf(t, s, "disk-check")[scenario.File]; now.Hash != manifest.Hash {
		t.Error("a refused edit changed the file")
	}
}

func TestASaveKeepsWhatItReplacedAndRefusesAStaleBase(t *testing.T) {
	s := editing(t)
	saveFile(t, s, saveRequest{Name: "disk-check", Create: true})
	old := filesOf(t, s, "disk-check")[scenario.File]
	edited := strings.Replace(old.Content, "timeout: 60s", "timeout: 90s", 1)

	if code, body := saveFile(t, s, saveRequest{Name: "disk-check", Path: scenario.File, Content: edited, Base: old.Hash}); code != http.StatusCreated {
		t.Fatalf("save: %d %s", code, body)
	}
	// Someone who opened the old version cannot overwrite the new one.
	if code, _ := saveFile(t, s, saveRequest{Name: "disk-check", Path: scenario.File, Content: old.Content, Base: old.Hash}); code != http.StatusConflict {
		t.Errorf("stale save: %d", code)
	}
	history := decode[[]version](t, get(t, s, "/api/scenario-history?name=disk-check"))
	if len(history) != 2 || !history[0].Latest || history[1].Latest || history[1].SHA256 != old.Hash || history[1].ID == "" {
		t.Fatalf("history = %+v", history)
	}
	got := decode[map[string]string](t, get(t, s, "/api/scenario-version?name=disk-check&path=scenario.yaml&id="+history[1].ID))
	if got["content"] != old.Content {
		t.Errorf("old version = %q", got["content"])
	}
	if rec := get(t, s, "/api/scenario-version?name=disk-check&path=scenario.yaml&id=other/../../x"); rec.Code != http.StatusBadRequest {
		t.Errorf("version outside the history: %d", rec.Code)
	}

	// A new probe file is fine; one outside the scenario is not.
	if code, body := saveFile(t, s, saveRequest{Name: "disk-check", Path: "probes/extra.sh", Content: "#!/bin/bash\n"}); code != http.StatusCreated {
		t.Errorf("new probe: %d %s", code, body)
	}
	for _, p := range []string{"../escape.sh", "/etc/passwd", "probes/../../x", ".hidden", "probes/.x", "", "C:/x", "c:x", "//server/share/x"} {
		if code, _ := saveFile(t, s, saveRequest{Name: "disk-check", Path: p, Content: "x"}); code != http.StatusBadRequest {
			t.Errorf("path %q: %d", p, code)
		}
	}
	for _, n := range []string{"../x", ".testease-history", "a/b"} {
		if code, _ := saveFile(t, s, saveRequest{Name: n, Path: scenario.File, Content: "x"}); code != http.StatusBadRequest {
			t.Errorf("name %q: %d", n, code)
		}
	}
}

func TestScenariosKeptInS3AreSavedThereAndRunFromAFrozenCopy(t *testing.T) {
	s, _ := serve(t)
	folder := &library.Folder{Dir: t.TempDir()}
	sc, err := library.NewScenarios("s3://team/testease/scenarios", folder)
	if err != nil {
		t.Fatal(err)
	}
	s.Scenarios = sc
	s.ScenarioRoot = filepath.Join(s.RunsDir, ".testease-web", "scenarios")

	if code, body := saveFile(t, s, saveRequest{Name: "disk-check", Create: true}); code != http.StatusCreated {
		t.Fatalf("create: %d %s", code, body)
	}
	// It is in the bucket, not only on this server.
	if _, err := os.Stat(filepath.Join(folder.Dir, "team", "testease", "scenarios", "disk-check", "probes", "check.sh")); err != nil {
		t.Fatal(err)
	}
	old := filesOf(t, s, "disk-check")[scenario.File]
	edited := strings.Replace(old.Content, "timeout: 60s", "timeout: 90s", 1)
	if code, body := saveFile(t, s, saveRequest{Name: "disk-check", Path: scenario.File, Content: edited, Base: old.Hash}); code != http.StatusCreated {
		t.Fatalf("save: %d %s", code, body)
	}
	if code, _ := saveFile(t, s, saveRequest{Name: "disk-check", Path: scenario.File, Content: old.Content, Base: old.Hash}); code != http.StatusConflict {
		t.Errorf("stale save: %d", code)
	}
	history := decode[[]version](t, get(t, s, "/api/scenario-history?name=disk-check&path=scenario.yaml"))
	var manifests []version
	for _, v := range history {
		if v.Path == scenario.File {
			manifests = append(manifests, v)
		}
	}
	if len(manifests) != 2 || !manifests[0].Latest || manifests[1].ID == "" {
		t.Fatalf("history = %+v", history)
	}
	got := decode[map[string]string](t, get(t, s, "/api/scenario-version?name=disk-check&path=scenario.yaml&id="+manifests[1].ID))
	if got["content"] != old.Content {
		t.Errorf("old version = %q", got["content"])
	}

	// A run reads a frozen copy, so a later save cannot change it mid-run.
	_, args, err := s.args(context.Background(), jobRequest{Kind: "run", Scenario: "disk-check"})
	if err != nil {
		t.Fatal(err)
	}
	root := args[3]
	if !strings.Contains(root, filepath.Join(".testease-web", "snapshots")) {
		t.Fatalf("run reads %s", root)
	}
	body, err := os.ReadFile(filepath.Join(root, "disk-check", scenario.File))
	if err != nil || string(body) != edited {
		t.Errorf("snapshot holds %q, %v", body, err)
	}
	if list := decode[map[string]any](t, get(t, s, "/api/scenarios")); list["root"] != "s3://team/testease/scenarios/" {
		t.Errorf("root = %v", list["root"])
	}
}
