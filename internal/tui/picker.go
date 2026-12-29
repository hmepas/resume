package tui

import (
	"context"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/hmepas/resume/internal/resume"
)

type Options struct {
	Limit      int
	Subagents  bool
	ArchiveDir string
}

type PickResult struct {
	Session resume.Session
	OK      bool
}

type asyncSearchResult struct {
	gen     uint64
	matched map[string]bool
}

const searchDebounce = 15 * time.Millisecond

type Picker struct {
	agent        string
	total        int
	in           *os.File
	out          *os.File
	all          []resume.Session
	limit        int
	subagents    bool
	sessions     []resume.Session
	index        []indexedSession
	filtered     []resume.Session
	query        string
	search       bool
	showPath     bool
	selected     int
	offset       int
	width        int
	height       int
	topLine      int
	status       string
	confirm      *resume.Session
	archiveDir   string
	content      *contentSearcher
	adapters     resume.Registry
	agentWidth   int
	batchDepth   int
	dirtyFilter  bool
	async        bool
	searchGen    uint64
	searchCancel context.CancelFunc
	searchCh     chan asyncSearchResult
	wakeW        *os.File
}

func CanRun(in, out *os.File) bool {
	return isTerminal(in) && isTerminal(out)
}

func Pick(in, out *os.File, all []resume.Session, adapters resume.Registry, opts Options) (PickResult, error) {
	if len(all) == 0 {
		return PickResult{}, nil
	}

	raw, err := makeRaw(in)
	if err != nil {
		return PickResult{}, err
	}
	defer raw.restore()

	wakeR, wakeW, pipeErr := os.Pipe()
	if pipeErr == nil {
		defer wakeR.Close()
		defer wakeW.Close()
	}

	sessions := resume.Visible(all, opts.Subagents, 0)
	p := &Picker{
		in:         in,
		out:        out,
		all:        all,
		limit:      opts.Limit,
		subagents:  opts.Subagents,
		archiveDir: opts.ArchiveDir,
		sessions:   sessions,
		index:      buildSessionIndex(sessions),
		content:    newContentSearcher(),
		adapters:   adapters,
		agentWidth: agentWidth(adapters),
		async:      pipeErr == nil,
		searchCh:   make(chan asyncSearchResult, 8),
		wakeW:      wakeW,
	}
	defer p.cancelSearch()
	p.refilter()

	fmt.Fprint(out, "\x1b[?1049h\x1b[?25l\x1b[?1000h\x1b[?1006h")
	defer fmt.Fprint(out, "\x1b[?1006l\x1b[?1000l\x1b[?25h\x1b[?1049l")

	p.render()
	buf := make([]byte, 256)
	var wakeBuf [64]byte
	for {
		if p.async {
			inReady, wakeReady, err := waitInputOrWake(int(in.Fd()), int(wakeR.Fd()))
			if err != nil {
				return PickResult{}, err
			}
			if wakeReady {
				_, _ = wakeR.Read(wakeBuf[:])
				if p.drainSearchResults() {
					p.render()
				}
			}
			if !inReady {
				continue
			}
		}

		n, err := in.Read(buf)
		if err != nil {
			return PickResult{}, err
		}
		if n == 0 {
			continue
		}
		action := p.handle(buf[:n])
		switch action {
		case "render":
			p.render()
		case "accept":
			if len(p.filtered) == 0 {
				p.render()
				continue
			}
			return PickResult{Session: p.filtered[p.selected], OK: true}, nil
		case "cancel":
			return PickResult{}, nil
		}
	}
}

