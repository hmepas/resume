package codex

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/hmepas/resume/internal/adapters/common"
	"github.com/hmepas/resume/internal/resume"
)

type Adapter struct{}

func (Adapter) ID() string { return "codex" }

func (Adapter) Color() resume.Color { return resume.ColorGreen }

func (Adapter) Command(session resume.Session) (resume.Command, error) {
	return common.ResumeCommand(session, "resume")
}

func (Adapter) Sessions(ctx resume.Context) ([]resume.Session, error) {
	root, err := common.HomePath(".codex")
	if err != nil {
		return nil, err
	}
	if !common.Exists(root) {
		return nil, nil
	}

	names := readIndex(filepath.Join(root, "session_index.jsonl"))
	var paths []string

	for _, dir := range []string{
		filepath.Join(root, "sessions"),
		filepath.Join(root, "archived_sessions"),
	} {
		_ = common.WalkFiles(dir, func(path string) {
			if strings.HasSuffix(path, ".jsonl") {
				paths = append(paths, path)
			}
		})
	}
	if len(paths) == 0 {
		return nil, nil
	}

	parsed := make([]resume.Session, len(paths))
	common.ForEachParallel(paths, func(i int, path string) {
		info, err := os.Stat(path)
		if err != nil {
			return
		}
		var session resume.Session
		if cached, ok := common.CacheGet("codex", path, info.Size(), info.ModTime()); ok {
			session = cached
		} else {
			// Cheap line-1 prefilter: session_meta is on line 1, so guardians and
			// non-matching projects can be rejected without reading head+tail.
			if !ctx.All {
				if skip, _ := prefilterMeta(path, ctx.Project); skip {
					return
				}
			}
			session = parseSession(path, nil)
			common.CachePut("codex", path, info.Size(), info.ModTime(), session)
		}
		if session.SourcePath == "" {
			return
		}
		if !ctx.All && !resume.PathMatches(ctx.Project, session.Project) {
			return
		}
		if name := names[session.ID]; name != "" {
			session.Title = combineTitle(name, session.Title)
		}
		parsed[i] = session
	})

	sessions := make([]resume.Session, 0, len(paths))
	for _, s := range parsed {
		if s.SourcePath != "" {
			sessions = append(sessions, s)
		}
	}
	return sessions, nil
}

func prefilterMeta(path string, project resume.Project) (skip bool, ok bool) {
	line, err := common.FirstLine(path, 1024*1024)
	if err != nil || len(line) == 0 {
		return false, false
	}
	var meta codexMetaLine
	if json.Unmarshal(bytes.TrimSpace(line), &meta) != nil || meta.Type != "session_meta" || meta.Payload == nil {
		return false, false
	}
	if isGuardianPayload(meta.Payload) {
		return true, true
	}
	if meta.Payload.CWD != "" && !resume.PathMatches(project, meta.Payload.CWD) {
		return true, true
	}
	return false, true
}

func readIndex(path string) map[string]string {
	out := map[string]string{}
	_ = common.JSONLLinesRaw(path, func(line []byte) {
		var entry struct {
			ID         string `json:"id"`
			ThreadName string `json:"thread_name"`
		}
		if json.Unmarshal(line, &entry) == nil && entry.ID != "" && entry.ThreadName != "" {
			out[entry.ID] = entry.ThreadName
		}
	})
	return out
}

const (
	boundedHead = 64 * 1024
	boundedTail = 64 * 1024
)

type codexMetaPayload struct {
	ID             string          `json:"id"`
	CWD            string          `json:"cwd"`
	Originator     string          `json:"originator"`
	ThreadSource   string          `json:"thread_source"`
	ParentThreadID string          `json:"parent_thread_id"`
	Source         json.RawMessage `json:"source"`
	Type           string          `json:"type"`
	Message        string          `json:"message"`
}

type codexMetaLine struct {
	Type    string            `json:"type"`
	Payload *codexMetaPayload `json:"payload"`
}

type codexEntry struct {
	Type      string            `json:"type"`
	Timestamp string            `json:"timestamp"`
	IsMeta    bool              `json:"isMeta"`
	Content   json.RawMessage   `json:"content"`
	Payload   *codexMetaPayload `json:"payload"`
	Message   *struct {
		Role    string          `json:"role"`
		Content json.RawMessage `json:"content"`
	} `json:"message"`
}

type codexTimestampOnly struct {
	Timestamp string `json:"timestamp"`
}

var (
	sessionMetaNeedle = []byte(`"session_meta"`)
	userMsgNeedle     = []byte(`"user_message"`)
	userNeedle        = []byte(`"user"`)
)

