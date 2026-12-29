package common

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/hmepas/resume/internal/resume"
)

func TestResumeCommand(t *testing.T) {
	args := make([]string, 1, 4)
	args[0] = "--resume"
	session := resume.Session{Agent: "claude", ID: "abc", Project: "/repo"}

	got, err := ResumeCommand(session, args...)
	if err != nil {
		t.Fatal(err)
	}
	want := resume.Command{Name: "claude", Args: []string{"--resume", "abc"}, Dir: "/repo"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ResumeCommand() = %+v, want %+v", got, want)
	}
	if extended := args[:2]; extended[1] != "" {
		t.Fatalf("ResumeCommand() wrote into caller's args backing array: %q", extended)
	}
}

func TestResumeCommandRequiresID(t *testing.T) {
	_, err := ResumeCommand(resume.Session{Agent: "codex", Project: "/repo"}, "resume")
	if err == nil || err.Error() != "codex session has no resume id" {
		t.Fatalf("ResumeCommand() error = %v, want %q", err, "codex session has no resume id")
	}
}

func TestArchiveFileKeepsOriginalDataAndMetadata(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "chat.jsonl")
	s := resume.Session{Agent: "pi", ID: "chat", Title: "Test", Project: "/repo", SourcePath: path}
	archiveDir := filepath.Join(dir, "backups")
	for _, content := range []string{"first\n", "second\n"} {
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := (FileDeleter{}).Archive(s, archiveDir); err != nil {
			t.Fatal(err)
		}
		if Exists(path) {
			t.Fatal("original still exists")
		}
	}
	entries, err := filepath.Glob(filepath.Join(archiveDir, "pi", "*"))
	if err != nil || len(entries) != 2 {
		t.Fatalf("entries: %v, %v", entries, err)
	}
	got := make(map[string]bool)
	for _, entry := range entries {
		data, err := os.ReadFile(filepath.Join(entry, "metadata.json"))
		if err != nil {
			t.Fatal(err)
		}
		var meta struct {
			resume.Session
			ArchivedAt string `json:"archived_at"`
		}
		if err := json.Unmarshal(data, &meta); err != nil || meta.Session != s || meta.ArchivedAt == "" {
			t.Fatalf("metadata = %+v, %v", meta, err)
		}
		file := filepath.Join(entry, "files", "chat.jsonl")
		data, err = os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		got[string(data)] = true
		// Original files retain their mode inside the private archive tree.
		for _, p := range []string{entry, filepath.Dir(file), filepath.Join(entry, "metadata.json")} {
			if info, err := os.Stat(p); err != nil || info.Mode().Perm()&0o077 != 0 {
				t.Errorf("expected private permissions for %s: %v, %v", p, info, err)
			}
		}
	}
	if !got["first\n"] || !got["second\n"] {
		t.Fatalf("backups: %v", got)
	}
}

func TestArchivePreservesWritesThroughOpenFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "chat.jsonl")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteString("first\n"); err != nil {
		t.Fatal(err)
	}
	if err := (FileDeleter{}).Archive(resume.Session{Agent: "pi", SourcePath: path}, dir); err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString("after archive\n"); err != nil {
		t.Fatal(err)
	}
	files, err := filepath.Glob(filepath.Join(dir, "pi", "*.resume-archive", "files", "chat.jsonl"))
	if err != nil || len(files) != 1 {
		t.Fatalf("archived files: %v, %v", files, err)
	}
	if data, err := os.ReadFile(files[0]); err != nil || string(data) != "first\nafter archive\n" {
		t.Fatalf("archived data: %q, %v", data, err)
	}
}

func TestArchiveFailureKeepsFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "chat.jsonl")
	if err := os.WriteFile(path, []byte("original"), 0o600); err != nil {
		t.Fatal(err)
	}
	s := resume.Session{Agent: "pi", SourcePath: path}
	if err := (FileDeleter{}).Archive(s, path); err == nil {
		t.Fatal("expected archive to a non-directory to fail")
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "original" {
		t.Fatalf("source after failed archive: %q, %v", data, err)
	}
}

func TestFileDeleterRemovesSourceFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "session.jsonl")
	if err := os.WriteFile(path, []byte("{}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := (FileDeleter{}).Delete(resume.Session{SourcePath: path}); err != nil {
		t.Fatal(err)
	}
	if Exists(path) {
		t.Fatal("Delete() left the session file in place")
	}
}