func (p *Picker) handle(data []byte) string {
	if len(data) > 1 && !strings.HasPrefix(string(data), "\x1b[") {
		if _, size := utf8.DecodeRune(data); size == len(data) {
			goto single
		}
		p.batchDepth++
		var action string
		for len(data) > 0 {
			r, size := utf8.DecodeRune(data)
			if r == utf8.RuneError && size == 1 {
				size = 1
			}
			action = p.handle(data[:size])
			if action == "accept" || action == "cancel" {
				break
			}
			data = data[size:]
		}
		p.batchDepth--
		p.flushPendingFilter()
		if action == "accept" || action == "cancel" {
			return action
		}
		return "render"
	}

single:
	if p.confirm != nil {
		p.flushPendingFilter()
		return p.handleConfirm(data)
	}

	if len(data) == 1 {
		switch data[0] {
		case 27:
			p.flushPendingFilter()
			if p.search {
				p.search = false
				if strings.TrimSpace(p.query) == "" {
					p.query = ""
				}
				return "render"
			}
			fallthrough
		case 3:
			p.flushPendingFilter()
			if p.search || p.query != "" {
				p.search = false
				p.query = ""
				p.refilter()
				return "render"
			}
			return "cancel"
		case 4, 'd':
			if data[0] == 'd' && p.search {
				break // Type into the search field like any other letter.
			}
			p.flushPendingFilter()
			p.askDelete()
			return "render"
		case '\t':
			p.flushPendingFilter()
			p.nextAgent()
			return "render"
		case 10:
			p.flushPendingFilter()
			p.move(1)
			return "render"
		case 11:
			p.flushPendingFilter()
			p.move(-1)
			return "render"
		case 13:
			p.flushPendingFilter()
			p.search = false
			return "accept"
		case 14:
			p.flushPendingFilter()
			p.move(1)
			return "render"
		case 16:
			p.flushPendingFilter()
			p.move(-1)
			return "render"
		case 21:
			p.query = ""
			p.markRefilter()
			return "render"
		case 127, 8:
			if p.search {
				p.backspace()
			}
			return "render"
		case '/':
			p.search = true
			p.status = ""
			return "render"
		case 'j':
			if p.search {
				p.query += "j"
				p.markRefilter()
			} else {
				p.flushPendingFilter()
				p.move(1)
			}
			return "render"
		case 'k':
			if p.search {
				p.query += "k"
				p.markRefilter()
			} else {
				p.flushPendingFilter()
				p.move(-1)
			}
			return "render"
		case 's':
			if p.search {
				p.query += "s"
				p.markRefilter()
			} else {
				p.flushPendingFilter()
				p.toggleSubagents()
			}
			return "render"
		}
	}

	if strings.HasPrefix(string(data), "\x1b[") {
		p.flushPendingFilter()
		return p.handleEscape(string(data))
	}

	text := string(data)
	if !p.search {
		p.flushPendingFilter()
		switch text {
		case "p", "P":
			p.showPath = !p.showPath
		case "т", "Т", "о", "О":
			p.move(1)
		case "з", "З", "л", "Л":
			p.move(-1)
		case "ы", "Ы":
			p.toggleSubagents()
		}
		return "render"
	}
	switch text {
	case "т", "Т", "о", "О":
		p.query += text
		p.markRefilter()
	case "з", "З", "л", "Л":
		p.query += text
		p.markRefilter()
	default:
		if utf8.Valid(data) {
			p.query += text
			p.markRefilter()
		}
	}
	return "render"
}

func (p *Picker) markRefilter() {
	if p.batchDepth > 0 {
		p.dirtyFilter = true
		return
	}
	p.refilter()
}

func (p *Picker) flushPendingFilter() {
	if p.dirtyFilter {
		p.dirtyFilter = false
		p.refilter()
	}
}

func (p *Picker) handleConfirm(data []byte) string {
	switch string(data) {
	case "y", "Y", "н", "Н":
		p.deleteConfirmed()
	case "\x03", "\x1b", "n", "N", "т", "Т":
		p.confirm = nil
		p.status = p.removalVerb() + " canceled"
	default:
		p.status = p.removalVerb() + "? press y/n"
	}
	return "render"
}

func (p *Picker) handleEscape(seq string) string {
	switch seq {
	case "\x1b[5~":
		p.move(-min(p.selected, p.visibleRows()))
		return "render"
	case "\x1b[6~":
		p.move(min(len(p.filtered)-1-p.selected, p.visibleRows()))
		return "render"
	case "\x1b[A":
		p.move(-1)
		return "render"
	case "\x1b[B":
		p.move(1)
		return "render"
	}

	if strings.HasPrefix(seq, "\x1b[<") {
		var button, col, row int
		var suffix byte
		if _, err := fmt.Sscanf(seq, "\x1b[<%d;%d;%d%c", &button, &col, &row, &suffix); err == nil && suffix == 'M' {
			switch button {
			case 64:
				p.move(-1)
				return "render"
			case 65:
				p.move(1)
				return "render"
			}
			if button != 0 || row < p.topLine {
				return "render"
			}
			index := p.offset + row - p.topLine
			if index >= 0 && index < len(p.filtered) {
				p.selected = index
				return "accept"
			}
		}
	}
	return "render"
}

