package primeagent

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

const (
	maxHeaderLine = 1024 * 1024
	boundedHead   = 64 * 1024
	boundedTail   = 64 * 1024
)

type Adapter struct{ common.FileDeleter }

func (Adapter) ID() string { return "prime-agent" }

func (Adapter) Color() resume.Color { return resume.ColorBrightMagenta }

func (Adapter) Command(session resume.Session) (resume.Command, error) {
	return common.ResumeCommand(session, "--resume")
}

func (Adapter) Sessions(ctx resume.Context) ([]resume.Session, error) {
	root, err := sessionRoot(ctx)
	if err != nil {
		return nil, err
	}
	// WalkDir does not follow a symlinked root (common with dotfile managers).
	if resolved, err := filepath.EvalSymlinks(root); err == nil {
		root = resolved
	}
	if !common.Exists(root) {
		return nil, nil
	}

	var paths []string
	_ = common.WalkFiles(root, func(path string) {
		if strings.HasSuffix(path, ".jsonl") {
			paths = append(paths, path)
		}
	})
	if len(paths) == 0 {
		return nil, nil
	}

	parsed := make([]resume.Session, len(paths))
	common.ForEachParallel(paths, func(i int, path string) {
		info, err := os.Stat(path)
		if err != nil {
			return
		}
		if cached, ok := common.CacheGet("prime-agent", path, info.Size(), info.ModTime()); ok {
			if cached.SourcePath == "" {
				return
			}
			if !ctx.All && !resume.PathMatches(ctx.Project, cached.Project) {
				return
			}
			parsed[i] = cached
			return
		}
		// The header on line 1 carries the cwd, so non-matching sessions are
		// skipped without reading the rest of the file.
		header, ok := readHeader(path)
		if !ok {
			common.CachePut("prime-agent", path, info.Size(), info.ModTime(), resume.Session{})
			return
		}
		if !ctx.All && !resume.PathMatches(ctx.Project, header.CWD) {
			return
		}
		session := buildSession(path, header)
		common.CachePut("prime-agent", path, info.Size(), info.ModTime(), session)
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

func sessionRoot(ctx resume.Context) (string, error) {
	// An empty env value counts as unset so it cannot mask the fallback var.
	for _, key := range []string{"PRIME_AGENT_SESSION_DIR", "PRIME_AGENT_CODING_AGENT_SESSION_DIR"} {
		if value := os.Getenv(key); value != "" {
			return resume.ExpandHome(value), nil
		}
	}

	agentDir, err := agentRoot()
	if err != nil {
		return "", err
	}
	if configured := configuredSessionRoot(agentDir, ctx.Project); configured != "" {
		return configured, nil
	}
	return filepath.Join(agentDir, "sessions"), nil
}

func agentRoot() (string, error) {
	if value := os.Getenv("PRIME_AGENT_CODING_AGENT_DIR"); value != "" {
		return resume.ExpandHome(value), nil
	}
	return common.HomePath(".prime", "agent")
}

// configuredSessionRoot reads sessionDir from the settings files; later files
// win, so a project setting overrides the global one, and a configured empty
// value masks earlier files and selects the default root.
func configuredSessionRoot(agentDir string, project resume.Project) string {
	paths := []string{filepath.Join(agentDir, "settings.json")}
	if project.Root != "" {
		paths = append(paths, filepath.Join(project.Root, ".prime", "agent", "settings.json"))
	}
	if project.Path != "" && project.Path != project.Root {
		paths = append(paths, filepath.Join(project.Path, ".prime", "agent", "settings.json"))
	}

	root := ""
	for _, path := range paths {
		if value, ok := readSessionRoot(path); ok {
			root = value
		}
	}
	return root
}

func readSessionRoot(path string) (string, bool) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", false
	}
	var settings map[string]any
	if json.Unmarshal(data, &settings) != nil {
		return "", false
	}
	value, ok := settings["sessionDir"].(string)
	if !ok || value == "" {
		return "", ok
	}
	value = resume.ExpandHome(value)
	if !filepath.IsAbs(value) {
		// Relative to the settings file, not the process cwd.
		value = filepath.Join(filepath.Dir(path), value)
	}
	return value, true
}

type sessionHeader struct {
	Type      string `json:"type"`
	ID        string `json:"id"`
	CWD       string `json:"cwd"`
	Timestamp string `json:"timestamp"`
}

// readHeader parses the first line, which must be the session header; a file
// that opens with anything else is not a prime session.
func readHeader(path string) (sessionHeader, bool) {
	line, err := common.FirstLine(path, maxHeaderLine)
	if err != nil {
		return sessionHeader{}, false
	}

	var header sessionHeader
	if json.Unmarshal(bytes.TrimSpace(line), &header) != nil {
		return sessionHeader{}, false
	}
	if header.Type != "session" || header.ID == "" || header.CWD == "" {
		return sessionHeader{}, false
	}
	return header, true
}

// parseSession is the single-file entry point used by tests; Sessions calls
// readHeader separately to prefilter by cwd before scanning the body.
func parseSession(path string) resume.Session {
	header, ok := readHeader(path)
	if !ok {
		return resume.Session{}
	}
	return buildSession(path, header)
}

func buildSession(path string, header sessionHeader) resume.Session {
	startedAt := common.ParseTime(header.Timestamp)
	name, title, updatedAt, size, modTime := scanBody(path, true)
	if name == "" && title == "" && size > boundedHead+boundedTail {
		// The bounded scan can miss a title buried mid-file; retry in full.
		name, title, updatedAt, _, _ = scanBody(path, false)
	}
	if name != "" {
		title = name
	}
	if updatedAt.IsZero() {
		updatedAt = startedAt
	}
	if updatedAt.IsZero() {
		if !modTime.IsZero() {
			updatedAt = modTime
		} else {
			updatedAt = common.FileModTime(path)
		}
	}

	return resume.Session{
		Agent:      "prime-agent",
		ID:         header.ID,
		Project:    header.CWD,
		StartedAt:  startedAt,
		UpdatedAt:  updatedAt,
		Title:      title,
		SourcePath: path,
		Confidence: "high",
	}
}

type primeEntry struct {
	Type      string          `json:"type"`
	Name      string          `json:"name"`
	Timestamp string          `json:"timestamp"`
	IsMeta    bool            `json:"isMeta"`
	Content   json.RawMessage `json:"content"`
	Message   *struct {
		Role      string          `json:"role"`
		Content   json.RawMessage `json:"content"`
		Timestamp any             `json:"timestamp"`
	} `json:"message"`
}

func scanBody(path string, bounded bool) (name, title string, updatedAt time.Time, size int64, modTime time.Time) {
	sawStatus := false
	handleLine := func(line []byte) {
		var obj primeEntry
		if json.Unmarshal(line, &obj) != nil {
			return
		}
		switch obj.Type {
		case "session":
			return
		case "agent_status":
			sawStatus = true
			return
		case "session_info":
			// An empty name clears an earlier rename, so the last entry wins.
			name = strings.TrimSpace(obj.Name)
		}
		if ts := entryTime(&obj); ts.After(updatedAt) {
			updatedAt = ts
		}
		if title == "" {
			if text := extractPrimeUserText(&obj); common.UsefulTitle(text) {
				title = text
			}
		}
	}

	if bounded {
		size, modTime, _ = common.JSONLBoundedRaw(path, boundedHead, boundedTail, handleLine)
	} else {
		_ = common.JSONLLinesRaw(path, handleLine)
	}

	// Status heartbeats can fill the tail window and hide the last activity.
	if bounded && sawStatus && size > boundedHead+boundedTail {
		name, title, updatedAt, _, _ = scanBody(path, false)
	}
	return name, title, updatedAt, size, modTime
}

func extractPrimeUserText(obj *primeEntry) string {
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

// entryTime prefers the inner message timestamp and falls back to the outer
// entry timestamp when it is absent, null, or unparseable.
func entryTime(obj *primeEntry) time.Time {
	if obj.Message != nil {
		switch v := obj.Message.Timestamp.(type) {
		case float64:
			if v > 0 {
				return time.UnixMilli(int64(v))
			}
		case string:
			if ts := common.ParseTime(v); !ts.IsZero() {
				return ts
			}
		}
	}
	return common.ParseTime(obj.Timestamp)
}
