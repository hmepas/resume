package tui

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hmepas/resume/internal/resume"
)

func TestToggleSessionPath(t *testing.T) {
	s := resume.Session{Project: "/long/path/to/projects/resume", Title: "pick me"}
	p := Picker{width: 80, sessions: []resume.Session{s}}
	row := func() string {
		var b strings.Builder
		p.renderRow(&b, 1, s)
		return b.String()
	}
	before := row()
	p.handle([]byte("p"))
	if got := row(); !strings.Contains(got, "…") || !strings.Contains(got, "/resume  pick me") {
		t.Fatalf("expected path tail before title: %q", got)
	}
	p.handle([]byte("p"))
	if strings.Contains(before, "/resume") || row() != before {
		t.Fatal("expected original row without path")
	}
	p.handle([]byte("/p"))
	if p.query != "p" || p.showPath {
		t.Fatal("p should type into search")
	}
}

func TestCtrlDAsksDeleteInSearchMode(t *testing.T) {
	session := resume.Session{
		Agent:      "claude",
		ID:         "abc",
		SourcePath: "/tmp/session.jsonl",
	}
	p := &Picker{
		sessions: []resume.Session{session},
		filtered: []resume.Session{session},
		search:   true,
		query:    "cla",
		adapters: resume.NewRegistry([]resume.Adapter{&fakeDeleter{fakeAdapter: fakeAdapter{id: "claude"}}}),
	}

	if got := p.handle([]byte{4}); got != "render" {
		t.Fatalf("handle(ctrl-d) = %q, want render", got)
	}
	if p.confirm == nil {
		t.Fatal("handle(ctrl-d) did not open delete confirmation")
	}
	if p.query != "cla" {
		t.Fatalf("query = %q, want unchanged", p.query)
	}
}

func TestDTypesInSearchMode(t *testing.T) {
	session := resume.Session{Agent: "claude", SourcePath: "/tmp/session.jsonl"}
	p := &Picker{
		sessions: []resume.Session{session},
		filtered: []resume.Session{session},
		search:   true,
	}

	if got := p.handle([]byte("d")); got != "render" {
		t.Fatalf("handle(d) = %q, want render", got)
	}
	if p.confirm != nil {
		t.Fatal("handle(d) opened delete confirmation in search mode")
	}
	if p.query != "d" {
		t.Fatalf("query = %q, want d", p.query)
	}
}

func TestCtrlJAndCtrlKMoveSelection(t *testing.T) {
	sessions := []resume.Session{
		{Agent: "claude", SourcePath: "/tmp/one.jsonl"},
		{Agent: "codex", SourcePath: "/tmp/two.jsonl"},
	}
	p := &Picker{
		sessions: sessions,
		filtered: sessions,
	}

	if got := p.handle([]byte{10}); got != "render" {
		t.Fatalf("handle(ctrl-j) = %q, want render", got)
	}
	if p.selected != 1 {
		t.Fatalf("selected after ctrl-j = %d, want 1", p.selected)
	}
	if got := p.handle([]byte{11}); got != "render" {
		t.Fatalf("handle(ctrl-k) = %q, want render", got)
	}
	if p.selected != 0 {
		t.Fatalf("selected after ctrl-k = %d, want 0", p.selected)
	}
}

func TestEscapePreservesThenClearsSearchThenQuits(t *testing.T) {
	sessions := []resume.Session{{ID: "one", Title: "match one"}, {ID: "two", Title: "match two"}, {ID: "other", Title: "other"}}
	p := &Picker{sessions: sessions, filtered: sessions[:2], query: "match", search: true, selected: 1, height: 24}
	if got := p.handle([]byte{27}); got != "render" || p.search || p.query != "match" || len(p.filtered) != 2 || p.selected != 1 {
		t.Fatalf("first escape: action=%q picker=%+v", got, p)
	}
	p.handle([]byte("k"))
	if p.selected != 0 || p.query != "match" {
		t.Fatal("navigation did not preserve search")
	}
	if got := p.handle([]byte{27}); got != "render" || p.query != "" || len(p.filtered) != 3 {
		t.Fatalf("second escape: action=%q picker=%+v", got, p)
	}
	if got := p.handle([]byte{27}); got != "cancel" {
		t.Fatalf("third escape = %q", got)
	}
}

type fakeAdapter struct {
	id    string
	color resume.Color
}

func (a fakeAdapter) ID() string                                      { return a.id }
func (a fakeAdapter) Color() resume.Color                             { return a.color }
func (fakeAdapter) Sessions(resume.Context) ([]resume.Session, error) { return nil, nil }
func (fakeAdapter) Command(resume.Session) (resume.Command, error) {
	return resume.Command{}, nil
}