func (p *Picker) move(delta int) {
	if len(p.filtered) == 0 {
		p.selected = 0
		p.offset = 0
		return
	}
	p.selected += delta
	if p.selected < 0 {
		p.selected = len(p.filtered) - 1
	}
	if p.selected >= len(p.filtered) {
		p.selected = 0
	}
	p.ensureVisible()
}

func (p *Picker) backspace() {
	if p.query == "" {
		return
	}
	_, size := utf8.DecodeLastRuneInString(p.query)
	p.query = p.query[:len(p.query)-size]
	p.markRefilter()
}

func (p *Picker) removalVerb() string {
	if p.archiveDir != "" {
		return "archive"
	}
	return "delete"
}

func (p *Picker) askDelete() {
	if len(p.filtered) == 0 {
		return
	}
	session := p.filtered[p.selected]
	deleter, ok := p.adapters[session.Agent].(resume.Deleter)
	_, canArchive := p.adapters[session.Agent].(resume.Archiver)
	verb := p.removalVerb()
	if !ok || (p.archiveDir != "" && !canArchive) {
		p.status = fmt.Sprintf("cannot %s: %s sessions cannot be %sd", verb, session.Agent, verb)
		return
	}
	p.confirm = &session
	p.status = fmt.Sprintf("%s %s %s? y/N", verb, session.Agent, deleter.DeleteScope())
}

func (p *Picker) deleteConfirmed() {
	session := *p.confirm
	p.confirm = nil
	if err := p.deleteSession(session); err != nil {
		p.status = p.removalVerb() + " failed: " + err.Error()
		return
	}

	p.all = slices.DeleteFunc(p.all, func(s resume.Session) bool {
		return sameSession(s, session)
	})
	p.setSessions(resume.Visible(p.all, p.subagents, 0))
	p.updateResults()
	if p.selected >= len(p.filtered) {
		p.selected = len(p.filtered) - 1
	}
	if p.selected < 0 {
		p.selected = 0
	}
	p.ensureVisible()
	p.status = p.removalVerb() + "d " + session.Agent + " session"
}

func (p *Picker) deleteSession(session resume.Session) error {
	if p.archiveDir != "" {
		archiver, ok := p.adapters[session.Agent].(resume.Archiver)
		if !ok {
			return fmt.Errorf("%s sessions cannot be archived", session.Agent)
		}
		return archiver.Archive(session, p.archiveDir)
	}
	deleter, ok := p.adapters[session.Agent].(resume.Deleter)
	if !ok {
		return fmt.Errorf("%s sessions cannot be deleted", session.Agent)
	}
	return deleter.Delete(session)
}

func sameSession(a, b resume.Session) bool {
	if a.Agent != b.Agent || a.SourcePath != b.SourcePath {
		return false
	}
	return b.ID == "" || a.ID == b.ID
}

func (p *Picker) setSessions(sessions []resume.Session) {
	p.sessions = sessions
	p.index = buildSessionIndex(sessions)
}

func (p *Picker) ensureIndex() {
	if len(p.index) != len(p.sessions) {
		p.index = buildSessionIndex(p.sessions)
	}
}

func (p *Picker) toggleSubagents() {
	p.subagents = !p.subagents
	p.setSessions(resume.Visible(p.all, p.subagents, 0))
	p.refilter()
}

func (p *Picker) nextAgent() {
	// Cycle alphabetically, returning to all after the last agent.
	next := ""
	for _, s := range p.sessions {
		if s.Agent > p.agent && (next == "" || s.Agent < next) {
			next = s.Agent
		}
	}
	p.agent = next
	p.status = ""
	p.refilter()
}

func (p *Picker) activeSessionsAndIndex() ([]resume.Session, []indexedSession) {
	p.ensureIndex()
	if p.agent == "" {
		return p.sessions, p.index
	}
	sessions := make([]resume.Session, 0, len(p.sessions))
	index := make([]indexedSession, 0, len(p.index))
	for i, s := range p.sessions {
		if s.Agent == p.agent {
			sessions = append(sessions, s)
			index = append(index, p.index[i])
		}
	}
	return sessions, index
}

