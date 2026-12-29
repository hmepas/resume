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

type fakeArchiver struct {
	fakeDeleter
	dir      string
	archived []resume.Session
}

func (a *fakeArchiver) Archive(session resume.Session, dir string) error {
	a.dir = dir
	a.archived = append(a.archived, session)
	return a.err
}

func TestDAndCtrlDUseSameRemovalAction(t *testing.T) {
	s := resume.Session{Agent: "fake", ID: "one"}
	for _, key := range []byte{'d', 4} {
		for _, dir := range []string{"", "/archive"} {
			a := &fakeArchiver{fakeDeleter: fakeDeleter{fakeAdapter: fakeAdapter{id: s.Agent}}}
			p := Picker{archiveDir: dir, adapters: resume.Registry{s.Agent: a}, all: []resume.Session{s}, filtered: []resume.Session{s}}
			verb := "delete"
			if dir != "" {
				verb = "archive"
			}
			if !strings.Contains(p.helpLine(), "d/^d "+verb) {
				t.Fatalf("help = %q", p.helpLine())
			}
			p.handle([]byte{key})
			if p.confirm == nil || p.status != verb+" fake fake scope? y/N" || len(a.deleted)+len(a.archived) != 0 {
				t.Fatalf("key %q: expected %s confirmation, got %q", key, verb, p.status)
			}
			p.handle([]byte("y"))
			if len(p.all) != 0 {
				t.Fatalf("session still visible: %s", p.status)
			}
			if dir == "" {
				if len(a.deleted) != 1 || len(a.archived) != 0 {
					t.Fatal("expected permanent deletion without an archive")
				}
			} else if len(a.deleted) != 0 || len(a.archived) != 1 || a.archived[0] != s || a.dir != dir || p.status != "archived fake session" {
				t.Fatalf("unexpected archive: %+v, status %q", a, p.status)
			}
		}
	}
}

