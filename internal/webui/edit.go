package webui

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/jmurray2011/testease/internal/library"
	"github.com/jmurray2011/testease/internal/scenario"
	"github.com/jmurray2011/testease/internal/webauth"
)

// Scenarios are edited where they live, in the scenario root. Every save is
// checked first by loading the scenario exactly as a run would, so a page
// cannot leave behind a scenario that does not load. The file it replaced
// is kept under the root's .testease-history with who saved and when, so a
// bad edit can be put back. A record pins its scenario's hash either way, so
// old runs stay explainable whatever is edited later.

const (
	pullEvery    = 15 * time.Second
	historyDir   = ".testease-history"
	historyLog   = "log.jsonl"
	maxEditBytes = 512 << 10
)

var (
	scenarioName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,62}$`)
	editMu       sync.Mutex
)

type scenarioFile struct {
	Path    string `json:"path"`
	Size    int64  `json:"size"`
	Hash    string `json:"hash"`
	Content string `json:"content,omitempty"`
	// Binary files are listed but not edited here.
	Binary bool `json:"binary,omitempty"`
}

type change struct {
	At     time.Time `json:"at"`
	By     string    `json:"by,omitempty"`
	Path   string    `json:"path"`
	Before string    `json:"before,omitempty"` // hash, empty for a new file
	After  string    `json:"after"`
	// Kept is the replaced file's copy, relative to the history folder.
	Kept string `json:"kept,omitempty"`
}

func hashOf(b []byte) string {
	sum := sha256.Sum256(b)
	return "sha256:" + hex.EncodeToString(sum[:])
}

// scenarioDir is a scenario's folder, refusing any name that reaches out of
// the root.
func (s *Server) scenarioDir(name string) (string, error) {
	if s.ScenarioRoot == "" {
		return "", errors.New("no scenario root: start the server with --scenario-root or TESTEASE_SCENARIO_ROOT")
	}
	if !scenarioName.MatchString(name) {
		return "", fmt.Errorf("%q is not a scenario name: letters, digits, '.', '-' and '_'", name)
	}
	return filepath.Join(s.ScenarioRoot, name), nil
}

// cleanPath is a file inside a scenario, as a slash path with no way out.
func cleanPath(p string) (string, error) {
	p = strings.TrimSpace(strings.ReplaceAll(p, `\`, "/"))
	// path, not filepath: the path is a slash path on every platform, and
	// Windows would read //etc as a share.
	clean := path.Clean("/" + p)[1:]
	if clean == "" || clean != p || strings.HasPrefix(clean, ".") || strings.Contains(clean, "/.") || strings.Contains(clean, ":") {
		return "", fmt.Errorf("%q is not a file path inside the scenario", p)
	}
	return clean, nil
}

func looksBinary(b []byte) bool {
	return strings.ContainsRune(string(b[:min(len(b), 8000)]), 0)
}

func (s *Server) scenarioFiles(w http.ResponseWriter, r *http.Request) {
	dir, err := s.scenarioDir(r.URL.Query().Get("name"))
	if err != nil {
		fail(w, http.StatusBadRequest, err)
		return
	}
	if err := s.pullScenarios(r.Context(), false); err != nil {
		fail(w, http.StatusBadGateway, err)
		return
	}
	files := []scenarioFile{}
	err = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if strings.HasPrefix(d.Name(), ".") && p != dir {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		rel, _ := filepath.Rel(dir, p)
		body, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		f := scenarioFile{Path: filepath.ToSlash(rel), Size: int64(len(body)), Hash: hashOf(body)}
		if looksBinary(body) || len(body) > maxEditBytes {
			f.Binary = true
		} else {
			f.Content = string(body)
		}
		files = append(files, f)
		return nil
	})
	if errors.Is(err, fs.ErrNotExist) {
		fail(w, http.StatusNotFound, errors.New("no such scenario"))
		return
	}
	if err != nil {
		fail(w, http.StatusInternalServerError, err)
		return
	}
	sort.Slice(files, func(i, j int) bool {
		// The manifest first, then the rest in order.
		if (files[i].Path == scenario.File) != (files[j].Path == scenario.File) {
			return files[i].Path == scenario.File
		}
		return files[i].Path < files[j].Path
	})
	writeJSON(w, files)
}

type saveRequest struct {
	Name    string `json:"name"`
	Path    string `json:"path"`
	Content string `json:"content"`
	// Base is the hash of the file the editor started from, empty for a new
	// file. A save over a file someone else changed since is refused.
	Base string `json:"base"`
	// Create makes a new scenario from a starting manifest.
	Create bool `json:"create"`
}

func (s *Server) saveScenarioFile(w http.ResponseWriter, r *http.Request) {
	who := personOf(r.Context())
	if !who.may(webauth.Start) {
		fail(w, http.StatusForbidden, errors.New("your account may not edit scenarios here: ask to be made an operator"))
		return
	}
	var req saveRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2*maxEditBytes)).Decode(&req); err != nil {
		fail(w, http.StatusBadRequest, fmt.Errorf("read request: %w", err))
		return
	}
	dir, err := s.scenarioDir(req.Name)
	if err != nil {
		fail(w, http.StatusBadRequest, err)
		return
	}
	if req.Create {
		req.Path, req.Base = scenario.File, ""
		if req.Content == "" {
			req.Content = starter(req.Name)
		}
	}
	rel, err := cleanPath(req.Path)
	if err != nil {
		fail(w, http.StatusBadRequest, err)
		return
	}
	if len(req.Content) > maxEditBytes {
		fail(w, http.StatusBadRequest, fmt.Errorf("a file edited here is at most %d KiB", maxEditBytes>>10))
		return
	}

	editMu.Lock()
	defer editMu.Unlock()
	if err := s.pullScenarios(r.Context(), true); err != nil {
		fail(w, http.StatusBadGateway, err)
		return
	}

	// A folder with no manifest is not a scenario: S3 leaves empty folders
	// behind in the local copy when a scenario is removed.
	_, statErr := os.Stat(filepath.Join(dir, scenario.File))
	switch {
	case req.Create && statErr == nil:
		fail(w, http.StatusConflict, fmt.Errorf("a scenario called %s already exists", req.Name))
		return
	case !req.Create && statErr != nil:
		fail(w, http.StatusNotFound, errors.New("no such scenario"))
		return
	}

	target := filepath.Join(dir, filepath.FromSlash(rel))
	before, readErr := os.ReadFile(target)
	if readErr != nil && !errors.Is(readErr, fs.ErrNotExist) {
		fail(w, http.StatusInternalServerError, readErr)
		return
	}
	exists := readErr == nil
	switch {
	case exists && req.Base != hashOf(before):
		fail(w, http.StatusConflict, errors.New("someone changed this file since you opened it: reload it and make your change again"))
		return
	case !exists && req.Base != "":
		fail(w, http.StatusConflict, errors.New("this file was removed since you opened it"))
		return
	}
	content := []byte(req.Content)
	if exists && string(before) == req.Content {
		writeJSON(w, map[string]string{"hash": hashOf(content), "unchanged": "true"})
		return
	}

	// Check the scenario as a run would load it, with this file changed.
	if err := checkWith(dir, rel, content, req.Create); err != nil {
		fail(w, http.StatusUnprocessableEntity, err)
		return
	}

	if s.Scenarios != nil {
		s.saveToS3(w, r, req, rel, content)
		return
	}

	c := change{At: time.Now().UTC(), By: who.Email, Path: rel, After: hashOf(content)}
	if exists {
		c.Before = hashOf(before)
		c.Kept = filepath.ToSlash(filepath.Join(req.Name, c.At.Format("20060102T150405.000Z")+"-"+strings.ReplaceAll(rel, "/", "__")))
		if err := writeFile(filepath.Join(s.ScenarioRoot, historyDir, filepath.FromSlash(c.Kept)), before, 0o644); err != nil {
			fail(w, http.StatusInternalServerError, fmt.Errorf("keep the old version: %w", err))
			return
		}
	}
	if err := writeFile(target, content, modeFor(rel, target)); err != nil {
		fail(w, http.StatusInternalServerError, err)
		return
	}
	if req.Create {
		// A starting scenario needs the probe its manifest names.
		probe := filepath.Join(dir, "probes", "check.sh")
		if _, err := os.Stat(probe); err != nil && strings.Contains(req.Content, "probes/check.sh") {
			_ = writeFile(probe, []byte(starterProbe), 0o755)
		}
	}
	if err := appendLog(filepath.Join(s.ScenarioRoot, historyDir, req.Name, historyLog), c); err != nil {
		fail(w, http.StatusInternalServerError, fmt.Errorf("saved, but could not note who saved it: %w", err))
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	writeJSON(w, map[string]string{"hash": c.After})
}

// saveToS3 writes a checked file to S3, where scenarios live, and brings the
// local copy runs are started from up to date with it.
func (s *Server) saveToS3(w http.ResponseWriter, r *http.Request, req saveRequest, rel string, content []byte) {
	by := personOf(r.Context()).Email
	err := s.Scenarios.Put(r.Context(), req.Name, rel, content, req.Base, by)
	if errors.Is(err, library.ErrChanged) {
		fail(w, http.StatusConflict, err)
		return
	}
	if err != nil {
		fail(w, http.StatusBadGateway, err)
		return
	}
	if req.Create && strings.Contains(req.Content, "probes/check.sh") {
		if err := s.Scenarios.Put(r.Context(), req.Name, "probes/check.sh", []byte(starterProbe), "", by); err != nil && !errors.Is(err, library.ErrChanged) {
			fail(w, http.StatusBadGateway, err)
			return
		}
	}
	if err := s.pullScenarios(r.Context(), true); err != nil {
		fail(w, http.StatusBadGateway, fmt.Errorf("saved, but the local copy did not follow: %w", err))
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	writeJSON(w, map[string]string{"hash": hashOf(content)})
}

// pullScenarios brings the local copy up to date with S3, at most every
// pullEvery unless forced. Without S3 there is nothing to pull.
func (s *Server) pullScenarios(ctx context.Context, force bool) error {
	if s.Scenarios == nil {
		return nil
	}
	s.pullMu.Lock()
	defer s.pullMu.Unlock()
	if !force && time.Since(s.pulledAt) < pullEvery {
		return nil
	}
	if err := s.Scenarios.Pull(ctx, s.ScenarioRoot); err != nil {
		return err
	}
	s.pulledAt = time.Now()
	return nil
}

// snapshot is a scenario root holding a frozen copy of one scenario, named
// by its content. The local copy follows S3 and may change under a run that
// is still reading its probes; a snapshot never does.
func (s *Server) snapshot(name string) (string, error) {
	s.pullMu.Lock()
	defer s.pullMu.Unlock()
	src := filepath.Join(s.ScenarioRoot, name)
	h := sha256.New()
	err := filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return err
		}
		rel, _ := filepath.Rel(src, p)
		body, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		_, _ = fmt.Fprintf(h, "%s\x00%d\x00", filepath.ToSlash(rel), len(body))
		h.Write(body)
		return nil
	})
	if err != nil {
		return "", fmt.Errorf("no scenario %s: %w", name, err)
	}
	root := filepath.Join(s.RunsDir, ".testease-web", "snapshots", hex.EncodeToString(h.Sum(nil))[:16])
	if _, err := os.Stat(filepath.Join(root, name)); err == nil {
		return root, nil
	}
	tmp := root + ".partial"
	_ = os.RemoveAll(tmp)
	if err := copyScenario(src, filepath.Join(tmp, name)); err != nil {
		return "", err
	}
	if err := os.Rename(tmp, root); err != nil {
		return "", err
	}
	return root, nil
}

// checkWith loads a copy of the scenario with one file replaced, so a
// manifest that does not parse, or names a probe that is not there, is
// refused before anything on disk changes.
func checkWith(dir, rel string, content []byte, create bool) error {
	tmp, err := os.MkdirTemp("", "testease-edit-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	copyDir := filepath.Join(tmp, filepath.Base(dir))
	if create {
		if err := os.MkdirAll(copyDir, 0o755); err != nil {
			return err
		}
		if strings.Contains(string(content), "probes/check.sh") {
			if err := writeFile(filepath.Join(copyDir, "probes", "check.sh"), []byte(starterProbe), 0o755); err != nil {
				return err
			}
		}
	} else if err := copyScenario(dir, copyDir); err != nil {
		return err
	}
	if err := writeFile(filepath.Join(copyDir, filepath.FromSlash(rel)), content, 0o755); err != nil {
		return err
	}
	m, err := scenario.Load(copyDir)
	if err != nil {
		return errors.New(strings.ReplaceAll(err.Error(), copyDir+string(filepath.Separator), ""))
	}
	if m.Name != filepath.Base(dir) {
		return fmt.Errorf("the manifest says name: %s, but the scenario's folder is %s: they must match", m.Name, filepath.Base(dir))
	}
	return nil
}

// copyScenario copies a scenario's regular files, following nothing.
func copyScenario(from, to string) error {
	return filepath.WalkDir(from, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.Type().IsRegular() {
			return nil
		}
		rel, _ := filepath.Rel(from, p)
		body, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		return writeFile(filepath.Join(to, rel), body, info.Mode().Perm())
	})
}

// modeFor keeps an existing file's mode, and makes a new probe executable.
func modeFor(rel, target string) os.FileMode {
	if info, err := os.Stat(target); err == nil {
		return info.Mode().Perm()
	}
	if strings.HasPrefix(rel, "probes/") || strings.HasSuffix(rel, ".sh") {
		return 0o755
	}
	return 0o644
}

func writeFile(path string, body []byte, mode os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".edit-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	_, err = tmp.Write(body)
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	if err := os.Chmod(tmp.Name(), mode); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

func appendLog(path string, c change) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	line, _ := json.Marshal(c)
	_, err = f.Write(append(line, '\n'))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}

// version is one saved version of a scenario file, newest first.
type version struct {
	Path   string    `json:"path"`
	At     time.Time `json:"at"`
	By     string    `json:"by,omitempty"`
	SHA256 string    `json:"sha256,omitempty"`
	// ID fetches its content from /api/scenario-version; the latest has
	// none, because it is the file as it is now.
	ID     string `json:"id,omitempty"`
	Latest bool   `json:"latest"`
}

// scenarioHistory is the saved versions of a scenario's files: S3's own
// versions when scenarios live there, or the saves these pages noted.
func (s *Server) scenarioHistory(w http.ResponseWriter, r *http.Request) {
	name := r.URL.Query().Get("name")
	if _, err := s.scenarioDir(name); err != nil {
		fail(w, http.StatusBadRequest, err)
		return
	}
	out := []version{}
	if s.Scenarios != nil {
		vs, err := s.Scenarios.History(r.Context(), name, 50)
		if err != nil {
			fail(w, http.StatusBadGateway, err)
			return
		}
		for _, v := range vs {
			if v.Deleted {
				continue
			}
			e := version{Path: v.Path, At: v.At, By: v.By, SHA256: v.SHA256, Latest: v.Latest}
			if !v.Latest {
				e.ID = v.ID
			}
			out = append(out, e)
		}
		writeJSON(w, out)
		return
	}
	writeJSON(w, s.localHistory(name))
}

// localHistory reads the log of saves. Each save kept the version it
// replaced, so a save's own content is what the next save of the same file
// kept, or the file itself for the last.
func (s *Server) localHistory(name string) []version {
	var saves []change
	f, err := os.Open(filepath.Join(s.ScenarioRoot, historyDir, name, historyLog))
	if err != nil {
		return []version{}
	}
	defer func() { _ = f.Close() }()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		var c change
		if json.Unmarshal(sc.Bytes(), &c) == nil {
			saves = append(saves, c)
		}
	}
	out := make([]version, 0, len(saves))
	for i, c := range saves {
		v := version{Path: c.Path, At: c.At, By: c.By, SHA256: c.After, Latest: true}
		for _, later := range saves[i+1:] {
			if later.Path == c.Path {
				v.ID, v.Latest = later.Kept, false
				break
			}
		}
		out = append(out, v)
	}
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return out
}

// scenarioVersion is the content of one saved version, to load back into
// the editor.
func (s *Server) scenarioVersion(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	name := q.Get("name")
	if _, err := s.scenarioDir(name); err != nil {
		fail(w, http.StatusBadRequest, err)
		return
	}
	rel, err := cleanPath(q.Get("path"))
	if err != nil {
		fail(w, http.StatusBadRequest, err)
		return
	}
	var body []byte
	if s.Scenarios != nil {
		body, err = s.Scenarios.Get(r.Context(), name, rel, q.Get("id"))
	} else {
		id := q.Get("id")
		if !strings.HasPrefix(id, name+"/") || strings.Contains(id, "..") || strings.Contains(id, `\`) {
			fail(w, http.StatusBadRequest, errors.New("no such version"))
			return
		}
		body, err = os.ReadFile(filepath.Join(s.ScenarioRoot, historyDir, filepath.FromSlash(id)))
	}
	if err != nil {
		fail(w, http.StatusNotFound, err)
		return
	}
	writeJSON(w, map[string]string{"content": string(body)})
}

func starter(name string) string {
	return "schema: 1\nname: " + name + `
question: >
  What does this scenario find out? Say it as a question a person would ask.

params:
  image: {default: "debian:12-slim"}

requires: [session]

hosts:
  box:
    provider: docker
    image: "{{.image}}"

steps:
  - label: check the box
    host: box
    probe: probes/check.sh
    timeout: 60s
    expect:
      rc: 0

judge: {name: expect, version: "3"}
`
}

const starterProbe = `#!/bin/bash
# A probe writes facts on fd 3 (fact<TAB>key<TAB>value) and its claim on stdout.
set -eu
fact() { printf 'fact\t%s\t%s\n' "$1" "$2" >&3; }

fact os.kernel "$(uname -s | tr '[:upper:]' '[:lower:]')"
echo "checked $(uname -sr)"
`