func (p *Picker) cancelSearch() {
	if p.searchCancel != nil {
		p.searchCancel()
		p.searchCancel = nil
	}
}

func (p *Picker) startAsyncSearch(sessions []resume.Session, query string) {
	p.cancelSearch()
	p.searchGen++
	gen := p.searchGen
	ctx, cancel := context.WithCancel(context.Background())
	p.searchCancel = cancel

	// Snapshot session slice so background search never races with slice mutations.
	snapshot := append([]resume.Session(nil), sessions...)
	searcher := p.content
	ch := p.searchCh
	wakeW := p.wakeW

	go func() {
		timer := time.NewTimer(searchDebounce)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}

		matched := searcher.searchContext(ctx, snapshot, query)
		if ctx.Err() != nil {
			return
		}
		select {
		case ch <- asyncSearchResult{gen: gen, matched: matched}:
		default:
			// Drop an older unread result and enqueue the latest one.
			select {
			case <-ch:
			default:
			}
			select {
			case ch <- asyncSearchResult{gen: gen, matched: matched}:
			default:
			}
		}
		if wakeW != nil {
			_, _ = wakeW.Write([]byte{1})
		}
	}()
}

func (p *Picker) drainSearchResults() bool {
	var latest *asyncSearchResult
	for {
		select {
		case res := <-p.searchCh:
			if res.gen == p.searchGen {
				r := res
				latest = &r
			}
		default:
			goto done
		}
	}
done:
	if latest == nil {
		return false
	}

	var prevSelected resume.Session
	hadSelection := p.selected > 0 && p.selected < len(p.filtered)
	if hadSelection {
		prevSelected = p.filtered[p.selected]
	}

	_, index := p.activeSessionsAndIndex()
	p.filtered = filterIndexed(index, p.query, latest.matched)

	if hadSelection {
		for i, s := range p.filtered {
			if sameSession(s, prevSelected) {
				p.selected = i
				break
			}
		}
	}
	if p.selected >= len(p.filtered) {
		p.selected = max(0, len(p.filtered)-1)
	}
	p.ensureVisible()
	return true
}

func (p *Picker) updateResults() {
	sessions, index := p.activeSessionsAndIndex()
	p.total = len(sessions)
	if strings.TrimSpace(p.query) == "" {
		p.cancelSearch()
		if p.limit > 0 && len(sessions) > p.limit {
			sessions = sessions[:p.limit]
		}
		p.filtered = sessions
		return
	}

	if p.async {
		if matched, ready := p.content.lookup(sessions, p.query); ready {
			p.cancelSearch()
			p.filtered = filterIndexed(index, p.query, matched)
			return
		}
		// Render metadata matches immediately, then fill in transcript matches
		// asynchronously without blocking keystrokes.
		p.filtered = filterIndexed(index, p.query, nil)
		p.startAsyncSearch(sessions, p.query)
		return
	}

	p.filtered = filterIndexed(index, p.query, p.content.matches(sessions, p.query))
}

func (p *Picker) refilter() {
	p.updateResults()
	p.selected = 0
	p.offset = 0
}

func (p *Picker) ensureVisible() {
	visible := p.visibleRows()
	if p.selected < p.offset {
		p.offset = p.selected
	}
	if p.selected >= p.offset+visible {
		p.offset = p.selected - visible + 1
	}
	if p.offset < 0 {
		p.offset = 0
	}
}

func (p *Picker) render() {
	p.width, p.height = terminalSize(p.out)
	p.ensureVisible()

	var b strings.Builder
	b.WriteString("\x1b[H\x1b[2J")
	p.writeLine(&b, p.headerLine())
	p.writeLine(&b, p.helpLine())
	if p.status != "" {
		p.writeLine(&b, p.status)
	} else {
		p.writeLine(&b, "")
	}

	p.topLine = 4
	visible := p.visibleRows()
	end := p.offset + visible
	if end > len(p.filtered) {
		end = len(p.filtered)
	}
	if len(p.filtered) == 0 {
		p.writeLine(&b, dim("No matching sessions"))
	} else {
		for i := p.offset; i < end; i++ {
			p.renderRow(&b, i, p.filtered[i])
		}
	}
	io.WriteString(p.out, b.String())
}

