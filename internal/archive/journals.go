package archive

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"

	"github.com/hmepas/resume/internal/resume"
)

// Journal carries the identity used to decide that a file belongs to the
// selected session. Info is optional for adapters with no discovery scan.
type Journal struct {
	Path string
	Info os.FileInfo
}

// MoveJournals links every journal into the archive before removing any of
// the old names. Even writes through an already-open descriptor are retained.
// A cross-device copy followed by unlink cannot provide that guarantee.
func MoveJournals(dir string, session resume.Session, root string, journals []Journal) error {
	var entry *Entry
	err := Save(dir, session, func(e *Entry) error {
		entry = e
		for _, j := range journals {
			name, err := filepath.Rel(root, j.Path)
			if err != nil || !filepath.IsLocal(name) {
				return fmt.Errorf("invalid journal path %q", j.Path)
			}
			if err := e.linkJournal(j.Path, name, j.Info); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	// Never unlink by the original name: an agent can replace it between a
	// stat and an unlink. Detach first, then inspect the inode we actually got.
	stage, err := os.MkdirTemp(entry.path, ".detach-*")
	if err != nil {
		return err
	}
	defer os.Remove(stage) // Only remove an empty directory, never a replacement.
	detached := filepath.Join(stage, "journal")
	for _, j := range journals {
		path := j.Path
		if err := os.Rename(path, detached); err != nil {
			return err
		}
		if err := finishDetach(detached, path, entry.sources[path]); err != nil {
			return err
		}
	}
	return nil
}

func finishDetach(detached, original string, archived os.FileInfo) error {
	info, err := os.Lstat(detached)
	if err != nil {
		return err
	}
	if os.SameFile(info, archived) {
		return os.Remove(detached)
	}
	// Restore without clobbering another file created at the original name.
	if err := os.Link(detached, original); err != nil {
		return fmt.Errorf("replacement retained at %s: %w", detached, err)
	}
	if err := os.Remove(detached); err != nil {
		return err
	}
	return fmt.Errorf("journal replaced during backup; restored %s", original)
}

func (e *Entry) linkJournal(path, name string, expected os.FileInfo) error {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("not a regular journal: %s", path)
	}
	if expected != nil && !sameVersion(expected, info) {
		return fmt.Errorf("journal changed since discovery: %s", path)
	}
	target := filepath.Join(e.path, "files", name)
	if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
		return err
	}
	if err := os.Link(path, target); err != nil {
		if errors.Is(err, syscall.EXDEV) {
			return errors.New("choose an archive on the same filesystem as the session")
		}
		return err
	}
	linked, err := os.Lstat(target)
	if err != nil {
		return err
	}
	if !os.SameFile(info, linked) {
		return fmt.Errorf("journal replaced during backup: %s", path)
	}
	e.sources[path] = info
	return f.Sync()
}
