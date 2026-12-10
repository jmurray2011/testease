package library

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Folder answers the handful of aws commands the library speaks from a
// local folder laid out as bucket/key, for tests.
type Folder struct {
	Dir string
	// Uploads counts the blobs written, not the notes.
	Uploads int
}

func (f *Folder) path(uri string) string {
	return filepath.Join(f.Dir, filepath.FromSlash(strings.TrimPrefix(uri, "s3://")))
}

func (f *Folder) Output(_ context.Context, args ...string) ([]byte, error) {
	switch {
	case args[0] == "s3api" && args[1] == "head-object":
		_, err := os.Stat(filepath.Join(f.Dir, args[3], filepath.FromSlash(args[5])))
		return nil, err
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
		dst := f.path(args[3])
		_ = os.MkdirAll(filepath.Dir(dst), 0o755)
		return nil, os.WriteFile(dst, body, 0o600)
	}
	return nil, fmt.Errorf("folder S3 does not know %v", args)
}
