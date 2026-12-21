package tui

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/hmepas/resume/internal/resume"
)

func TestFilterSessionsPriority(t *testing.T) {
	sessions := []resume.Session{
		{ID: "transcript", SourcePath: "/hit"},
		{ID: "title", Title: "abc", UpdatedAt: time.Now()},
		{ID: "path", Project: "/work/xAbCy"},
		{ID: "partial-ABC", Project: "/abc"},
		{ID: "abc"},
		{ID: "miss", Project: "/a/b/c"},
	}
	got := filterSessions(sessions, "AbC", map[string]bool{"/hit": true})
	want := []string{"abc", "partial-ABC", "path", "title", "transcript"}
	if len(got) != len(want) {
		t.Fatalf("got %d matches, want %d", len(got), len(want))
	}
	for i, id := range want {
		if got[i].ID != id {
			t.Errorf("match %d: got %q, want %q", i, got[i].ID, id)
		}
	}
}

func TestFilterSessionsContentUnion(t *testing.T) {
	titleHit := resume.Session{Title: "fix payment bug", SourcePath: "/a"}
	contentHit := resume.Session{Title: "unrelated", SourcePath: "/b", UpdatedAt: time.Now()}
	miss := resume.Session{Title: "nothing here", SourcePath: "/c"}
	sessions := []resume.Session{miss, contentHit, titleHit}

	got := filterSessions(sessions, "payment", map[string]bool{"/b": true})
	if len(got) != 2 {
		t.Fatalf("expected 2 matches, got %d", len(got))
	}
	if got[0].SourcePath != "/a" {
		t.Errorf("title match should rank first, got %q", got[0].SourcePath)
	}
	if got[1].SourcePath != "/b" {
		t.Errorf("content match should be included, got %q", got[1].SourcePath)
	}
}

func TestContentSearcher(t *testing.T) {
	s := newContentSearcher()
	if s.tool == nil {
		t.Skip("no rg/ag/grep available")
	}
	dir := t.TempDir()
	hit := filepath.Join(dir, "hit.jsonl")
	miss := filepath.Join(dir, "miss.jsonl")
	if err := os.WriteFile(hit, []byte("{\"text\":\"NeEdLe here\"}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(miss, []byte("{\"text\":\"nothing\"}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	sessions := []resume.Session{{SourcePath: hit}, {SourcePath: miss}}

	got := s.matches(sessions, "needle")
	if !got[hit] || got[miss] {
		t.Fatalf("expected only %q to match, got %v", hit, got)
	}
	if s.matches(sessions, "x") != nil {
		t.Fatal("single-rune query should not trigger a scan")
	}
}

func TestFilterSessionsNoContentSet(t *testing.T) {
	sessions := []resume.Session{{Title: "hello world", SourcePath: "/a"}}
	if got := filterSessions(sessions, "zzz", nil); len(got) != 0 {
		t.Fatalf("expected no matches, got %d", len(got))
	}
}

func TestContentSearcherPrefixNarrowingAndCaching(t *testing.T) {
	s := newContentSearcher()
	if s.tool == nil {
		t.Skip("no rg/ag/grep available")
	}
	dir := t.TempDir()
	a := filepath.Join(dir, "a.jsonl")
	b := filepath.Join(dir, "b.jsonl")
	c := filepath.Join(dir, "c.jsonl")
	for path, body := range map[string]string{
		a: "payment gateway timeout\n",
		b: "payment ok\n",
		c: "unrelated transcript\n",
	} {
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	sessions := []resume.Session{{SourcePath: a}, {SourcePath: b}, {SourcePath: c}}

	got := s.matches(sessions, "pay")
	if !got[a] || !got[b] || got[c] {
		t.Fatalf("pay matches = %v", got)
	}

	// Subset (like Tab harness switch) must be an instant lookup hit.
	if sub, ready := s.lookup([]resume.Session{{SourcePath: a}}, "pay"); !ready || !sub[a] {
		t.Fatalf("subset lookup = (%v, %v), want ready hit", sub, ready)
	}

	// Narrowing to "payment gateway" only matches a.
	got2 := s.matches(sessions, "payment gateway")
	if !got2[a] || got2[b] || got2[c] {
		t.Fatalf("payment gateway matches = %v", got2)
	}

	// Searching a query with 0 matches makes any longer extension an instant lookup hit.
	gotNone := s.matches(sessions, "zzzz")
	if len(gotNone) != 0 {
		t.Fatalf("zzzz matches = %v, want empty", gotNone)
	}
	if ext, ready := s.lookup(sessions, "zzzzz"); !ready || len(ext) != 0 {
		t.Fatalf("narrowed empty lookup = (%v, %v), want (empty, true)", ext, ready)
	}
}

func TestContentSearcherASCIIBoundaryAndBinary(t *testing.T) {
	dir := t.TempDir()
	boundary := filepath.Join(dir, "boundary.jsonl")
	// Place needle straddling the 64KB chunk boundary.
	data := make([]byte, 64*1024-3)
	for i := range data {
		data[i] = 'a'
	}
	data = append(data, []byte("NeEdLe")...)
	if err := os.WriteFile(boundary, data, 0o644); err != nil {
		t.Fatal(err)
	}

	binaryFile := filepath.Join(dir, "bin.db")
	if err := os.WriteFile(binaryFile, []byte("SQLite\x00needle"), 0o644); err != nil {
		t.Fatal(err)
	}

	s := newContentSearcher()
	if s.tool == nil {
		t.Skip("no rg/ag/grep available")
	}
	sessions := []resume.Session{{SourcePath: boundary}, {SourcePath: binaryFile}}
	got := s.matches(sessions, "needle")
	if !got[boundary] {
		t.Fatal("missed match straddling 64KB chunk boundary")
	}
	if got[binaryFile] {
		t.Fatal("binary file should be skipped like ripgrep")
	}
}

func TestFilterIndexedMatchesFilterSessions(t *testing.T) {
	now := time.Now()
	sessions := []resume.Session{
		{Agent: "claude", ID: "abc-1", Project: "/work/app", Title: "Fix поиск и баг", SourcePath: "/1", UpdatedAt: now},
		{Agent: "pi", ID: "def-2", Project: "/work/other", Title: "Refactor parser", SourcePath: "/2", UpdatedAt: now.Add(-time.Minute)},
		{Agent: "codex", ID: "ghi-3", Project: "/tmp/abc", Title: "Empty", SourcePath: "/3", UpdatedAt: now.Add(-2 * time.Minute)},
	}
	idx := buildSessionIndex(sessions)
	content := map[string]bool{"/2": true}

	for _, q := range []string{"abc", "поиск", "refpar", "cl", "zzz"} {
		want := filterSessions(sessions, q, content)
		got := filterIndexed(idx, q, content)
		if len(got) != len(want) {
			t.Fatalf("query %q: len(got)=%d, want %d", q, len(got), len(want))
		}
		for i := range want {
			if got[i].ID != want[i].ID {
				t.Errorf("query %q [%d]: got %q, want %q", q, i, got[i].ID, want[i].ID)
			}
		}
	}
}
