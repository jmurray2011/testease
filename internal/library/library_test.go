package library

import (
	"context"
	"strings"
	"testing"
)

func TestAnUploadIsStoredByDigestAndListedByName(t *testing.T) {
	ctx := context.Background()
	s3 := &Folder{Dir: t.TempDir()}
	lib, err := New("s3://team/testease", s3)
	if err != nil {
		t.Fatal(err)
	}
	first, err := lib.Put(ctx, "agent-msi", `C:\Users\olga\agent-1.2.msi`, "olga@example.com", strings.NewReader("v1.2"), nil)
	if err != nil {
		t.Fatal(err)
	}
	if first.Filename != "agent-1.2.msi" || first.Size != 4 || !strings.HasPrefix(first.Object, "s3://team/testease/testease-cache/sha256/") {
		t.Errorf("first = %+v", first)
	}
	// The same bytes under another name are not uploaded twice.
	if _, err := lib.Put(ctx, "agent-copy", "a.msi", "", strings.NewReader("v1.2"), nil); err != nil {
		t.Fatal(err)
	}
	if s3.Uploads != 1 {
		t.Errorf("uploaded the same bytes %d times", s3.Uploads)
	}

	// A fresh server, with nothing remembered, sees the same thing.
	again, _ := New("s3://team/testease/", s3)
	items, err := again.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 2 || items[0].Name != "agent-copy" || items[1].SHA256 != first.SHA256 || items[1].By != "olga@example.com" {
		t.Errorf("items = %+v", items)
	}
	if got, err := again.Find(ctx, "agent-msi", first.SHA256); err != nil || got.Object != first.Object {
		t.Errorf("find = %+v, %v", got, err)
	}
	if _, err := again.Find(ctx, "agent-msi", "sha256:00"); err == nil {
		t.Error("found an upload that was never made")
	}
}

func TestTheLibraryRefusesWhatItCannotName(t *testing.T) {
	s3 := &Folder{Dir: t.TempDir()}
	for _, root := range []string{"team", "https://team/x", "s3://", "s3://team/x?y"} {
		if _, err := New(root, s3); err == nil {
			t.Errorf("root %q accepted", root)
		}
	}
	lib, _ := New("s3://team", s3)
	for _, name := range []string{"", "Agent", "../x", "a/b", strings.Repeat("a", 64)} {
		if _, err := lib.Put(context.Background(), name, "f", "", strings.NewReader("x"), nil); err == nil {
			t.Errorf("name %q accepted", name)
		}
	}
	if _, err := lib.Put(context.Background(), "empty", "f", "", strings.NewReader(""), nil); err == nil {
		t.Error("an empty file was accepted")
	}
}

func TestEmptyLibraryListsNothing(t *testing.T) {
	lib, _ := New("s3://team", &Folder{Dir: t.TempDir()})
	items, err := lib.List(context.Background())
	if err != nil || len(items) != 0 {
		t.Errorf("%v, %v", items, err)
	}
}
