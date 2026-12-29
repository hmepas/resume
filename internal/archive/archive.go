// Package archive saves private, self-contained backups of individual sessions.
package archive

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/hmepas/resume/internal/resume"
)

const (
	suffix        = ".resume-archive"
	pendingSuffix = ".resume-pending"
)

var entryName = regexp.MustCompile(`^[0-9]{8}T[0-9]{6}Z-[0-9]+\.resume-(archive|pending)$`)

// IsEntry lets scanners skip backups even if the archive is inside an agent's
// session tree or the configured archive directory has since changed.
func IsEntry(d fs.DirEntry) bool {
	return d.IsDir() && entryName.MatchString(d.Name())
}

type Entry struct {
	path    string
	info    fs.FileInfo
	sources map[string]fs.FileInfo
}

// Save finishes the entire backup before the adapter may remove anything.
// Each attempt owns a new directory: retries cannot overwrite a previous backup,
// including one left behind by a failure during removal.
func Save(dir string, session resume.Session, write func(*Entry) error) error {
	if dir == "" || !filepath.IsLocal(session.Agent) || filepath.Base(session.Agent) != session.Agent || session.Agent == "." {
		return fmt.Errorf("invalid archive directory or agent %q", session.Agent)
	}
	parent := filepath.Join(dir, session.Agent)
	// MkdirAll can create multiple ancestors. The first existing directory
	// also needs syncing because it gains a new child.
	var parents []string
	for p := parent; ; p = filepath.Dir(p) {
		parents = append(parents, p)
		if _, err := os.Stat(p); err == nil {
			break
		} else if !os.IsNotExist(err) || filepath.Dir(p) == p {
			return err
		}
	}
	if err := os.MkdirAll(parent, 0o700); err != nil {
		return err
	}
	now := time.Now().UTC()
	path, err := os.MkdirTemp(parent, now.Format("20060102T150405Z-")+"*"+pendingSuffix)
	if err != nil {
		return err
	}
	complete := false
	defer func() {
		if !complete {
			os.RemoveAll(path)
		}
	}()
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	e := &Entry{path: path, info: info, sources: make(map[string]fs.FileInfo)}
	if err := write(e); err != nil {
		return err
	}
	metadata, err := json.Marshal(struct {
		resume.Session
		ArchivedAt time.Time `json:"archived_at"`
	}{session, now})
	if err != nil {
		return err
	}
	if err := writeFile(filepath.Join(path, "metadata.json"), bytes.NewReader(append(metadata, '\n'))); err != nil {
		return err
	}
	// Publish only complete entries. Sync directory entries as well as file
	// data before allowing removal, even when the source is on another disk.
	if err := syncTree(path); err != nil {
		return err
	}
	if err := e.checkSources(); err != nil {
		return err
	}
	final := strings.TrimSuffix(path, pendingSuffix) + suffix
	if err := os.Rename(path, final); err != nil {
		return err
	}
	path = final
	e.path = final
	for _, p := range parents {
		if err := syncDir(p); err != nil {
			return err
		}
	}
	// Recheck after the potentially slow sync, just before allowing removal.
	if err := e.checkSources(); err != nil {
		return err
	}
	complete = true
	return nil
}

func sameVersion(a, b fs.FileInfo) bool {
	return os.SameFile(a, b) && a.Size() == b.Size() && a.ModTime().Equal(b.ModTime())
}

func (e *Entry) checkSources() error {
	for source, before := range e.sources {
		after, err := os.Lstat(source)
		if err != nil {
			return err
		}
		if !sameVersion(before, after) {
			return fmt.Errorf("source changed during backup: %s", source)
		}
	}
	return nil
}

func syncTree(path string) error {
	entries, err := os.ReadDir(path)
	if err != nil {
		return err
	}
	for _, child := range entries {
		if child.IsDir() {
			if err := syncTree(filepath.Join(path, child.Name())); err != nil {
				return err
			}
		}
	}
	return syncDir(path)
}

func syncDir(path string) error {
	d, err := os.Open(path)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}

// Copy preserves native files and directory trees without following symlinks.
// Keep JSONL journals linked to their original inodes, including those nested
// inside an artifact tree. Other artifacts (e.g. databases) are snapshots.
func (e *Entry) Copy(source, name string) error {
	if !filepath.IsLocal(name) {
		return fmt.Errorf("invalid archive path %q", name)
	}
	return filepath.WalkDir(source, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		e.sources[path] = info
		rel, err := filepath.Rel(source, path)
		if err != nil {
			return err
		}
		target := filepath.Join(e.path, "files", name, rel)
		if info.IsDir() {
			if os.SameFile(info, e.info) {
				return fmt.Errorf("archive is inside source directory %q", source)
			}
			return os.MkdirAll(target, 0o700)
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("refusing to archive non-regular file %q", path)
		}
		if strings.HasSuffix(path, ".jsonl") {
			return e.linkJournal(path, filepath.Join(name, rel), info)
		}
		f, err := os.Open(path)
		if err != nil {
			return err
		}
		defer f.Close()
		return writeFile(target, f)
	})
}

// Write stores adapter-generated data, such as a session export from a shared DB.
func (e *Entry) Write(name string, data []byte) error {
	if !filepath.IsLocal(name) {
		return fmt.Errorf("invalid archive path %q", name)
	}
	return writeFile(filepath.Join(e.path, "files", name), bytes.NewReader(data))
}

func writeFile(path string, r io.Reader) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = io.Copy(f, r)
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	return err
}
