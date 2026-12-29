package claude

import (
	"bytes"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/hmepas/resume/internal/adapters/common"
	"github.com/hmepas/resume/internal/archive"
	"github.com/hmepas/resume/internal/resume"
)

type Adapter struct{ common.FileDeleter }

func (Adapter) ID() string { return "claude" }

func (Adapter) Color() resume.Color { return resume.ColorRed }

func (Adapter) Command(session resume.Session) (resume.Command, error) {
	return common.ResumeCommand(session, "--resume")
}

func (Adapter) Sessions(ctx resume.Context) ([]resume.Session, error) {
	root, err := common.HomePath(".claude", "projects")
	if err != nil {
		return nil, err
	}
	if !common.Exists(root) {
		return nil, nil
	}

	activeNames := activeSessionNames()
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil, nil
	}

	var paths []string
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		// Cheap prefilter: dir names encode the project path. It is loose
		// (over-inclusive), the recorded cwd below filters precisely.
		if !ctx.All && !looseDirMatch(entry.Name(), ctx.Project) {
			continue
		}
		dir := filepath.Join(root, entry.Name())
		_ = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if d.IsDir() {
				if name := d.Name(); name == "subagents" || name == "tool-results" || archive.IsEntry(d) {
					return filepath.SkipDir
				}
				return nil
			}
			if d.Type().IsRegular() && strings.HasSuffix(d.Name(), ".jsonl") {
				paths = append(paths, path)
			}
			return nil
		})
	}

	if len(paths) == 0 {
		return nil, nil
	}

	parsed := make([]resume.Session, len(paths))
	common.ForEachParallel(paths, func(i int, path string) {
		session := parseCached(path, activeNames)
		if session.SourcePath == "" {
			return
		}
		if !ctx.All && !resume.PathMatches(ctx.Project, session.Project) {
			return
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

// looseDirMatch reports whether an encoded project dir name could refer to a
// path inside the project. Claude replaces path separators and punctuation
// with "-", which is ambiguous, so both sides are normalized the same way and
// compared by prefix; over-matching is fine, under-matching is not.
func looseDirMatch(dirName string, project resume.Project) bool {
	return common.LooseDirMatch(dirName, project)
}

func activeSessionNames() map[string]string {
	dir, err := common.HomePath(".claude", "sessions")
	if err != nil || !common.Exists(dir) {
		return nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	names := make(map[string]string)
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, entry.Name()))
		if err != nil {
			continue
		}
		var obj struct {
			SessionID string `json:"sessionId"`
			Name      string `json:"name"`
		}
		if json.Unmarshal(data, &obj) != nil {
			continue
		}
		name := strings.TrimSpace(obj.Name)
		if obj.SessionID != "" && name != "" {
			names[obj.SessionID] = name
		}
	}
	return names
}

func isClaudeChildSession(path string) bool {
	parts := strings.Split(filepath.ToSlash(path), "/")
	for _, part := range parts {
		if part == "subagents" || part == "tool-results" {
			return true
		}
	}
	return false
}

func decodeProjectPath(dir string) string {
	base := filepath.Base(dir)
	if !strings.HasPrefix(base, "-") {
		return ""
	}
	return string(filepath.Separator) + strings.ReplaceAll(strings.TrimPrefix(base, "-"), "-", string(filepath.Separator))
}

const (
	boundedHead = 64 * 1024
	boundedTail = 64 * 1024
)

func parseCached(path string, activeNames map[string]string) resume.Session {
	info, err := os.Stat(path)
	if err != nil {
		return resume.Session{}
	}
	if cached, ok := common.CacheGet("claude", path, info.Size(), info.ModTime()); ok {
		// If an active runtime name exists for this session, re-parse so
		// activeNames precedence over customTitle/aiTitle stays exact.
		if cached.ID == "" || strings.TrimSpace(activeNames[cached.ID]) == "" {
			return cached
		}
		return parseSession(path, activeNames)
	}
	base := parseSession(path, nil)
	common.CachePut("claude", path, info.Size(), info.ModTime(), base)
	if base.ID != "" && strings.TrimSpace(activeNames[base.ID]) != "" {
		return parseSession(path, activeNames)
	}
	return base
}

func parseSession(path string, activeNames map[string]string) resume.Session {
	session, size := scanSession(path, activeNames, true)
	if session.SourcePath == "" && size > boundedHead+boundedTail {
		// The bounded scan found nothing useful (e.g. a title buried in the
		// middle of the file); fall back to a full scan for this file only.
		session, _ = scanSession(path, activeNames, false)
	}
	return session
}

type claudeEntry struct {
	Type        string          `json:"type"`
	SessionID   string          `json:"sessionId"`
	AITitle     string          `json:"aiTitle"`
	CustomTitle string          `json:"customTitle"`
	CWD         string          `json:"cwd"`
	Timestamp   string          `json:"timestamp"`
	IsMeta      bool            `json:"isMeta"`
	Content     json.RawMessage `json:"content"`
	Message     *struct {
		Role    string          `json:"role"`
		Content json.RawMessage `json:"content"`
	} `json:"message"`
	Attachment *struct {
		Type    string `json:"type"`
		Content string `json:"content"`
	} `json:"attachment"`
}

type claudeLightEntry struct {
	SessionID string `json:"sessionId"`
	CWD       string `json:"cwd"`
	Timestamp string `json:"timestamp"`
}

var (
	customTitleNeedle = []byte(`"custom-title"`)
	aiTitleNeedle     = []byte(`"aiTitle"`)
	hookSuccessNeedle = []byte(`"hook_success"`)
	commandNameNeedle = []byte(`<command-name>`)
	userRoleNeedle    = []byte(`"user"`)
)

func scanSession(path string, activeNames map[string]string, bounded bool) (resume.Session, int64) {
	project := decodeProjectPath(filepath.Dir(path))
	var title string
	var aiTitle string
	var customTitle string
	var commandTitle string
	var startupTitle string
	var sessionID string
	var startedAt time.Time
	var updatedAt time.Time
	var size int64
	var modTime time.Time

	handleLine := func(line []byte) {
		needFull := bytes.Contains(line, customTitleNeedle) ||
			(aiTitle == "" && bytes.Contains(line, aiTitleNeedle)) ||
			(startupTitle == "" && bytes.Contains(line, hookSuccessNeedle)) ||
			((title == "" || commandTitle == "") && bytes.Contains(line, userRoleNeedle)) ||
			(commandTitle == "" && bytes.Contains(line, commandNameNeedle))

		if !needFull {
			var light claudeLightEntry
			if json.Unmarshal(line, &light) != nil {
				return
			}
			if sessionID == "" {
				sessionID = light.SessionID
			}
			if light.CWD != "" {
				project = light.CWD
			}
			if ts := common.ParseTime(light.Timestamp); !ts.IsZero() {
				if startedAt.IsZero() || ts.Before(startedAt) {
					startedAt = ts
				}
				if ts.After(updatedAt) {
					updatedAt = ts
				}
			}
			return
		}

		var obj claudeEntry
		if json.Unmarshal(line, &obj) != nil {
			return
		}
		if sessionID == "" {
			sessionID = obj.SessionID
		}
		if aiTitle == "" {
			aiTitle = obj.AITitle
		}
		if obj.Type == "custom-title" && obj.CustomTitle != "" {
			customTitle = obj.CustomTitle
		}
		var userText string
		var gotUserText bool
		getUserText := func() string {
			if !gotUserText {
				userText = extractClaudeUserText(&obj)
				gotUserText = true
			}
			return userText
		}
		if commandTitle == "" {
			commandTitle = commandName(getUserText())
		}
		if startupTitle == "" {
			startupTitle = startupHookTitle(&obj)
		}
		if obj.CWD != "" {
			project = obj.CWD
		}
		if ts := common.ParseTime(obj.Timestamp); !ts.IsZero() {
			if startedAt.IsZero() || ts.Before(startedAt) {
				startedAt = ts
			}
			if ts.After(updatedAt) {
				updatedAt = ts
			}
		}
		if title == "" {
			if text := getUserText(); common.UsefulTitle(text) {
				title = text
			}
		}
	}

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
	if project == "" {
		return resume.Session{}, size
	}
	if sessionID == "" {
		sessionID = strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
	}
	displayName := strings.TrimSpace(activeNames[sessionID])
	if displayName == "" {
		displayName = customTitle
	}
	if displayName == "" {
		displayName = aiTitle
	}
	if displayName == "" {
		displayName = commandTitle
	}
	if displayName == "" {
		displayName = startupTitle
	}
	if displayName == "" && title == "" {
		return resume.Session{}, size
	}
	title = combineTitle(displayName, title)

	return resume.Session{
		Agent:      "claude",
		ID:         sessionID,
		Project:    project,
		StartedAt:  startedAt,
		UpdatedAt:  updatedAt,
		Title:      title,
		SourcePath: path,
		Confidence: "high",
	}, size
}

func extractClaudeUserText(obj *claudeEntry) string {
	if obj.IsMeta {
		return ""
	}
	if obj.Message != nil && obj.Message.Role == "user" {
		return common.ExtractContentText(obj.Message.Content)
	}
	if obj.Type == "user" {
		return common.ExtractContentText(obj.Content)
	}
	return ""
}

var commandNamePattern = regexp.MustCompile(`(?s)<command-name>\s*([^<]+?)\s*</command-name>`)

func commandName(text string) string {
	if !strings.Contains(text, "<command-name>") {
		return ""
	}
	matches := commandNamePattern.FindStringSubmatch(text)
	if len(matches) != 2 {
		return ""
	}
	return strings.TrimSpace(matches[1])
}

func startupHookTitle(obj *claudeEntry) string {
	if obj.Attachment == nil || obj.Attachment.Type != "hook_success" {
		return ""
	}
	text := strings.TrimSpace(obj.Attachment.Content)
	if !common.UsefulTitle(text) {
		return ""
	}
	return text
}

func combineTitle(name, text string) string {
	if name == "" {
		return text
	}
	if text == "" || text == name {
		return name
	}
	return name + ": " + text
}
