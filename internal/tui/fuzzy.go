package tui

import (
	"sort"
	"strings"
	"unicode"

	"github.com/hmepas/resume/internal/resume"
)

type matchTier int

const (
	contentMatch matchTier = iota
	textMatch
	pathMatch
	idMatch
	exactIDMatch
)

type match struct {
	session resume.Session
	tier    matchTier
	score   int
}

type indexedSession struct {
	session      resume.Session
	idLower      string
	projectLower string
	agentLower   string
	titleLower   string
	agentASCII   bool
	titleASCII   bool
}

func buildSessionIndex(sessions []resume.Session) []indexedSession {
	idx := make([]indexedSession, len(sessions))
	for i, s := range sessions {
		agentLower := strings.ToLower(s.Agent)
		titleLower := strings.ToLower(s.Title)
		idx[i] = indexedSession{
			session:      s,
			idLower:      strings.ToLower(s.ID),
			projectLower: strings.ToLower(s.Project),
			agentLower:   agentLower,
			titleLower:   titleLower,
			agentASCII:   isASCII(agentLower),
			titleASCII:   isASCII(titleLower),
		}
	}
	return idx
}

func filterSessions(sessions []resume.Session, query string, content map[string]bool) []resume.Session {
	query = strings.TrimSpace(strings.ToLower(query))
	if query == "" {
		return sessions
	}

	qASCII := isASCII(query)
	var qRunes []rune
	if !qASCII {
		qRunes = []rune(query)
	}

	matches := make([]match, 0, len(sessions))
	for _, session := range sessions {
		id := strings.ToLower(session.ID)
		m := match{session: session}
		switch {
		case id == query:
			m.tier = exactIDMatch
		case strings.Contains(id, query):
			m.tier = idMatch
		case strings.Contains(strings.ToLower(session.Project), query):
			m.tier = pathMatch
		default:
			agent := strings.ToLower(session.Agent)
			title := strings.ToLower(session.Title)
			if score, ok := textScorePrepped(agent, isASCII(agent), title, isASCII(title), query, qASCII, qRunes); ok {
				m.tier, m.score = textMatch, score
			} else if !content[session.SourcePath] {
				continue
			}
		}
		matches = append(matches, m)
	}

	return sortMatches(matches)
}

func filterIndexed(index []indexedSession, query string, content map[string]bool) []resume.Session {
	query = strings.TrimSpace(strings.ToLower(query))
	if query == "" {
		out := make([]resume.Session, len(index))
		for i, item := range index {
			out[i] = item.session
		}
		return out
	}

	qASCII := isASCII(query)
	var qRunes []rune
	if !qASCII {
		qRunes = []rune(query)
	}

	matches := make([]match, 0, len(index))
	for i := range index {
		item := &index[i]
		m := match{session: item.session}
		switch {
		case item.idLower == query:
			m.tier = exactIDMatch
		case strings.Contains(item.idLower, query):
			m.tier = idMatch
		case strings.Contains(item.projectLower, query):
			m.tier = pathMatch
		default:
			if score, ok := textScorePrepped(item.agentLower, item.agentASCII, item.titleLower, item.titleASCII, query, qASCII, qRunes); ok {
				m.tier, m.score = textMatch, score
			} else if !content[item.session.SourcePath] {
				continue
			}
		}
		matches = append(matches, m)
	}

	return sortMatches(matches)
}

func sortMatches(matches []match) []resume.Session {
	sort.SliceStable(matches, func(i, j int) bool {
		if matches[i].tier != matches[j].tier {
			return matches[i].tier > matches[j].tier
		}
		if matches[i].score != matches[j].score {
			return matches[i].score > matches[j].score
		}
		return matches[i].session.UpdatedAt.After(matches[j].session.UpdatedAt)
	})

	out := make([]resume.Session, len(matches))
	for i, match := range matches {
		out[i] = match.session
	}
	return out
}

func textScore(session resume.Session, query string) (int, bool) {
	agent := strings.ToLower(session.Agent)
	title := strings.ToLower(session.Title)
	qASCII := isASCII(query)
	var qRunes []rune
	if !qASCII {
		qRunes = []rune(query)
	}
	return textScorePrepped(agent, isASCII(agent), title, isASCII(title), query, qASCII, qRunes)
}

func textScorePrepped(agent string, agentASCII bool, title string, titleASCII bool, query string, qASCII bool, qRunes []rune) (int, bool) {
	best := -1
	if score, ok := fuzzyScoreFast(agent, agentASCII, query, qASCII, qRunes); ok {
		score *= 8
		if agent == query {
			score += 1000
		} else if strings.HasPrefix(agent, query) {
			score += 500
		}
		best = max(best, score)
	}
	if score, ok := fuzzyScoreFast(title, titleASCII, query, qASCII, qRunes); ok {
		best = max(best, score*4)
	}
	if best < 0 {
		return 0, false
	}
	return best, true
}

func fuzzyScore(text, query string) (int, bool) {
	if query == "" {
		return 0, true
	}
	qASCII := isASCII(query)
	if qASCII && isASCII(text) {
		return fuzzyScoreASCII(text, query)
	}
	return fuzzyScoreRunes(text, []rune(query))
}

func fuzzyScoreFast(text string, textASCII bool, query string, queryASCII bool, queryRunes []rune) (int, bool) {
	if query == "" {
		return 0, true
	}
	if queryASCII && textASCII {
		return fuzzyScoreASCII(text, query)
	}
	if len(queryRunes) == 0 {
		queryRunes = []rune(query)
	}
	return fuzzyScoreRunes(text, queryRunes)
}

func fuzzyScoreASCII(text, query string) (int, bool) {
	if len(query) > len(text) {
		return 0, false
	}
	score := 0
	last := -1
	for qi := 0; qi < len(query); qi++ {
		q := query[qi]
		found := -1
		for i := last + 1; i < len(text); i++ {
			if text[i] == q {
				found = i
				break
			}
		}
		if found < 0 {
			return 0, false
		}
		score += 10
		if found == 0 || isASCIIBoundary(text[found-1]) {
			score += 8
		}
		if last >= 0 {
			gap := found - last
			if gap == 1 {
				score += 12
			} else {
				score -= gap
			}
		}
		last = found
	}
	return score, true
}

func fuzzyScoreRunes(text string, queryRunes []rune) (int, bool) {
	if len(queryRunes) == 0 {
		return 0, true
	}
	score := 0
	last := -1
	qi := 0
	q := queryRunes[0]
	runeIdx := 0
	var prev rune
	for _, r := range text {
		if r == q {
			score += 10
			if runeIdx == 0 || unicode.IsSpace(prev) || strings.ContainsRune("/_-:.", prev) {
				score += 8
			}
			if last >= 0 {
				gap := runeIdx - last
				if gap == 1 {
					score += 12
				} else {
					score -= gap
				}
			}
			last = runeIdx
			qi++
			if qi == len(queryRunes) {
				return score, true
			}
			q = queryRunes[qi]
		}
		prev = r
		runeIdx++
	}
	return 0, false
}

func isASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			return false
		}
	}
	return true
}

func isASCIIBoundary(b byte) bool {
	switch b {
	case ' ', '\t', '\n', '\v', '\f', '\r', '/', '_', '-', ':', '.':
		return true
	default:
		return false
	}
}
