package codex

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/hmepas/resume/internal/resume"
)

func TestGuardianFilteringAndDeletion(t *testing.T) {
	t.Run("delete", func(t *testing.T) { testRemoveJournals(t, false) })
	t.Run("archive", func(t *testing.T) { testRemoveJournals(t, true) })
}

func testRemoveJournals(t *testing.T, archive bool) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	write := func(id, owner, parent, source, dir string) string {
		t.Helper()
		p := filepath.Join(home, ".codex", dir, id+".jsonl")
		if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
			t.Fatal(err)
		}
		obj := map[string]any{"type": "session_meta", "payload": map[string]any{"id": id, "session_id": owner, "parent_thread_id": parent, "thread_source": source, "cwd": "/project"}}
		b, _ := json.Marshal(obj)
		if err := os.WriteFile(p, append(b, '\n'), 0600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	root := write("root", "root", "", "user", "sessions")
	direct := write("review", "root", "root", "guardian_review", "sessions")
	child := write("child", "root", "root", "subagent", "sessions")
	nested := write("nested", "", "child", "guardian_review", "archived_sessions")
	unrelated := write("other", "elsewhere", "elsewhere", "guardian_review", "sessions")
	orphan := write("orphan", "missing", "missing", "guardian_review", "sessions")
	sessions, err := (Adapter{}).Sessions(resume.Context{All: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(sessions) != 2 {
		t.Fatalf("visible sessions: %#v", sessions)
	}
	session := resume.Session{Agent: "codex", ID: "root", SourcePath: root}
	if archive {
		// Even when placed under sessions, backups must not appear in scans.
		dir := filepath.Join(home, ".codex", "sessions", "backups")
		if err := (Adapter{}).Archive(session, dir); err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{"sessions/root.jsonl", "sessions/review.jsonl", "archived_sessions/nested.jsonl"} {
			matches, err := filepath.Glob(filepath.Join(dir, "codex", "*", "files", name))
			if err != nil || len(matches) != 1 {
				t.Errorf("missing archived journal %s: %v, %v", name, matches, err)
			}
		}
		if got, err := (Adapter{}).Sessions(resume.Context{All: true}); err != nil || len(got) != 1 || got[0].ID != "child" {
			t.Fatalf("after archive: %+v, %v", got, err)
		}
	} else if err := (Adapter{}).Delete(session); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{root, direct, nested} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Errorf("not deleted: %s (%v)", p, err)
		}
	}
	for _, p := range []string{child, unrelated, orphan} {
		if _, err := os.Stat(p); err != nil {
			t.Errorf("not retained: %s (%v)", p, err)
		}
	}
}

func TestArchiveRefusesStaleSelection(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	path := filepath.Join(home, ".codex", "sessions", "chat.jsonl")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	data := `{"type":"session_meta","payload":{"id":"replacement","cwd":"/project"}}`
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	selected := resume.Session{Agent: "codex", ID: "original", SourcePath: path}
	if err := (Adapter{}).Archive(selected, t.TempDir()); err == nil {
		t.Fatal("archived a different session from the one selected")
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != data {
		t.Fatalf("replacement: %q, %v", got, err)
	}
}

func TestLegacyGuardianHidden(t *testing.T) {
	p := filepath.Join(t.TempDir(), "legacy.jsonl")
	err := os.WriteFile(p, []byte(`{"type":"session_meta","payload":{"id":"review","cwd":"/project","source":{"subagent":{"other":"guardian"}}}}`), 0600)
	if err != nil {
		t.Fatal(err)
	}
	if s := parseSession(p, nil); s.SourcePath != "" {
		t.Fatalf("guardian visible: %#v", s)
	}
}

func TestSubagentSessionsFlagged(t *testing.T) {
	cases := map[string]bool{
		`{"type":"session_meta","payload":{"id":"a","cwd":"/p","originator":"codex-tui","source":"vscode"}}`:                                   false,
		`{"type":"session_meta","payload":{"id":"a","cwd":"/p","originator":"pi-subagents","source":"vscode"}}`:                                true,
		`{"type":"session_meta","payload":{"id":"a","cwd":"/p","thread_source":"subagent","parent_thread_id":"root"}}`:                         true,
		`{"type":"session_meta","payload":{"id":"a","cwd":"/p","source":{"subagent":{"thread_spawn":{"parent_thread_id":"root","depth":1}}}}}`: true,
		`{"type":"session_meta","payload":{"id":"a","cwd":"/p","source":{"subagent":"review"}}}`:                                               true,
	}
	for line, want := range cases {
		p := filepath.Join(t.TempDir(), "s.jsonl")
		if err := os.WriteFile(p, []byte(line+"\n"), 0600); err != nil {
			t.Fatal(err)
		}
		if got := parseSession(p, nil).Subagent; got != want {
			t.Errorf("Subagent = %v, want %v for %s", got, want, line)
		}
	}
}
