// Package webui is testease's web interface: the records under a runs
// directory, read in a browser, and runs started from it.
//
// It is a third projection beside the CLI's views and the desktop app, and it
// reads records through the same packages they do: browse for what a record
// holds, readout for what a person is shown of it, launch to start the
// testease binary. It concludes nothing of its own. A run it starts is the
// same command a person would type, so its record is no different from one
// started at a terminal.
//
// A page served here can start runs with the credentials of whoever started
// the server. Without sign-in it has no login, so it listens on a loopback
// address only and answers only to a loopback Host. With sign-in it can be
// shared: everyone signs in through the team's identity provider, and what
// each person may do comes from their role. Either way a change is refused
// unless it carries the header only its own script sends.
package webui

import (
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/jmurray2011/testease/internal/library"
)

//go:embed static
var static embed.FS

// Server serves one runs directory and one scenario root.
type Server struct {
	// RunsDir is where records are read from and runs write to.
	RunsDir string
	// ScenarioRoot is where scenarios are; empty means none was given.
	ScenarioRoot string
	// Testease is the binary runs are started with.
	Testease string
	// Version is shown on the Settings page.
	Version string
	// SignIn, when set, makes this a shared server: every API request needs
	// a signed-in person with the permission for it.
	SignIn *SignIn
	// Library, when set, keeps inputs in S3: operators upload them here and
	// pick them in the run form.
	Library *library.Library
	// AWSProfile and AWSRegion are passed to every run and doctor started
	// here, so they fetch library inputs with the server's account.
	AWSProfile, AWSRegion string
	// Scenarios, when set, is where scenarios live: ScenarioRoot is then a
	// local copy pulled from it, and edits made here are saved to it.
	Scenarios *library.Scenarios

	jobs     *jobs
	pullMu   sync.Mutex
	pulledAt time.Time
}

// changeHeader must be on every request that changes something. A browser
// will not send a custom header across origins without a preflight this
// server never answers, so another site's page cannot start a run here.
const changeHeader = "X-Testease"

// Handler is the whole interface: the API under /api/ and the pages.
func (s *Server) Handler() http.Handler {
	if s.jobs == nil {
		s.jobs = newJobs()
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/me", s.whoami)
	if s.SignIn != nil {
		auth := http.StripPrefix("/auth", s.SignIn.Handler)
		mux.Handle("GET /auth/", auth)
		mux.Handle("POST /auth/", auth)
	}
	mux.HandleFunc("GET /api/info", s.info)
	mux.HandleFunc("GET /api/runs", s.runs)
	mux.HandleFunc("GET /api/run", s.run)
	mux.HandleFunc("GET /api/output", s.output)
	mux.HandleFunc("GET /api/compare", s.compare)
	mux.HandleFunc("GET /api/live", s.live)
	mux.HandleFunc("GET /api/frame", s.frame)
	mux.HandleFunc("GET /api/scenarios", s.scenarios)
	mux.HandleFunc("GET /api/scenario-files", s.scenarioFiles)
	mux.HandleFunc("POST /api/scenario-files", s.saveScenarioFile)
	mux.HandleFunc("GET /api/scenario-history", s.scenarioHistory)
	mux.HandleFunc("GET /api/scenario-version", s.scenarioVersion)
	mux.HandleFunc("GET /api/inputs", s.listInputs)
	mux.HandleFunc("POST /api/inputs", s.putInput)
	mux.HandleFunc("GET /api/batches", s.batches)
	mux.HandleFunc("GET /api/campaigns", s.campaigns)
	mux.HandleFunc("GET /api/jobs", s.listJobs)
	mux.HandleFunc("GET /api/jobs/{id}", s.getJob)
	mux.HandleFunc("POST /api/jobs", s.startJob)
	mux.HandleFunc("POST /api/jobs/{id}/stop", s.stopJob)

	pages, _ := fs.Sub(static, "static")
	mux.Handle("GET /", http.FileServerFS(pages))
	return s.guard(s.authorize(mux))
}

// guard turns away a request this server's own pages would not have made.
func (s *Server) guard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.SignIn == nil && !loopbackHost(r.Host) {
			// A name that resolves here but is not loopback is how another
			// site's page would reach this server through DNS rebinding.
			http.Error(w, "this server answers only on localhost", http.StatusForbidden)
			return
		}
		// The sign-in routes check their own origin, and an identity
		// provider posts its answer from its own.
		if r.Method != http.MethodGet && r.Method != http.MethodHead && !strings.HasPrefix(r.URL.Path, "/auth/") {
			if r.Header.Get(changeHeader) == "" {
				http.Error(w, "missing "+changeHeader+" header", http.StatusForbidden)
				return
			}
			if o := r.Header.Get("Origin"); o != "" && !sameOrigin(o, r.Host) {
				http.Error(w, "cross-origin request refused", http.StatusForbidden)
				return
			}
		}
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data:; frame-ancestors 'none'")
		w.Header().Set("Cache-Control", "no-store")
		next.ServeHTTP(w, r)
	})
}

// loopbackHost says whether a Host header names this machine by a loopback
// name or address.
func loopbackHost(host string) bool {
	h := host
	if hp, _, err := net.SplitHostPort(host); err == nil {
		h = hp
	}
	h = strings.Trim(h, "[]")
	if strings.EqualFold(h, "localhost") {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

func sameOrigin(origin, host string) bool {
	return origin == "http://"+host || origin == "https://"+host
}

// CheckAddr refuses an address that is not on loopback unless people sign
// in: without sign-in the interface is not offered to the network.
func CheckAddr(addr string, signIn bool) error {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("--addr %q: %w", addr, err)
	}
	if !signIn && !loopbackHost(host) {
		return fmt.Errorf("--addr %q is not a loopback address: without --auth there is no sign-in, so the web interface listens only on this machine (use 127.0.0.1, or give --auth)", addr)
	}
	return nil
}

// recordDir resolves a record named relative to the runs directory. A name
// that leaves the runs directory is refused, whatever it says.
func (s *Server) recordDir(rel string) (string, error) {
	if rel == "" {
		return "", errors.New("no record named")
	}
	p := filepath.FromSlash(rel)
	if !filepath.IsLocal(p) {
		return "", fmt.Errorf("%q is not inside the runs directory", rel)
	}
	dir := filepath.Join(s.RunsDir, p)
	if _, err := os.Stat(filepath.Join(dir, "events.jsonl")); err != nil {
		return "", fmt.Errorf("no record at %q", rel)
	}
	return dir, nil
}

// relDir is dir as the pages name it: relative to the runs directory, with
// forward slashes. A directory outside it is not named at all.
func (s *Server) relDir(dir string) string {
	rel, err := filepath.Rel(s.RunsDir, dir)
	if err != nil || !filepath.IsLocal(rel) {
		return ""
	}
	return filepath.ToSlash(rel)
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(true)
	_ = enc.Encode(v)
}

func fail(w http.ResponseWriter, code int, err error) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
}
