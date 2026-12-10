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
// It listens on a loopback address and has no login. A page served here can
// start runs with the credentials of whoever started the server, so it
// refuses requests that did not come from its own pages: a Host it does not
// answer to, or a change asked for without the header only its own script
// sends.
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

	jobs *jobs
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
	mux.HandleFunc("GET /api/info", s.info)
	mux.HandleFunc("GET /api/runs", s.runs)
	mux.HandleFunc("GET /api/run", s.run)
	mux.HandleFunc("GET /api/output", s.output)
	mux.HandleFunc("GET /api/compare", s.compare)
	mux.HandleFunc("GET /api/live", s.live)
	mux.HandleFunc("GET /api/frame", s.frame)
	mux.HandleFunc("GET /api/scenarios", s.scenarios)
	mux.HandleFunc("GET /api/batches", s.batches)
	mux.HandleFunc("GET /api/campaigns", s.campaigns)
	mux.HandleFunc("GET /api/jobs", s.listJobs)
	mux.HandleFunc("GET /api/jobs/{id}", s.getJob)
	mux.HandleFunc("POST /api/jobs", s.startJob)
	mux.HandleFunc("POST /api/jobs/{id}/stop", s.stopJob)

	pages, _ := fs.Sub(static, "static")
	mux.Handle("GET /", http.FileServerFS(pages))
	return guard(mux)
}

// guard turns away a request this server's own pages would not have made.
func guard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !loopbackHost(r.Host) {
			// A name that resolves here but is not loopback is how another
			// site's page would reach this server through DNS rebinding.
			http.Error(w, "this server answers only on localhost", http.StatusForbidden)
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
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

// LoopbackAddr refuses an address that is not on loopback. The interface has
// no login, so it is not offered to the network.
func LoopbackAddr(addr string) error {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("--addr %q: %w", addr, err)
	}
	if !loopbackHost(host) {
		return fmt.Errorf("--addr %q is not a loopback address: the web interface has no login, so it listens only on this machine (use 127.0.0.1)", addr)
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
