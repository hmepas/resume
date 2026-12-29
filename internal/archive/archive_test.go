package archive

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/hmepas/resume/internal/resume"
)

func TestIsEntryDoesNotHideOrdinaryDirectories(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"work.resume-archive", "20260301T121314Z-not-a-number.resume-pending"} {
		if err := os.Mkdir(filepath.Join(dir, name), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if IsEntry(entry) {
			t.Errorf("unexpectedly hidden: %s", entry.Name())
		}
	}
}

func TestSavePublishesOnlyCompleteEntries(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "nested", "archive")
	parent := filepath.Join(dir, "pi")
	check := func(suffix string) {
		t.Helper()
		entries, err := os.ReadDir(parent)
		if err != nil || len(entries) != 1 || !IsEntry(entries[0]) || filepath.Ext(entries[0].Name()) != suffix {
			t.Fatalf("expected one %s entry, got %v, %v", suffix, entries, err)
		}
	}
	err := Save(dir, resume.Session{Agent: "pi"}, func(e *Entry) error {
		check(pendingSuffix)
		return e.Write("nested/data.json", []byte("{}"))
	})
	if err != nil {
		t.Fatal(err)
	}
	check(suffix)
}

func TestFinishDetachProtectsReplacement(t *testing.T) {
	dir := t.TempDir()
	archived := filepath.Join(dir, "archived")
	if err := os.WriteFile(archived, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(archived)
	if err != nil {
		t.Fatal(err)
	}
	original, staged := filepath.Join(dir, "live"), filepath.Join(dir, "detached")
	for _, occupied := range []bool{false, true} {
		if err := os.WriteFile(staged, []byte("replacement"), 0o600); err != nil {
			t.Fatal(err)
		}
		if occupied {
			if err := os.WriteFile(original, []byte("newest"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		if err := finishDetach(staged, original, info); err == nil {
			t.Fatal("accepted replacement")
		}
		want := map[string]string{original: "replacement", archived: "old"}
		if occupied {
			want[original], want[staged] = "newest", "replacement"
		}
		for path, value := range want {
			if data, err := os.ReadFile(path); err != nil || string(data) != value {
				t.Fatalf("%s: %q, %v", path, data, err)
			}
		}
	}
}

func TestMoveJournalsFailureKeepsEarlierFiles(t *testing.T) {
	dir := t.TempDir()
	first := filepath.Join(dir, "child.jsonl")
	if err := os.WriteFile(first, []byte("original"), 0o600); err != nil {
		t.Fatal(err)
	}
	journals := []Journal{{Path: first}, {Path: filepath.Join(dir, "missing-parent.jsonl")}}
	if err := MoveJournals(dir, resume.Session{Agent: "codex"}, dir, journals); err == nil {
		t.Fatal("moved journals with missing parent")
	}
	if data, err := os.ReadFile(first); err != nil || string(data) != "original" {
		t.Fatalf("child journal: %q, %v", data, err)
	}
	if entries, err := os.ReadDir(filepath.Join(dir, "codex")); err != nil || len(entries) != 0 {
		t.Fatalf("partial backup: %v, %v", entries, err)
	}
}

func TestMoveJournalsRejectsReplacementAfterDiscovery(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "review.jsonl")
	if err := os.WriteFile(path, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(path, path+".old"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("new"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := MoveJournals(dir, resume.Session{Agent: "codex"}, dir, []Journal{{Path: path, Info: info}}); err == nil {
		t.Fatal("moved a journal other than the one identified by discovery")
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != "new" {
		t.Fatalf("replacement: %q, %v", got, err)
	}
	if entries, err := os.ReadDir(filepath.Join(dir, "codex")); err != nil || len(entries) != 0 {
		t.Fatalf("unexpected archive: %v, %v", entries, err)
	}
}

func TestSaveRejectsIncompleteOrUnsafeBackups(t *testing.T) {
	source := t.TempDir()
	file := filepath.Join(source, "session.jsonl")
	if err := os.WriteFile(file, []byte("original"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(file, link); err != nil {
		t.Fatal(err)
	}
	for name, write := range map[string]func(*Entry) error{
		"path traversal": func(e *Entry) error { return e.Write("../unsafe", nil) },
		"symlink":        func(e *Entry) error { return e.Copy(link, "link") },
		"recursive":      func(e *Entry) error { return e.Copy(source, "tree") },
		"duplicate": func(e *Entry) error {
			if err := e.Copy(file, "same"); err != nil {
				t.Fatal(err)
			}
			return e.Write("same", nil)
		},
		"changed": func(e *Entry) error {
			if err := e.Copy(file, "session"); err != nil {
				t.Fatal(err)
			}
			return os.WriteFile(file, []byte("new data appended"), 0o600)
		},
	} {
		t.Run(name, func(t *testing.T) {
			dir := filepath.Join(source, "backups")
			if err := Save(dir, resume.Session{Agent: "pi"}, write); err == nil {
				t.Fatal("expected backup to fail")
			}
			if entries, err := os.ReadDir(filepath.Join(dir, "pi")); err != nil || len(entries) != 0 {
				t.Fatalf("partial backup: %v, %v", entries, err)
			}
		})
	}
}
