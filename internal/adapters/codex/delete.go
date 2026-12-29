package codex

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/hmepas/resume/internal/adapters/common"
	"github.com/hmepas/resume/internal/archive"
	"github.com/hmepas/resume/internal/resume"
)

func isGuardian(obj map[string]any) bool {
	return common.String(obj, "payload", "thread_source") == "guardian_review" ||
		common.String(obj, "payload", "source", "subagent", "other") == "guardian"
}

func (Adapter) DeleteScope() string { return "session and its guardian reviews" }

// Delete removes guardian journals first, keeping the parent available
// for a retry if deleting a review fails. Ordinary subagent journals are retained.
func (Adapter) Delete(session resume.Session) error {
	return removeSession(session, "")
}

func (Adapter) Archive(session resume.Session, dir string) error {
	if dir == "" {
		return errors.New("empty archive directory")
	}
	return removeSession(session, dir)
}

func removeSession(session resume.Session, archiveDir string) error {
	root, err := common.HomePath(".codex")
	if err != nil {
		return err
	}
	type journal struct {
		file              archive.Journal
		id, owner, parent string
		guardian          bool
	}
	var source archive.Journal
	var journals []journal
	for _, dir := range []string{"sessions", "archived_sessions"} {
		err = filepath.WalkDir(filepath.Join(root, dir), func(path string, entry fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				if os.IsNotExist(walkErr) && path == filepath.Join(root, dir) {
					return nil
				}
				return walkErr
			}
			if archive.IsEntry(entry) {
				return filepath.SkipDir
			}
			if !entry.Type().IsRegular() {
				return nil
			}
			if !strings.HasSuffix(path, ".jsonl") {
				return nil
			}
			f, e := os.Open(path)
			if e != nil {
				return e
			}
			defer f.Close()
			var obj map[string]any
			if err := json.NewDecoder(f).Decode(&obj); err != nil {
				// Ignore empty or unrecognized JSONL as discovery does. A disk
				// read failure, however, can hide an entire guardian branch.
				var readErr *os.PathError
				if archiveDir != "" && errors.As(err, &readErr) {
					return err
				}
				return nil
			}
			if common.String(obj, "type") != "session_meta" {
				return nil
			}
			j := journal{
				file:     archive.Journal{Path: path},
				id:       common.String(obj, "payload", "id"),
				owner:    common.String(obj, "payload", "session_id"),
				parent:   common.String(obj, "payload", "parent_thread_id"),
				guardian: isGuardian(obj),
			}
			if archiveDir != "" && (j.guardian || path == session.SourcePath) {
				// Use the descriptor that supplied the metadata, not a fresh
				// path lookup that could point at a different conversation.
				info, err := f.Stat()
				if err != nil {
					return err
				}
				j.file.Info = info
				if path == session.SourcePath && j.id == session.ID && !j.guardian {
					source = j.file
				}
			}
			journals = append(journals, j)
			return nil
		})
		if err != nil {
			return err
		}
	}
	related := map[string]bool{}
	if session.ID != "" {
		related[session.ID] = true
	}
	for changed := true; changed; {
		changed = false
		for _, j := range journals {
			if j.id != "" && !related[j.id] && (related[j.owner] || related[j.parent]) {
				related[j.id] = true
				changed = true
			}
		}
	}
	var reviews []archive.Journal
	for _, j := range journals {
		if j.guardian && related[j.id] && j.file.Path != session.SourcePath {
			reviews = append(reviews, j.file)
		}
	}
	if archiveDir != "" {
		if source.Info == nil {
			return errors.New("cannot verify the selected Codex session; refresh the list")
		}
		// Back up exactly this set, without a second scan that could pick up
		// a new, unarchived guardian between backup and removal.
		return archive.MoveJournals(archiveDir, session, root, append(reviews, source))
	}
	for _, review := range reviews {
		if err := os.Remove(review.Path); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	return os.Remove(session.SourcePath)
}