func TestArchiveInSearchNoDeleteFallback(t *testing.T) {
	s := resume.Session{Agent: "fake", ID: "one"}
	a := &fakeArchiver{fakeDeleter: fakeDeleter{fakeAdapter: fakeAdapter{id: s.Agent}, err: errors.New("disk full")}}
	p := Picker{archiveDir: "/backup", adapters: resume.Registry{s.Agent: a}, all: []resume.Session{s}, filtered: []resume.Session{s}, search: true, query: "one"}
	if !strings.Contains(p.helpLine(), "^d archive") {
		t.Fatalf("help = %q", p.helpLine())
	}
	p.handle([]byte{4})
	if p.status != "archive fake fake scope? y/N" || !strings.Contains(p.helpLine(), "confirm archive") {
		t.Fatalf("confirmation = %q, %q", p.status, p.helpLine())
	}
	p.handle([]byte("n"))
	if len(a.archived) != 0 || p.confirm != nil || p.status != "archive canceled" {
		t.Fatalf("cancel: %q, calls: %v", p.status, a.archived)
	}
	p.handle([]byte{4, 'y'})
	if p.status != "archive failed: disk full" || len(p.all) != 1 || len(p.filtered) != 1 || p.query != "one" || len(a.deleted) != 0 {
		t.Fatalf("failed archive: %q, calls: %v", p.status, a.deleted)
	}
	p.adapters[s.Agent] = &a.fakeDeleter
	p.handle([]byte{4})
	if p.confirm != nil || !strings.Contains(p.status, "cannot archive") {
		t.Fatalf("offered deletion without archive support: %q", p.status)
	}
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

func stripANSI(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == 0x1b && i+1 < len(s) && s[i+1] == '[' {
			i += 2
			for i < len(s) && (s[i] < '@' || s[i] > '~') {
				i++
			}
			continue
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

func TestSearchFocusVisualsAndEscHints(t *testing.T) {
	s1 := resume.Session{Agent: "claude", ID: "one", Title: "auth middleware"}
	s2 := resume.Session{Agent: "codex", ID: "two", Title: "other task"}
	p := &Picker{
		width:    100,
		height:   24,
		sessions: []resume.Session{s1, s2},
		filtered: []resume.Session{s1, s2},
		adapters: resume.NewRegistry([]resume.Adapter{
			fakeAdapter{id: "claude", color: resume.ColorRed},
			fakeAdapter{id: "codex", color: resume.ColorGreen},
		}),
		agentWidth: 6,
	}

	selectedRow := func() string {
		var b strings.Builder
		p.renderRow(&b, p.selected, p.filtered[p.selected])
		return b.String()
	}

	// 1. Idle: dim prompt, list row has reverse focus bar, help says esc quit.
	if got := p.queryText(-1); got != dim("/ to search") {
		t.Fatalf("idle queryText = %q, want dim prompt", got)
	}
	if row := selectedRow(); !strings.HasPrefix(row, "\x1b[7m> ") {
		t.Fatalf("idle selected row should have reverse focus bar: %q", row)
	}
	if help := stripANSI(p.helpLine()); !strings.Contains(help, "esc quit") {
		t.Fatalf("idle help = %q, want esc quit", help)
	}

	// 2. Press '/': search input focused with colored background + block cursor,
	// list selection drops reverse bar.
	p.handle([]byte("/"))
	if got := p.queryText(-1); got != "\x1b[7;36m / \x1b[0;7m \x1b[0m" {
		t.Fatalf("empty search queryText = %q", got)
	}
	if row := selectedRow(); strings.Contains(row, "\x1b[7m") || !strings.Contains(row, "\x1b[1;36m> \x1b[0m") {
		t.Fatalf("search-focused selected row should not be reversed: %q", row)
	}
	if help := stripANSI(p.helpLine()); !strings.Contains(help, "esc back to list") {
		t.Fatalf("empty search help = %q, want esc back to list", help)
	}

	// 3. Type query: input shows query + block cursor, help explains two-step Esc.
	p.handle([]byte("auth"))
	if got := p.queryText(-1); got != "\x1b[7;36m / auth\x1b[0;7m \x1b[0m" {
		t.Fatalf("active search queryText = %q", got)
	}
	if help := stripANSI(p.helpLine()); !strings.Contains(help, "esc to list, 2nd clears") {
		t.Fatalf("active search help = %q, want two-step esc hint", help)
	}

	// 4. First Esc: query stays as flat cyan filter (no bg/cursor), focus bar returns to list,
	// help shows esc clear search and / edit.
	p.handle([]byte{27})
	if p.search || p.query != "auth" {
		t.Fatalf("after 1st esc: search=%v query=%q", p.search, p.query)
	}
	if got := p.queryText(-1); got != cyan("/ auth") {
		t.Fatalf("filtered list queryText = %q, want flat cyan filter", got)
	}
	if row := selectedRow(); !strings.HasPrefix(row, "\x1b[7m> ") {
		t.Fatalf("filtered list selected row should regain reverse focus bar: %q", row)
	}
	if help := stripANSI(p.helpLine()); !strings.Contains(help, "esc clear search") || !strings.Contains(help, "/ edit") {
		t.Fatalf("filtered list help = %q, want esc clear search and / edit", help)
	}

	// 5. Second Esc: clears filter and returns to idle state.
	p.handle([]byte{27})
	if p.query != "" {
		t.Fatalf("after 2nd esc: query=%q, want empty", p.query)
	}
	if got := p.queryText(-1); got != dim("/ to search") {
		t.Fatalf("post-clear queryText = %q, want dim prompt", got)
	}
	if help := stripANSI(p.helpLine()); !strings.Contains(help, "esc quit") {
		t.Fatalf("post-clear help = %q, want esc quit", help)
	}
}

func TestEscapeClearsWhitespaceOnlyQuery(t *testing.T) {
	sessions := []resume.Session{{ID: "one", Title: "hello"}}
	p := &Picker{sessions: sessions, filtered: sessions, height: 24}

	p.handle([]byte("/   "))
	if !p.search || p.query != "   " {
		t.Fatalf("unexpected state before esc: search=%v query=%q", p.search, p.query)
	}
	if got := p.handle([]byte{27}); got != "render" || p.search || p.query != "" {
		t.Fatalf("after esc on whitespace query: action=%q search=%v query=%q", got, p.search, p.query)
	}
}

func TestNarrowWidthHeaderAndHelpStayWithinBounds(t *testing.T) {
	p := &Picker{
		width:  40,
		height: 24,
		search: true,
		query:  "very-long-search-query-that-exceeds-width",
	}
	if got := runeWidth(stripANSI(p.headerLine())); got > p.width-1 {
		t.Fatalf("header width = %d, want <= %d (%q)", got, p.width-1, stripANSI(p.headerLine()))
	}
	if got := runeWidth(stripANSI(p.helpLine())); got > p.width-1 {
		t.Fatalf("help width = %d, want <= %d (%q)", got, p.width-1, stripANSI(p.helpLine()))
	}
}
