package library

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Folder answers the aws commands the library speaks from a local folder
// laid out as bucket/key, for tests. It keeps every version of every object,
// as a bucket with versioning on does.
type Folder struct {
	Dir string
	// Uploads counts the blobs written, not the notes.
	Uploads int
	// Unversioned makes it answer as a bucket without versioning.
	Unversioned bool

	mu       sync.Mutex
	versions map[string][]folderVersion // bucket/key -> oldest first
	clock    int
}

type folderVersion struct {
	id   string
	at   time.Time
	meta map[string]string
	body []byte
}

func (f *Folder) path(uri string) string {
	return filepath.Join(f.Dir, filepath.FromSlash(strings.TrimPrefix(uri, "s3://")))
}

func flag(args []string, name string) string {
	for i, a := range args {
		if a == name && i+1 < len(args) {
			return args[i+1]
		}
	}
	return ""
}

func (f *Folder) put(uri string, body []byte, meta map[string]string) error {
	dst := f.path(uri)
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(dst, body, 0o600); err != nil {
		return err
	}
	if f.versions == nil {
		f.versions = map[string][]folderVersion{}
	}
	f.clock++
	k := strings.TrimPrefix(uri, "s3://")
	v := folderVersion{
		id: "v" + strconv.Itoa(f.clock), at: time.Date(2026, 12, 10, 0, 0, f.clock, 0, time.UTC),
		meta: meta, body: body,
	}
	if f.Unversioned {
		f.versions[k] = nil
	}
	f.versions[k] = append(f.versions[k], v)
	return nil
}

func (f *Folder) version(bucket, key, id string) (folderVersion, error) {
	vs := f.versions[bucket+"/"+key]
	if len(vs) == 0 {
		return folderVersion{}, fmt.Errorf("not found: %s", key)
	}
	if id == "" {
		return vs[len(vs)-1], nil
	}
	for _, v := range vs {
		if v.id == id {
			return v, nil
		}
	}
	return folderVersion{}, fmt.Errorf("no version %s of %s", id, key)
}

func (f *Folder) Output(_ context.Context, args ...string) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	switch {
	case args[0] == "s3api" && args[1] == "get-bucket-versioning":
		if f.Unversioned {
			return nil, nil
		}
		return []byte(`{"Status": "Enabled"}`), nil
	case args[0] == "s3api" && args[1] == "head-object":
		bucket, key := flag(args, "--bucket"), flag(args, "--key")
		if _, err := os.Stat(filepath.Join(f.Dir, bucket, filepath.FromSlash(key))); err != nil {
			return nil, err
		}
		v, err := f.version(bucket, key, flag(args, "--version-id"))
		if err != nil {
			// Put there without going through the fake: no metadata.
			return []byte(`{"Metadata": {}}`), nil
		}
		return json.Marshal(map[string]any{"VersionId": v.id, "Metadata": v.meta})
	case args[0] == "s3api" && args[1] == "get-object":
		v, err := f.version(flag(args, "--bucket"), flag(args, "--key"), flag(args, "--version-id"))
		if err != nil {
			return nil, err
		}
		return nil, os.WriteFile(args[len(args)-1], v.body, 0o600)
	case args[0] == "s3api" && args[1] == "list-object-versions":
		bucket, prefix := flag(args, "--bucket"), flag(args, "--prefix")
		type entry struct {
			Key, VersionID, LastModified string
			IsLatest                     bool
		}
		var out []entry
		for k, vs := range f.versions {
			b, key, _ := strings.Cut(k, "/")
			if b != bucket || !strings.HasPrefix(key, prefix) {
				continue
			}
			for i, v := range vs {
				out = append(out, entry{key, v.id, v.at.Format(time.RFC3339), i == len(vs)-1})
			}
		}
		sort.Slice(out, func(i, j int) bool { return out[i].LastModified > out[j].LastModified })
		return json.Marshal(map[string]any{"Versions": out})
	case args[0] == "s3api" && args[1] == "list-objects-v2":
		var keys []string
		root := filepath.Join(f.Dir, args[3])
		_ = filepath.Walk(root, func(p string, info os.FileInfo, err error) error {
			if err == nil && !info.IsDir() {
				rel, _ := filepath.Rel(root, p)
				if rel = filepath.ToSlash(rel); strings.HasPrefix(rel, args[5]) {
					keys = append(keys, rel)
				}
			}
			return nil
		})
		if keys == nil {
			return []byte("null"), nil
		}
		return json.Marshal(keys)
	case args[0] == "s3" && args[1] == "sync":
		from, to := f.path(args[2]), args[3]
		if err := os.RemoveAll(to); err != nil {
			return nil, err
		}
		if _, err := os.Stat(from); err != nil {
			return nil, os.MkdirAll(to, 0o755)
		}
		return nil, os.CopyFS(to, os.DirFS(from))
	case args[0] == "s3" && args[1] == "cp" && args[3] == "-":
		return os.ReadFile(f.path(args[2]))
	case args[0] == "s3" && args[1] == "cp":
		body, err := os.ReadFile(args[2])
		if err != nil {
			return nil, err
		}
		if strings.Contains(args[3], "/sha256/") {
			f.Uploads++
		}
		meta := map[string]string{}
		if m := flag(args, "--metadata"); m != "" {
			for _, kv := range strings.Split(m, ",") {
				k, v, _ := strings.Cut(kv, "=")
				meta[k] = v
			}
		}
		return nil, f.put(args[3], body, meta)
	}
	return nil, fmt.Errorf("folder S3 does not know %v", args)
}