type fakeDeleter struct {
	fakeAdapter
	err     error
	deleted []resume.Session
}

func (*fakeDeleter) DeleteScope() string { return "fake scope" }

func (d *fakeDeleter) Delete(session resume.Session) error {
	d.deleted = append(d.deleted, session)
	return d.err
}

func TestAskDeleteOpensConfirmationForDeleter(t *testing.T) {
	session := resume.Session{Agent: "fake", ID: "abc"}
	p := &Picker{
		sessions: []resume.Session{session},
		filtered: []resume.Session{session},
		adapters: resume.NewRegistry([]resume.Adapter{&fakeDeleter{fakeAdapter: fakeAdapter{id: "fake"}}}),
	}

	p.askDelete()
	if p.confirm == nil || *p.confirm != session {
		t.Fatalf("confirm = %v, want %#v", p.confirm, session)
	}
	if p.status != "delete fake fake scope? y/N" {
		t.Fatalf("status = %q", p.status)
	}
}

func TestAskDeleteRefusesNonDeleter(t *testing.T) {
	session := resume.Session{Agent: "plain", ID: "abc"}
	p := &Picker{
		sessions: []resume.Session{session},
		filtered: []resume.Session{session},
		adapters: resume.NewRegistry([]resume.Adapter{fakeAdapter{id: "plain"}}),
	}

	p.askDelete()
	if p.confirm != nil {
		t.Fatal("askDelete opened confirmation for non-deleter agent")
	}
	if p.status != "cannot delete: plain sessions cannot be deleted" {
		t.Fatalf("status = %q", p.status)
	}
}

func TestDeleteConfirmedDeletesThroughAdapter(t *testing.T) {
	deleter := &fakeDeleter{fakeAdapter: fakeAdapter{id: "fake"}}
	deleted := resume.Session{Agent: "fake", ID: "one", SourcePath: "/tmp/one"}
	kept := resume.Session{Agent: "fake", ID: "two", SourcePath: "/tmp/two"}
	p := &Picker{
		all:      []resume.Session{deleted, kept},
		limit:    1,
		sessions: []resume.Session{deleted},
		filtered: []resume.Session{deleted},
		confirm:  &deleted,
		adapters: resume.NewRegistry([]resume.Adapter{deleter}),
	}

	p.deleteConfirmed()
	if len(deleter.deleted) != 1 || deleter.deleted[0] != deleted {
		t.Fatalf("Delete calls = %#v, want once with %#v", deleter.deleted, deleted)
	}
	if len(p.sessions) != 1 || p.sessions[0] != kept {
		t.Fatalf("sessions after delete = %#v, want only %#v", p.sessions, kept)
	}
	if p.status != "deleted fake session" {
		t.Fatalf("status = %q", p.status)
	}
}

func TestDeleteConfirmedKeepsSessionOnError(t *testing.T) {
	deleter := &fakeDeleter{fakeAdapter: fakeAdapter{id: "fake"}, err: errors.New("boom")}
	session := resume.Session{Agent: "fake", ID: "one", SourcePath: "/tmp/one"}
	p := &Picker{
		sessions: []resume.Session{session},
		filtered: []resume.Session{session},
		confirm:  &session,
		adapters: resume.NewRegistry([]resume.Adapter{deleter}),
	}

	p.deleteConfirmed()
	if len(p.sessions) != 1 || p.sessions[0] != session {
		t.Fatalf("sessions after failed delete = %#v, want %#v", p.sessions, session)
	}
	if p.status != "delete failed: boom" {
		t.Fatalf("status = %q", p.status)
	}
}

func TestLimitAndHarnessSearch(t *testing.T) {
	p := &Picker{limit: 2, height: 5, sessions: []resume.Session{
		{Agent: "pi"}, {Agent: "pi"}, {Agent: "pi", Title: "needle"},
		{Agent: "codex", Title: "needle"}, {Agent: "pi", Title: "needle"},
	}}
	p.refilter()
	p.handle([]byte("\x1b[6~"))
	if len(p.filtered) != 2 || p.selected != 1 || p.offset != 1 {
		t.Fatal("expected second row of limited list")
	}
	p.handle([]byte("/needle"))
	if len(p.filtered) != 3 || p.offset != 0 {
		t.Fatal("search missed older sessions")
	}
	p.handle([]byte("\t"))
	if !p.search || len(p.filtered) != 1 || p.filtered[0].Agent != "codex" {
		t.Fatal("expected only codex match")
	}
	p.handle([]byte("\t"))
	if p.agent != "pi" || len(p.filtered) != 2 || p.total != 4 {
		t.Fatal("expected both older pi matches")
	}
	p.handle([]byte{27})
	p.handle([]byte{27})
	if p.agent != "pi" || len(p.filtered) != 2 || p.filtered[0].Title != "" {
		t.Fatal("clearing search should restore limited harness list")
	}
	p.handle([]byte("\t"))
	if p.agent != "" || p.total != 5 {
		t.Fatal("expected all harnesses")
	}
}

