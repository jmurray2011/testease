package webui

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/jmurray2011/testease/internal/backend/private"
	"github.com/jmurray2011/testease/internal/inputbundle"
	"github.com/jmurray2011/testease/internal/library"
	"github.com/jmurray2011/testease/internal/webauth"
)

// maxUpload bounds one upload. Installers and suites run to gigabytes; this
// is there so a mistake cannot fill the disk, not to judge what is large.
const maxUpload = 20 << 30

type inputsView struct {
	Library string         `json:"library,omitempty"`
	Items   []library.Item `json:"items"`
	Problem string         `json:"problem,omitempty"`
}

func (s *Server) listInputs(w http.ResponseWriter, r *http.Request) {
	out := inputsView{Items: []library.Item{}}
	if s.Library == nil {
		writeJSON(w, out)
		return
	}
	out.Library = s.Library.Root()
	items, err := s.Library.List(r.Context())
	if err != nil {
		out.Problem = err.Error()
	} else {
		out.Items = items
	}
	writeJSON(w, out)
}

// putInput takes the request body as the file's bytes. There is no form
// encoding to parse, and the bytes go to disk as they arrive.
func (s *Server) putInput(w http.ResponseWriter, r *http.Request) {
	if !personOf(r.Context()).may(webauth.Start) {
		fail(w, http.StatusForbidden, errors.New("your account may not upload inputs here: ask to be made an operator"))
		return
	}
	if s.Library == nil {
		fail(w, http.StatusPreconditionFailed, errors.New("no input library: start the server with --library s3://bucket/prefix"))
		return
	}
	name := r.URL.Query().Get("name")
	filename := r.URL.Query().Get("filename")
	if filename == "" {
		filename = name
	}
	item, err := s.Library.Put(r.Context(), name, filename, personOf(r.Context()).Email,
		http.MaxBytesReader(w, r.Body, maxUpload), inputbundle.GitArchiveCommit)
	if err != nil {
		fail(w, http.StatusBadRequest, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	writeJSON(w, item)
}

// bundleFor writes the input bundle a run form chose from the library: each
// of the scenario's inputs bound to one upload, by digest. The file is named
// by its own hash, so the same choice is the same descriptor, and the
// record's descriptor hash says which choice a run made.
func (s *Server) bundleFor(ctx context.Context, chosen map[string]string) (string, error) {
	if len(chosen) == 0 {
		return "", nil
	}
	if s.Library == nil {
		return "", errors.New("no input library: start the server with --library s3://bucket/prefix")
	}
	d := inputbundle.Descriptor{Schema: inputbundle.Schema, Inputs: map[string]inputbundle.Entry{}}
	names := make([]string, 0, len(chosen))
	for n := range chosen {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, input := range names {
		libName, sha, ok := strings.Cut(chosen[input], "@")
		if !ok || libName == "" || sha == "" {
			return "", fmt.Errorf("input %q: choose an upload from the library", input)
		}
		item, err := s.Library.Find(ctx, libName, sha)
		if err != nil {
			return "", fmt.Errorf("input %q: %w", input, err)
		}
		d.Inputs[input] = inputbundle.Entry{S3: item.Object, SHA256: item.SHA256, GitCommit: item.GitCommit}
	}
	body, err := yaml.Marshal(d)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(body)
	dir := filepath.Join(s.RunsDir, ".testease-web", "bundles")
	if err := private.MkdirAll(dir); err != nil {
		return "", fmt.Errorf("make room for input bundles: %w", err)
	}
	path := filepath.Join(dir, hex.EncodeToString(sum[:8])+".yaml")
	if err := os.WriteFile(path, body, 0o600); err != nil {
		return "", err
	}
	return path, nil
}