func parseSession(path string, names map[string]string) resume.Session {
	session, size := scanSession(path, names, true)
	if session.SourcePath != "" && session.Title == "" && size > boundedHead+boundedTail {
		// Title buried in the middle of a big file; rescan it in full.
		session, _ = scanSession(path, names, false)
	}
	return session
}

func scanSession(path string, names map[string]string, bounded bool) (resume.Session, int64) {
	var (
		id        string
		project   string
		title     string
		startedAt time.Time
		updatedAt time.Time
		guardian  bool
		subagent  bool
		size      int64
		modTime   time.Time
	)

	handleLine := func(line []byte) {
		needFull := bytes.Contains(line, sessionMetaNeedle) ||
			(title == "" && (bytes.Contains(line, userMsgNeedle) || bytes.Contains(line, userNeedle)))

		if !needFull {
			var tsOnly codexTimestampOnly
			if json.Unmarshal(line, &tsOnly) == nil {
				if ts := common.ParseTime(tsOnly.Timestamp); !ts.IsZero() {
					if startedAt.IsZero() || ts.Before(startedAt) {
						startedAt = ts
					}
					if ts.After(updatedAt) {
						updatedAt = ts
					}
				}
			}
			return
		}

		var obj codexEntry
		if json.Unmarshal(line, &obj) != nil {
			return
		}
		if ts := common.ParseTime(obj.Timestamp); !ts.IsZero() {
			if startedAt.IsZero() || ts.Before(startedAt) {
				startedAt = ts
			}
			if ts.After(updatedAt) {
				updatedAt = ts
			}
		}

		if obj.Type == "session_meta" && obj.Payload != nil {
			guardian = isGuardianPayload(obj.Payload)
			subagent = isSubagentPayload(obj.Payload)
			if obj.Payload.ID != "" {
				id = obj.Payload.ID
			}
			if obj.Payload.CWD != "" {
				project = obj.Payload.CWD
			}
		}
		if title == "" {
			if text := extractCodexUserText(&obj); common.UsefulTitle(text) {
				title = text
			}
		}
	}

	// session_meta is the first line and the newest timestamp is on the last
	// one, so bounded head+tail reads are enough.
	if bounded {
		size, modTime, _ = common.JSONLBoundedRaw(path, boundedHead, boundedTail, handleLine)
	} else {
		_ = common.JSONLLinesRaw(path, handleLine)
	}

	if updatedAt.IsZero() {
		if !modTime.IsZero() {
			updatedAt = modTime
		} else {
			updatedAt = common.FileModTime(path)
		}
	}
	if name := names[id]; name != "" {
		title = combineTitle(name, title)
	}
	if project == "" || guardian {
		return resume.Session{}, size
	}

	return resume.Session{
		Agent:      "codex",
		ID:         id,
		Project:    project,
		StartedAt:  startedAt,
		UpdatedAt:  updatedAt,
		Title:      title,
		SourcePath: path,
		Confidence: "high",
		Subagent:   subagent,
	}, size
}

func extractCodexUserText(obj *codexEntry) string {
	if obj.IsMeta {
		return ""
	}
	if obj.Type == "event_msg" && obj.Payload != nil {
		if obj.Payload.Type != "user_message" {
			return ""
		}
		if obj.Payload.Message != "" {
			return obj.Payload.Message
		}
	}
	if obj.Message != nil && obj.Message.Role == "user" {
		return common.ExtractContentText(obj.Message.Content)
	}
	if obj.Type == "user" {
		return common.ExtractContentText(obj.Content)
	}
	return ""
}

func isGuardianPayload(p *codexMetaPayload) bool {
	if p.ThreadSource == "guardian_review" {
		return true
	}
	if len(p.Source) == 0 {
		return false
	}
	var src struct {
		Subagent struct {
			Other string `json:"other"`
		} `json:"subagent"`
	}
	return json.Unmarshal(p.Source, &src) == nil && src.Subagent.Other == "guardian"
}

func isSubagentPayload(p *codexMetaPayload) bool {
	if p.Originator == "pi-subagents" ||
		p.ThreadSource == "subagent" ||
		p.ParentThreadID != "" {
		return true
	}
	if len(p.Source) == 0 {
		return false
	}
	var src map[string]json.RawMessage
	if json.Unmarshal(p.Source, &src) != nil {
		return false
	}
	_, ok := src["subagent"]
	return ok
}

func combineTitle(name, text string) string {
	if text == "" || text == name {
		return name
	}
	return name + ": " + text
}
