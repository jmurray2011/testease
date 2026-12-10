package library

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"sort"
	"strings"
	"time"
)

// Scenarios is a scenario root kept in S3: s3://bucket/prefix/<name>/...
// Runs need files on disk, so the server works from a local copy it pulls;
// a save goes to S3 first and the copy follows. With bucket versioning on,
// every save is an object version, so the history of a file and the way back
// from a bad edit are S3's own, and each version says who saved it.
type Scenarios struct {
	root, bucket, prefix string
	aws                  AWS
}

// NewScenarios opens a scenario root at an s3:// bucket or prefix.
func NewScenarios(root string, aws AWS) (*Scenarios, error) {
	rest, ok := strings.CutPrefix(root, "s3://")
	bucket, prefix, _ := strings.Cut(rest, "/")
	if !ok || bucket == "" || strings.ContainsAny(root, "?#") {
		return nil, fmt.Errorf("scenario root %q: use s3://bucket or s3://bucket/prefix", root)
	}
	if prefix != "" && !strings.HasSuffix(prefix, "/") {
		prefix += "/"
	}
	return &Scenarios{root: "s3://" + bucket + "/" + prefix, bucket: bucket, prefix: prefix, aws: aws}, nil
}

// Root is the s3:// prefix scenarios live under.
func (s *Scenarios) Root() string { return s.root }

// Versioned says whether the bucket keeps old versions. Without it a save
// overwrites, and there is no history to go back to.
func (s *Scenarios) Versioned(ctx context.Context) (bool, error) {
	out, err := s.aws.Output(ctx, "s3api", "get-bucket-versioning", "--bucket", s.bucket, "--output", "json")
	if err != nil {
		return false, fmt.Errorf("ask whether %s keeps versions: %w", s.bucket, err)
	}
	var v struct{ Status string }
	if strings.TrimSpace(string(out)) != "" {
		if err := json.Unmarshal(out, &v); err != nil {
			return false, err
		}
	}
	return v.Status == "Enabled", nil
}

// Pull makes a local folder the same as the scenarios in S3.
func (s *Scenarios) Pull(ctx context.Context, local string) error {
	if err := os.MkdirAll(local, 0o755); err != nil {
		return err
	}
	if _, err := s.aws.Output(ctx, "s3", "sync", s.root, local, "--delete", "--exact-timestamps", "--only-show-errors"); err != nil {
		return fmt.Errorf("pull scenarios from %s: %w", s.root, err)
	}
	return nil
}

func (s *Scenarios) key(name, rel string) string { return s.prefix + name + "/" + rel }

// Version is one saved version of a scenario file.
type Version struct {
	Path     string    `json:"path"`
	ID       string    `json:"version"`
	At       time.Time `json:"at"`
	By       string    `json:"by,omitempty"`
	SHA256   string    `json:"sha256,omitempty"`
	Latest   bool      `json:"latest"`
	Deleted  bool      `json:"deleted,omitempty"`
	Previous string    `json:"previous,omitempty"` // the version this one replaced
}

type head struct {
	VersionID string            `json:"VersionId"`
	Metadata  map[string]string `json:"Metadata"`
}

func (s *Scenarios) head(ctx context.Context, key, version string) (head, error) {
	args := []string{"s3api", "head-object", "--bucket", s.bucket, "--key", key, "--output", "json"}
	if version != "" {
		args = append(args, "--version-id", version)
	}
	out, err := s.aws.Output(ctx, args...)
	if err != nil {
		return head{}, err
	}
	var h head
	err = json.Unmarshal(out, &h)
	return h, err
}

// ErrChanged is a save over a file someone else saved since it was opened.
var ErrChanged = errors.New("someone changed this file since you opened it: reload it and make your change again")

