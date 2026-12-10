// Package library keeps the files scenarios consume (installers, suites,
// licences) in an S3 bucket, so a team uploads them once and every run
// fetches the same bytes.
//
// The bytes live under their SHA-256 (testease-cache/sha256/<hex>), the same
// key the SSM transfer cache uses, so a library on the transfer store's
// bucket is also that cache and an installer crosses the network once. A
// name is a series of small, immutable JSON notes
// (testease-inputs/<name>/<time>-<hex>.json), one an upload: nothing is
// overwritten, so the history of a name is its list, and a record that pinned
// a digest can always find its bytes again.
package library

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

// AWS runs one aws CLI command and returns its stdout. ssm.Client is one.
type AWS interface {
	Output(ctx context.Context, args ...string) ([]byte, error)
}

// Item is one upload of a name.
type Item struct {
	Name      string    `json:"name"`
	Filename  string    `json:"filename"`
	SHA256    string    `json:"sha256"`
	Size      int64     `json:"size"`
	GitCommit string    `json:"git_commit,omitempty"`
	By        string    `json:"by,omitempty"`
	At        time.Time `json:"at"`
	// Object is where the bytes are, for an input bundle's s3 entry.
	Object string `json:"object"`
}

// Library is one s3://bucket/prefix/.
type Library struct {
	root string
	aws  AWS

	mu    sync.Mutex
	notes map[string]Item // note key -> item; notes never change
}

var namePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,62}$`)

// ValidName says whether a name can be a library name: lower case, digits,
// dot, dash and underscore, as a person would type it into a bundle.
func ValidName(name string) bool { return namePattern.MatchString(name) }

// New opens the library at an s3:// bucket or prefix.
func New(root string, aws AWS) (*Library, error) {
	rest, ok := strings.CutPrefix(root, "s3://")
	bucket, _, _ := strings.Cut(rest, "/")
	if !ok || bucket == "" || strings.ContainsAny(root, "?#") {
		return nil, fmt.Errorf("library %q: use s3://bucket or s3://bucket/prefix", root)
	}
	if !strings.HasSuffix(root, "/") {
		root += "/"
	}
	return &Library{root: root, aws: aws, notes: map[string]Item{}}, nil
}

// Root is the s3:// prefix the library lives under.
func (l *Library) Root() string { return l.root }

func (l *Library) bucketKey(uri string) (string, string) {
	rest := strings.TrimPrefix(uri, "s3://")
	bucket, key, _ := strings.Cut(rest, "/")
	return bucket, key
}

// ObjectFor is the s3:// URI a digest's bytes live at.
func (l *Library) ObjectFor(sha string) string {
	return l.root + "testease-cache/sha256/" + strings.TrimPrefix(sha, "sha256:")
}

// Put stores a file under a name. The bytes are hashed as they are read, so
// the digest is of what arrived, not of what anybody said was sent; bytes
// already there are not uploaded again.
func (l *Library) Put(ctx context.Context, name, filename, by string, body io.Reader, gitCommit func(path string) (string, error)) (Item, error) {
	if !ValidName(name) {
		return Item{}, fmt.Errorf("name %q: use lower case letters, digits, '.', '-' and '_'", name)
	}
	filename = filepath.Base(strings.ReplaceAll(filename, `\`, "/"))
	tmp, err := os.CreateTemp("", "testease-upload-*")
	if err != nil {
		return Item{}, err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	h := sha256.New()
	size, copyErr := io.Copy(io.MultiWriter(tmp, h), body)
	closeErr := tmp.Close()
	if copyErr != nil {
		return Item{}, fmt.Errorf("receive %s: %w", filename, copyErr)
	}
	if closeErr != nil {
		return Item{}, closeErr
	}
	if size == 0 {
		return Item{}, errors.New("the file is empty")
	}
	hexSum := hex.EncodeToString(h.Sum(nil))
	item := Item{
		Name: name, Filename: filename, SHA256: "sha256:" + hexSum, Size: size, By: by,
		At: time.Now().UTC().Truncate(time.Second), Object: l.ObjectFor(hexSum),
	}
	if gitCommit != nil {
		if commit, err := gitCommit(tmp.Name()); err == nil {
			item.GitCommit = commit
		}
	}

	bucket, key := l.bucketKey(item.Object)
	if _, err := l.aws.Output(ctx, "s3api", "head-object", "--bucket", bucket, "--key", key); err != nil {
		if _, err := l.aws.Output(ctx, "s3", "cp", tmp.Name(), item.Object, "--only-show-errors"); err != nil {
			return Item{}, fmt.Errorf("upload %s: %w", filename, err)
		}
	}

	note, err := json.Marshal(item)
	if err != nil {
		return Item{}, err
	}
	noteFile, err := os.CreateTemp("", "testease-note-*")
	if err != nil {
		return Item{}, err
	}
	defer func() { _ = os.Remove(noteFile.Name()) }()
	_, err = noteFile.Write(note)
	if cerr := noteFile.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return Item{}, err
	}
	noteKey := fmt.Sprintf("testease-inputs/%s/%s-%s.json", name, item.At.Format("20060102T150405Z"), hexSum[:12])
	if _, err := l.aws.Output(ctx, "s3", "cp", noteFile.Name(), l.root+noteKey, "--only-show-errors", "--content-type", "application/json"); err != nil {
		return Item{}, fmt.Errorf("name %s: %w", name, err)
	}
	l.mu.Lock()
	l.notes[noteKey] = item
	l.mu.Unlock()
	return item, nil
}

// List is every upload, newest first within a name, names in order.
func (l *Library) List(ctx context.Context) ([]Item, error) {
	bucket, prefix := l.bucketKey(l.root)
	out, err := l.aws.Output(ctx, "s3api", "list-objects-v2", "--bucket", bucket,
		"--prefix", prefix+"testease-inputs/", "--query", "Contents[].Key", "--output", "json")
	if err != nil {
		return nil, fmt.Errorf("list the library: %w", err)
	}
	var keys []string
	// An empty prefix lists as null.
	if s := strings.TrimSpace(string(out)); s != "" && s != "null" {
		if err := json.Unmarshal(out, &keys); err != nil {
			return nil, fmt.Errorf("list the library: %w", err)
		}
	}
	items := make([]Item, 0, len(keys))
	for _, full := range keys {
		key := strings.TrimPrefix(full, prefix)
		if !strings.HasSuffix(key, ".json") {
			continue
		}
		item, err := l.note(ctx, key)
		if err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	sort.SliceStable(items, func(i, j int) bool {
		if items[i].Name != items[j].Name {
			return items[i].Name < items[j].Name
		}
		return items[i].At.After(items[j].At)
	})
	return items, nil
}

func (l *Library) note(ctx context.Context, key string) (Item, error) {
	l.mu.Lock()
	item, ok := l.notes[key]
	l.mu.Unlock()
	if ok {
		return item, nil
	}
	out, err := l.aws.Output(ctx, "s3", "cp", l.root+key, "-", "--only-show-errors")
	if err != nil {
		return Item{}, fmt.Errorf("read %s: %w", key, err)
	}
	if err := json.Unmarshal(out, &item); err != nil {
		return Item{}, fmt.Errorf("read %s: %w", key, err)
	}
	// The note's own name and object are taken from where it lives, not
	// from what it says, so a note cannot point a name at other bytes.
	parts := strings.Split(key, "/")
	if len(parts) != 3 || !ValidName(parts[1]) {
		return Item{}, fmt.Errorf("library note %s is not where a note belongs", key)
	}
	item.Name = parts[1]
	item.Object = l.ObjectFor(item.SHA256)
	l.mu.Lock()
	l.notes[key] = item
	l.mu.Unlock()
	return item, nil
}

// Find is the upload of a name with a digest.
func (l *Library) Find(ctx context.Context, name, sha string) (Item, error) {
	items, err := l.List(ctx)
	if err != nil {
		return Item{}, err
	}
	for _, it := range items {
		if it.Name == name && (sha == "" || it.SHA256 == sha) {
			return it, nil
		}
	}
	if sha == "" {
		return Item{}, fmt.Errorf("nothing called %q in the library", name)
	}
	return Item{}, fmt.Errorf("no upload of %q with %s in the library", name, sha)
}
