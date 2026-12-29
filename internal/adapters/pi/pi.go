package pi

import (
	"bytes"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/hmepas/resume/internal/adapters/common"
	"github.com/hmepas/resume/internal/archive"
	"github.com/hmepas/resume/internal/resume"
)

type Adapter struct{ common.FileDeleter }

func (Adapter) ID() string { return "pi" }

func (Adapter) Color() resume.Color { return resume.ColorCyan }

func (Adapter) Command(session resume.Session) (resume.Command, error) {
	return common.ResumeCommand(session, "--session")
}

// skipDirs are heavy non-session directories inside pi's data/install trees.
var skipDirs = map[string]bool{
	"node_modules": true,
	".git":         true,
	"git":          true,
	"install":      true,
	"npm":          true,
	"cache":        true,
	"bin":          true,
	"extensions":   true,
	"prompts":      true,
	"sandbox":      true,
	"skills":       true,
}

func (Adapter) Sessions(ctx resume.Context) ([]resume.Session, error) {
	roots := sessionRoots()
	var paths []string
	seen := make(map[string]bool)

	for _, root := range roots {
		if !common.Exists(root) {
			continue
		}
		isSessionsDir := filepath.Base(root) == "sessions"
		_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if d.IsDir() {
				if path == root {
					return nil
				}
				name := d.Name()
				if skipDirs[name] || archive.IsEntry(d) {
					return filepath.SkipDir
				}
				// Session directories under .../sessions are named --<encoded-path>--.
				if !ctx.All && isSessionsDir && filepath.Dir(path) == root &&
					strings.HasPrefix(name, "--") && strings.HasSuffix(name, "--") {
					if !common.LooseDirMatch(name, ctx.Project) {
						return filepath.SkipDir
					}
				}
				return nil
			}
			if !d.Type().IsRegular() {
				return nil
			}
			base := d.Name()
			if !strings.HasSuffix(base, ".json") && !strings.HasSuffix(base, ".jsonl") {
				return nil
			}
			if !seen[path] {
				seen[path] = true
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
		session := parseCached(path)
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

func sessionRoots() []string {
	var roots []string
	if piRoot, err := common.HomePath(".pi"); err == nil && common.Exists(piRoot) {
		// Prefer dedicated session subdirectories when present so we do not
		// scan ~/.pi/agent/{install,npm,cache,extensions,...}.
		agentSessions := filepath.Join(piRoot, "agent", "sessions")
		directSessions := filepath.Join(piRoot, "sessions")
		added := false
		if common.Exists(agentSessions) {
			roots = append(roots, agentSessions)
			added = true
		}
		if common.Exists(directSessions) {
			roots = append(roots, directSessions)
			added = true
		}
		if !added {
			roots = append(roots, piRoot)
		}
	}
	for _, parts := range [][]string{
		{".config", "pi"},
		{".local", "share", "pi"},
	} {
		if root, err := common.HomePath(parts...); err == nil && common.Exists(root) {
			roots = append(roots, root)
		}
	}
	return roots
}

type piEntry struct {
	Type          string          `json:"type"`
	Name          string          `json:"name"`
	Timestamp     string          `json:"timestamp"`
	CWD           string          `json:"cwd"`
	Project       string          `json:"project"`
	ProjectPath   string          `json:"projectPath"`
	Workspace     string          `json:"workspace"`
	WorkspacePath string          `json:"workspacePath"`
	Title         string          `json:"title"`
	Summary       string          `json:"summary"`
	Prompt        string          `json:"prompt"`
	IsMeta        bool            `json:"isMeta"`
	Content       json.RawMessage `json:"content"`
	Message       *struct {
		Role    string          `json:"role"`
		Content json.RawMessage `json:"content"`
	} `json:"message"`
	Payload *struct {
		Type    string `json:"type"`
		Message string `json:"message"`
	} `json:"payload"`
}

type piTimestampOnly struct {
	Timestamp string `json:"timestamp"`
}

var sessionInfoNeedle = []byte(`"session_info"`)

func parseCached(path string) resume.Session {
	info, err := os.Stat(path)
	if err != nil {
		return resume.Session{}
	}
	if cached, ok := common.CacheGet("pi", path, info.Size(), info.ModTime()); ok {
		return cached
	}
	session := parseLoose(path)
	common.CachePut("pi", path, info.Size(), info.ModTime(), session)
	return session
}

func parseLoose(path string) resume.Session {
	var session resume.Session
	_, modTime, err := common.JSONLBoundedRaw(path, 64*1024, 64*1024, func(line []byte) {
		needFull := session.Project == "" || session.Title == "" || bytes.Contains(line, sessionInfoNeedle)
		if !needFull {
			var tsOnly piTimestampOnly
			if json.Unmarshal(line, &tsOnly) == nil {
				if ts := common.ParseTime(tsOnly.Timestamp); !ts.IsZero() && ts.After(session.UpdatedAt) {
					session.UpdatedAt = ts
				}
			}
			return
		}

		var obj piEntry
		if json.Unmarshal(line, &obj) != nil {
			return
		}
		if session.Project == "" {
			for _, v := range []string{obj.CWD, obj.Project, obj.ProjectPath, obj.Workspace, obj.WorkspacePath} {
				if v != "" {
					session.Project = v
					break
				}
			}
		}
		if session.Title == "" {
			for _, v := range []string{obj.Title, obj.Summary, obj.Prompt} {
				if v != "" {
					session.Title = v
					break
				}
			}
		}
		if session.Title == "" {
			if text := extractUserText(&obj); common.UsefulTitle(text) {
				session.Title = text
			}
		}
		if obj.Type == "session_info" {
			session.Subagent = strings.HasPrefix(obj.Name, "subagent: ") || strings.HasPrefix(obj.Name, "btw: ")
		}
		if ts := common.ParseTime(obj.Timestamp); !ts.IsZero() && ts.After(session.UpdatedAt) {
			session.UpdatedAt = ts
		}
	})
	if err != nil || session.Project == "" {
		return resume.Session{}
	}
	if session.UpdatedAt.IsZero() {
		session.UpdatedAt = modTime
	}
	session.Agent = "pi"
	session.ID = sessionIDFromPath(path)
	session.SourcePath = path
	session.Confidence = "low"
	return session
}

func extractUserText(obj *piEntry) string {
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

func sessionIDFromPath(path string) string {
	base := filepath.Base(path)
	base = strings.TrimSuffix(base, filepath.Ext(base))
	if i := strings.LastIndex(base, "_"); i >= 0 && i+1 < len(base) {
		return base[i+1:]
	}
	return base
}