// Put saves one file of a scenario, if what is in S3 is still the version
// the editor started from (base, a sha256: hash; empty for a new file).
func (s *Scenarios) Put(ctx context.Context, name, rel string, content []byte, base, by string) error {
	key := s.key(name, rel)
	current, err := s.head(ctx, key, "")
	switch {
	case err != nil && base != "":
		// It was there when the editor opened it, and it is not now.
		return ErrChanged
	case err == nil:
		have := "sha256:" + current.Metadata["sha256"]
		if current.Metadata["sha256"] == "" {
			// Put there by hand, not through these pages: hash what is there.
			body, gerr := s.get(ctx, key, "")
			if gerr != nil {
				return gerr
			}
			sum := sha256.Sum256(body)
			have = "sha256:" + hex.EncodeToString(sum[:])
		}
		if have != base {
			return ErrChanged
		}
	}
	tmp, err := os.CreateTemp("", "testease-scenario-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	_, err = tmp.Write(content)
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	sum := sha256.Sum256(content)
	meta := "sha256=" + hex.EncodeToString(sum[:])
	if by != "" {
		meta += ",by=" + strings.ReplaceAll(by, ",", "")
	}
	if current.VersionID != "" {
		meta += ",previous=" + current.VersionID
	}
	if _, err := s.aws.Output(ctx, "s3", "cp", tmp.Name(), "s3://"+s.bucket+"/"+key, "--metadata", meta, "--only-show-errors"); err != nil {
		return fmt.Errorf("save %s to S3: %w", rel, err)
	}
	return nil
}

func (s *Scenarios) get(ctx context.Context, key, version string) ([]byte, error) {
	tmp, err := os.CreateTemp("", "testease-version-*")
	if err != nil {
		return nil, err
	}
	_ = tmp.Close()
	defer func() { _ = os.Remove(tmp.Name()) }()
	args := []string{"s3api", "get-object", "--bucket", s.bucket, "--key", key}
	if version != "" {
		args = append(args, "--version-id", version)
	}
	if _, err := s.aws.Output(ctx, append(args, tmp.Name())...); err != nil {
		return nil, fmt.Errorf("read %s: %w", key, err)
	}
	return os.ReadFile(tmp.Name())
}

// Get is one version of a scenario file.
func (s *Scenarios) Get(ctx context.Context, name, rel, version string) ([]byte, error) {
	return s.get(ctx, s.key(name, rel), version)
}

// History is the saved versions of a scenario's files, newest first, at
// most limit of them, each with who saved it.
func (s *Scenarios) History(ctx context.Context, name string, limit int) ([]Version, error) {
	out, err := s.aws.Output(ctx, "s3api", "list-object-versions", "--bucket", s.bucket,
		"--prefix", s.key(name, ""), "--output", "json")
	if err != nil {
		return nil, fmt.Errorf("list versions of %s: %w", name, err)
	}
	var listed struct {
		Versions []struct {
			Key, VersionID, LastModified string
			IsLatest                     bool
		} `json:"Versions"`
		DeleteMarkers []struct {
			Key, VersionID, LastModified string
			IsLatest                     bool
		} `json:"DeleteMarkers"`
	}
	if strings.TrimSpace(string(out)) != "" {
		if err := json.Unmarshal(out, &listed); err != nil {
			return nil, err
		}
	}
	var all []Version
	add := func(key, id, at string, latest, deleted bool) {
		t, _ := time.Parse(time.RFC3339, at)
		rel := strings.TrimPrefix(key, s.key(name, ""))
		if rel == "" || path.Clean(rel) != rel {
			return
		}
		all = append(all, Version{Path: rel, ID: id, At: t, Latest: latest, Deleted: deleted})
	}
	for _, v := range listed.Versions {
		add(v.Key, v.VersionID, v.LastModified, v.IsLatest, false)
	}
	for _, v := range listed.DeleteMarkers {
		add(v.Key, v.VersionID, v.LastModified, v.IsLatest, true)
	}
	sort.SliceStable(all, func(i, j int) bool { return all[i].At.After(all[j].At) })
	if limit > 0 && len(all) > limit {
		all = all[:limit]
	}
	for i := range all {
		if all[i].Deleted {
			continue
		}
		if h, err := s.head(ctx, s.key(name, all[i].Path), all[i].ID); err == nil {
			all[i].By = h.Metadata["by"]
			all[i].Previous = h.Metadata["previous"]
			if sum := h.Metadata["sha256"]; sum != "" {
				all[i].SHA256 = "sha256:" + sum
			}
		}
	}
	return all, nil
}
