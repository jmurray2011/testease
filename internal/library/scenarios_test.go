package library

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func hashed(b string) string {
	sum := sha256.Sum256([]byte(b))
	return "sha256:" + hex.EncodeToString(sum[:])
}

func TestAScenarioSavedToS3IsPulledAndItsVersionsSayWhoSavedThem(t *testing.T) {
	ctx := context.Background()
	s3 := &Folder{Dir: t.TempDir()}
	sc, err := NewScenarios("s3://team/testease/scenarios", s3)
	if err != nil {
		t.Fatal(err)
	}
	if on, err := sc.Versioned(ctx); err != nil || !on {
		t.Fatalf("versioned = %v, %v", on, err)
	}
	if err := sc.Put(ctx, "hello", "scenario.yaml", []byte("one"), "", "olga@example.com"); err != nil {
		t.Fatal(err)
	}
	if err := sc.Put(ctx, "hello", "scenario.yaml", []byte("two"), hashed("one"), "ann@example.com"); err != nil {
		t.Fatal(err)
	}
	// An editor who opened "one" cannot overwrite "two".
	if err := sc.Put(ctx, "hello", "scenario.yaml", []byte("three"), hashed("one"), "eve@example.com"); !errors.Is(err, ErrChanged) {
		t.Errorf("stale save: %v", err)
	}
	// Nor can one who thinks the file is new.
	if err := sc.Put(ctx, "hello", "scenario.yaml", []byte("three"), "", "eve@example.com"); !errors.Is(err, ErrChanged) {
		t.Errorf("blind save: %v", err)
	}

	local := filepath.Join(t.TempDir(), "copy")
	if err := sc.Pull(ctx, local); err != nil {
		t.Fatal(err)
	}
	if body, err := os.ReadFile(filepath.Join(local, "hello", "scenario.yaml")); err != nil || string(body) != "two" {
		t.Errorf("pulled %q, %v", body, err)
	}

	history, err := sc.History(ctx, "hello", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(history) != 2 || history[0].By != "ann@example.com" || !history[0].Latest || history[1].By != "olga@example.com" ||
		history[0].Previous != history[1].ID || history[0].SHA256 != hashed("two") {
		t.Fatalf("history = %+v", history)
	}
	if old, err := sc.Get(ctx, "hello", "scenario.yaml", history[1].ID); err != nil || string(old) != "one" {
		t.Errorf("old version = %q, %v", old, err)
	}
}

func TestABucketWithoutVersioningSaysSo(t *testing.T) {
	sc, _ := NewScenarios("s3://team", &Folder{Dir: t.TempDir(), Unversioned: true})
	if on, err := sc.Versioned(context.Background()); err != nil || on {
		t.Errorf("versioned = %v, %v", on, err)
	}
	if _, err := NewScenarios("team/scenarios", &Folder{}); err == nil {
		t.Error("a root that is not s3:// was accepted")
	}
}
