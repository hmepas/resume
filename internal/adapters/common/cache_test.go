package common

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/hmepas/resume/internal/resume"
)

func TestFileCacheRoundTripAndInvalidation(t *testing.T) {
	cachePath := filepath.Join(t.TempDir(), "sessions-v1.json")
	c := OpenFileCache(cachePath)

	mod := time.Date(2026, 12, 20, 10, 0, 0, 123456789, time.UTC)
	want := resume.Session{
		Agent:      "claude",
		ID:         "abc",
		Project:    "/repo",
		Title:      "hello",
		SourcePath: "/tmp/abc.jsonl",
		UpdatedAt:  mod,
		Confidence: "high",
	}

	if _, ok := c.Get("claude", want.SourcePath, 100, mod); ok {
		t.Fatal("expected cache miss before Put")
	}

	c.Put("claude", want.SourcePath, 100, mod, want)
	c.Put("codex", "/tmp/guardian.jsonl", 50, mod, resume.Session{})
	if err := c.Flush(); err != nil {
		t.Fatal(err)
	}

	// Reload from disk.
	c2 := OpenFileCache(cachePath)
	got, ok := c2.Get("claude", want.SourcePath, 100, mod)
	if !ok || got.ID != want.ID || got.Title != want.Title {
		t.Fatalf("reloaded Get = (%+v, %v), want %+v", got, ok, want)
	}

	// Negative (empty) entry should also hit.
	emptyGot, ok := c2.Get("codex", "/tmp/guardian.jsonl", 50, mod)
	if !ok || emptyGot.SourcePath != "" {
		t.Fatalf("empty entry Get = (%+v, %v), want empty hit", emptyGot, ok)
	}

	// Different size or modTime must invalidate.
	if _, ok := c2.Get("claude", want.SourcePath, 101, mod); ok {
		t.Fatal("size change did not invalidate cache")
	}
	if _, ok := c2.Get("claude", want.SourcePath, 100, mod.Add(time.Nanosecond)); ok {
		t.Fatal("modTime change did not invalidate cache")
	}
}