func TestAgentColorCodeComesFromAdapter(t *testing.T) {
	p := &Picker{adapters: resume.NewRegistry([]resume.Adapter{fakeAdapter{id: "fake", color: resume.ColorCyan}})}

	if got := p.agentColorCode("fake"); got != "36" {
		t.Fatalf("fake color = %q, want 36", got)
	}
	if got := p.agentColorCode("unknown"); got != "" {
		t.Fatalf("unknown color = %q, want empty", got)
	}
}

func TestAgentWidthFitsLongestID(t *testing.T) {
	adapters := resume.NewRegistry([]resume.Adapter{
		fakeAdapter{id: "pi"},
		fakeAdapter{id: "longest-id"},
		fakeAdapter{id: "medium"},
	})

	if got := agentWidth(adapters); got != len("longest-id") {
		t.Fatalf("agentWidth = %d, want %d", got, len("longest-id"))
	}
}

func TestSTogglesSubagents(t *testing.T) {
	all := []resume.Session{
		{Agent: "pi", SourcePath: "/tmp/sub.jsonl", Subagent: true},
		{Agent: "pi", SourcePath: "/tmp/top.jsonl"},
	}
	p := &Picker{all: all, sessions: resume.Visible(all, false, 0), content: newContentSearcher(), height: 24}
	p.filtered = p.sessions

	p.handle([]byte("s"))
	if !p.subagents || len(p.filtered) != 2 {
		t.Fatalf("after s: subagents = %v, filtered = %d; want true, 2", p.subagents, len(p.filtered))
	}
	p.handle([]byte("ы"))
	if p.subagents || len(p.filtered) != 1 {
		t.Fatalf("after ы: subagents = %v, filtered = %d; want false, 1", p.subagents, len(p.filtered))
	}

	p.search = true
	p.handle([]byte("s"))
	if p.subagents || p.query != "s" {
		t.Fatalf("s in search: subagents = %v, query = %q; want false, s", p.subagents, p.query)
	}
}

func TestAsyncSearchUpdatesResultsAndPreservesSelection(t *testing.T) {
	dir := t.TempDir()
	titleFile := filepath.Join(dir, "title.jsonl")
	contentFile := filepath.Join(dir, "content.jsonl")
	if err := os.WriteFile(titleFile, []byte("nothing\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(contentFile, []byte("secret needle inside transcript\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	s1 := resume.Session{Agent: "claude", ID: "one", Title: "needle one", SourcePath: titleFile}
	s2 := resume.Session{Agent: "claude", ID: "two", Title: "needle two", SourcePath: titleFile}
	s3 := resume.Session{Agent: "pi", ID: "three", Title: "unrelated", SourcePath: contentFile}

	wakeR, wakeW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer wakeR.Close()
	defer wakeW.Close()

	cs := newContentSearcher()
	if cs.tool == nil {
		t.Skip("no rg/ag/grep available")
	}

	p := &Picker{
		all:      []resume.Session{s1, s2, s3},
		sessions: []resume.Session{s1, s2, s3},
		content:  cs,
		async:    true,
		searchCh: make(chan asyncSearchResult, 8),
		wakeW:    wakeW,
		height:   24,
	}
	defer p.cancelSearch()

	// Typing query immediately shows metadata matches without blocking.
	p.handle([]byte("/needle"))
	if len(p.filtered) != 2 {
		t.Fatalf("immediate filtered = %d, want 2 metadata matches", len(p.filtered))
	}
	// Move selection to second metadata match before content results arrive.
	p.handle([]byte{10}) // ctrl-j
	if p.selected != 1 || p.filtered[p.selected].ID != "two" {
		t.Fatalf("selected = %d (%q), want 1 (two)", p.selected, p.filtered[p.selected].ID)
	}

	// Wait for wakeup byte from background search.
	var buf [16]byte
	if _, err := wakeR.Read(buf[:]); err != nil {
		t.Fatal(err)
	}
	if !p.drainSearchResults() {
		t.Fatal("expected async search result")
	}
	if len(p.filtered) != 3 {
		t.Fatalf("after async merge filtered = %d, want 3", len(p.filtered))
	}
	if p.filtered[p.selected].ID != "two" {
		t.Fatalf("selection shifted to %q, want two", p.filtered[p.selected].ID)
	}
	if p.filtered[2].ID != "three" {
		t.Fatalf("content match = %q, want three", p.filtered[2].ID)
	}
}