func (p *Picker) searchFocused() bool {
	return p.search && p.confirm == nil
}

func (p *Picker) headerLine() string {
	agent := p.agent
	if agent == "" {
		agent = "all"
	}
	meta := fmt.Sprintf("  [%s]  %d/%d  ", agent, len(p.filtered), p.total)
	avail := -1
	if p.width > 0 {
		avail = max(0, p.width-1-runeWidth("resume")-runeWidth(meta))
	}
	return bold("resume") + meta + p.queryText(avail)
}

func (p *Picker) queryText(maxWidth int) string {
	if maxWidth == 0 {
		return ""
	}
	if p.searchFocused() {
		q := p.query
		if maxWidth > 0 {
			if maxWidth <= 4 {
				return truncate("/ "+q, maxWidth)
			}
			q = truncateLeft(q, maxWidth-4)
		}
		return "\x1b[7;36m / " + q + "\x1b[0;7m \x1b[0m"
	}
	if p.query != "" {
		q := p.query
		if maxWidth > 0 {
			if maxWidth <= 2 {
				return truncate("/ "+q, maxWidth)
			}
			q = truncate(q, maxWidth-2)
		}
		return cyan("/ " + q)
	}
	hint := "/ to search"
	if maxWidth > 0 {
		hint = truncate(hint, maxWidth)
	}
	return dim(hint)
}

func (p *Picker) helpLine() string {
	limit := 0
	if p.width > 0 {
		limit = max(1, p.width-1)
	}
	if p.confirm != nil {
		return renderSpans([]styledSpan{{text: "confirm " + p.removalVerb() + ": y yes / n no", sgr: "2"}}, limit)
	}
	remove := "^d " + p.removalVerb()
	if p.search {
		if strings.TrimSpace(p.query) != "" {
			return renderSpans([]styledSpan{
				{text: "esc", sgr: "36"},
				{text: " to list, "},
				{text: "2nd", sgr: "36"},
				{text: " clears"},
				{text: "  enter run  ^u clear  " + remove + "  tab harness  ↑/↓/^j/^k move", sgr: "2"},
			}, limit)
		}
		return renderSpans([]styledSpan{
			{text: "esc", sgr: "36"},
			{text: " back to list"},
			{text: "  enter run  " + remove + "  tab harness  ↑/↓/^j/^k move", sgr: "2"},
		}, limit)
	}
	remove = "d/" + remove
	subagents := "s show subagents"
	if p.subagents {
		subagents = "s hide subagents"
	}
	if p.query != "" {
		return renderSpans([]styledSpan{
			{text: "esc", sgr: "36"},
			{text: " clear search  "},
			{text: "/", sgr: "36"},
			{text: " edit"},
			{text: "  enter run  " + remove + "  tab harness  p cwd  " + subagents + "  j/k move", sgr: "2"},
		}, limit)
	}
	help := "enter run  / search  " + remove + "  tab harness  p cwd  " + subagents + "  esc quit  j/k pgup/pgdn  click"
	return renderSpans([]styledSpan{{text: help, sgr: "2"}}, limit)
}

type styledSpan struct {
	text string
	sgr  string
}

func renderSpans(spans []styledSpan, limit int) string {
	var b strings.Builder
	rem := limit
	for _, s := range spans {
		if limit > 0 && rem <= 0 {
			break
		}
		text := s.text
		if limit > 0 {
			w := runeWidth(text)
			if w > rem {
				text = truncate(text, rem)
				rem = 0
			} else {
				rem -= w
			}
		}
		if text == "" {
			continue
		}
		if s.sgr != "" {
			b.WriteString("\x1b[" + s.sgr + "m" + text + "\x1b[0m")
		} else {
			b.WriteString(text)
		}
	}
	return b.String()
}

// agentWidth fits the longest registered agent id.
func agentWidth(adapters resume.Registry) int {
	width := 0
	for id := range adapters {
		width = max(width, runeWidth(id))
	}
	return width
}

