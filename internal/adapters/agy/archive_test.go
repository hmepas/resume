package agy

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/hmepas/resume/internal/resume"
)

func archiveFixture(t *testing.T) (string, string, resume.Session) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	return filepath.Join(home, ".gemini", "antigravity-cli"), t.TempDir(), resume.Session{Agent: "agy", ID: "target"}
}

func TestArchiveConversationTree(t *testing.T) {
	root, dir, session := archiveFixture(t)
	db := createDB(t, root, true, []row{
		{id: "target"}, {id: "child", parent: "target"},
		{id: "leaf", parent: "child", title: "deep"}, {id: "keep"},
	})
	execDB(t, db, `INSERT INTO conversation_parents VALUES ('external', 'leaf'), ('keep', 'other')`)
	paths := []string{"conversations/target.db", "conversations/target.db-wal", "conversations/target.db-shm",
		"annotations/child.pbtxt", "brain/leaf/nested/log.txt"}
	for _, name := range paths {
		writeFile(t, filepath.Join(root, name), name)
	}
	writeFile(t, transcriptPath(root, "keep"), "keep")
	writeFile(t, transcriptPath(root, "leaf"), "{}\n")
	leaf, err := os.Stat(transcriptPath(root, "leaf"))
	if err != nil {
		t.Fatal(err)
	}
	if err := (Adapter{}).Archive(session, dir); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(filepath.Join(dir, "agy"))
	if err != nil || len(entries) != 1 {
		t.Fatalf("archive entries: %v, %v", entries, err)
	}
	files := filepath.Join(dir, "agy", entries[0].Name(), "files")
	if info, err := os.Stat(transcriptPath(files, "leaf")); err != nil || !os.SameFile(info, leaf) {
		t.Fatalf("archived descendant transcript did not retain its inode: %v", err)
	}
	for _, name := range paths {
		data, err := os.ReadFile(filepath.Join(files, name))
		if err != nil || string(data) != name {
			t.Errorf("backup of %s: %q, %v", name, data, err)
		}
		if _, err := os.Stat(filepath.Join(root, name)); !os.IsNotExist(err) {
			t.Errorf("original %s: %v", name, err)
		}
	}
	for _, path := range []string{filepath.Join(files, summariesDB), transcriptPath(files, "keep")} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Errorf("unexpected backup %s: %v", path, err)
		}
	}
	if _, err := os.Stat(transcriptPath(root, "keep")); err != nil {
		t.Fatal(err)
	}
	for _, table := range []string{"conversation_summaries", "conversations_fts", "conversation_parents"} {
		data, err := os.ReadFile(filepath.Join(files, table+".json"))
		if err != nil {
			t.Fatal(err)
		}
		var rows []map[string]any
		if err := json.Unmarshal(data, &rows); err != nil {
			t.Fatal(err)
		}
		want := map[string]bool{"target": true, "child": true, "leaf": true}
		if table == "conversation_parents" {
			delete(want, "target")
			want["external"] = true
		}
		for _, r := range rows {
			id, _ := r["conversation_id"].(string)
			if !want[id] || (table == "conversation_summaries" && id == "leaf" && r["title"] != "deep") {
				t.Errorf("unexpected %s row: %v", table, r)
			}
			delete(want, id)
		}
		if len(want) != 0 {
			t.Errorf("missing %s rows: %v", table, want)
		}
		count := "SELECT COUNT(*) FROM " + table
		if countRows(t, db, count) != 1 || countRows(t, db, count+" WHERE conversation_id='keep'") != 1 {
			t.Errorf("wrong remaining rows in %s", table)
		}
	}
}

func TestArchiveSummaryOnly(t *testing.T) {
	root, dir, session := archiveFixture(t)
	db := createDB(t, root, false, []row{{id: session.ID}})
	execDB(t, db, `DROP TABLE conversations_fts`, `DROP TABLE conversation_parents`)
	if err := (Adapter{}).Archive(session, dir); err != nil {
		t.Fatal(err)
	}
	if countRows(t, db, `SELECT COUNT(*) FROM conversation_summaries`) != 0 {
		t.Fatal("summary not removed")
	}
}

func TestArchiveFailureKeepsOriginals(t *testing.T) {
	for _, name := range []string{"empty dir", "missing DB", "missing summary", "missing source", "unsafe child", "copy error", "linked directory", "locked child"} {
		t.Run(name, func(t *testing.T) {
			root, dir, session := archiveFixture(t)
			child := "child"
			if name == "unsafe child" {
				child = "../escape"
			}
			rows := []row{{id: session.ID}, {id: child, parent: session.ID}}
			if name == "missing summary" {
				rows = rows[1:]
			}
			var db string
			if name != "missing DB" {
				db = createDB(t, root, false, rows)
			}
			parentFile, childFile := transcriptPath(root, session.ID), transcriptPath(root, "child")
			writeFile(t, parentFile, "original")
			writeFile(t, childFile, "original")
			switch name {
			case "empty dir":
				dir = ""
			case "missing source":
				session.SourcePath = filepath.Join(root, "conversations", session.ID+".db")
			case "copy error":
				if err := os.Symlink(childFile, filepath.Join(root, "brain", session.ID, "link")); err != nil {
					t.Fatal(err)
				}
			case "linked directory":
				if err := os.Symlink(root, filepath.Join(root, "conversations")); err != nil {
					t.Fatal(err)
				}
			case "locked child":
				unlock, err := lockPresence(root, child)
				if err != nil {
					t.Fatal(err)
				}
				defer unlock()
			}
			if err := (Adapter{}).Archive(session, dir); err == nil {
				t.Fatal("archive unexpectedly succeeded")
			}
			for _, path := range []string{parentFile, childFile} {
				if data, err := os.ReadFile(path); err != nil || string(data) != "original" {
					t.Errorf("original %s: %q, %v", path, data, err)
				}
			}
			if db == "" {
				return
			}
			for table, want := range map[string]int{
				"conversation_summaries": len(rows),
				"conversations_fts":      len(rows),
				"conversation_parents":   1,
			} {
				if got := countRows(t, db, "SELECT COUNT(*) FROM "+table); got != want {
					t.Errorf("%s: got %d rows, want %d", table, got, want)
				}
			}
		})
	}
}