func (p *Picker) renderRow(b *strings.Builder, index int, session resume.Session) {
	prefix := "  "
	if index == p.selected {
		prefix = "> "
	}
	timeCol := session.UpdatedAt.Local().Format("2006-01-02 15:04")
	agentCol := fmt.Sprintf("%-*s", p.agentWidth, truncate(session.Agent, p.agentWidth))
	idCol := shortID(session.ID)
	metaWidth := runeWidth(prefix) + 16 + 2 + p.agentWidth + 2 + max(8, runeWidth(idCol)) + 2
	titleWidth := p.width - metaWidth
	pathCol := ""
	if p.showPath && titleWidth >= 8 {
		width := min(40, (titleWidth-2)/2)
		path := strings.Join(strings.Fields(session.Project), " ")
		pathCol = fmt.Sprintf("%-*s  ", width, truncateLeft(path, width))
		titleWidth -= width + 2
	}
	title := pathCol + oneLine(session.Title, titleWidth)
	if index == p.selected && !p.searchFocused() {
		b.WriteString("\x1b[7m")
		fmt.Fprintf(b, "%s%s  %s  %-8s  %s",
			prefix,
			timeCol,
			colorAgent(agentCol, p.agentColorCode(session.Agent), true),
			idCol,
			title,
		)
		b.WriteString("\x1b[0m")
	} else if index == p.selected {
		fmt.Fprintf(b, "%s%s  %s  %-8s  %s",
			"\x1b[1;36m"+prefix+"\x1b[0m",
			timeCol,
			colorAgent(agentCol, p.agentColorCode(session.Agent), false),
			idCol,
			bold(title),
		)
	} else {
		fmt.Fprintf(b, "%s%s  %s  %-8s  %s",
			prefix,
			timeCol,
			colorAgent(agentCol, p.agentColorCode(session.Agent), false),
			idCol,
			title,
		)
	}
	b.WriteString("\x1b[K\r\n")
}

func (p *Picker) visibleRows() int {
	rows := p.height - 4
	if rows < 1 {
		return 1
	}
	return rows
}

func (p *Picker) writeLine(b *strings.Builder, text string) {
	if strings.Contains(text, "\x1b[") {
		b.WriteString(text)
	} else {
		b.WriteString(truncate(text, max(1, p.width-1)))
	}
	b.WriteString("\x1b[K\r\n")
}

func oneLine(s string, max int) string {
	s = strings.Join(strings.Fields(s), " ")
	if s == "" {
		s = "(untitled)"
	}
	return truncate(s, max)
}

func truncate(s string, max int) string {
	if max <= 0 {
		return ""
	}
	runes := []rune(s)
	if len(runes) <= max {
		return s
	}
	if max == 1 {
		return "…"
	}
	return string(runes[:max-1]) + "…"
}

func truncateLeft(s string, max int) string {
	if max <= 0 {
		return ""
	}
	runes := []rune(s)
	if len(runes) <= max {
		return s
	}
	if max == 1 {
		return "…"
	}
	return "…" + string(runes[len(runes)-max+1:])
}

func shortID(id string) string {
	if id == "" {
		return "-"
	}
	runes := []rune(id)
	if len(runes) <= 8 {
		return id
	}
	return string(runes[:3]) + ".." + string(runes[len(runes)-4:])
}

func runeWidth(s string) int {
	return utf8.RuneCountInString(s)
}

func dim(s string) string {
	return "\x1b[2m" + s + "\x1b[0m"
}

func bold(s string) string {
	return "\x1b[1m" + s + "\x1b[0m"
}

func cyan(s string) string {
	return "\x1b[36m" + s + "\x1b[0m"
}

func colorAgent(text, code string, selected bool) string {
	if code == "" {
		return text
	}
	if selected {
		return "\x1b[7;" + code + "m" + text + "\x1b[7m"
	}
	return "\x1b[" + code + "m" + text + "\x1b[0m"
}

// agentColorCode returns the SGR color code of the agent's adapter, or "" for
// an unknown agent.
func (p *Picker) agentColorCode(agent string) string {
	adapter, ok := p.adapters[agent]
	if !ok {
		return ""
	}
	return string(adapter.Color())
}

func clamp(value, low, high int) int {
	if value < low {
		return low
	}
	if value > high {
		return high
	}
	return value
}

func max(a, b int) int {
	if a > b {
		return a
	}
	return b
}
