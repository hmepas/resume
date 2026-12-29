package agy

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"unicode/utf8"

	"github.com/hmepas/resume/internal/archive"
	"github.com/hmepas/resume/internal/resume"
)

// Archive backs up the same conversation tree as Delete before removing it.
func (Adapter) Archive(session resume.Session, dir string) error {
	root, err := dataRoot()
	if err != nil {
		return err
	}
	// Copy checks the artifacts themselves, not their parent directories.
	// In particular, conversations must not alias the shared DB directory.
	for _, name := range []string{summariesDB, "presence", "brain", "annotations", "conversations"} {
		info, err := os.Lstat(filepath.Join(root, name))
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("agy: refusing to archive through symlink %q", name)
		}
	}
	return removeSession(root, session, &dir)
}

func saveSession(dir string, session resume.Session, root string, targets []artifactTarget, scope *rowScope) error {
	return archive.Save(dir, session, func(e *archive.Entry) error {
		// A summary-only session is valid, but don't silently downgrade a
		// session whose native source disappeared since it was listed.
		if session.SourcePath != "" && session.SourcePath != filepath.Join(root, summariesDB) {
			switch session.SourcePath {
			case filepath.Join(root, "conversations", session.ID+".db"),
				filepath.Join(root, "brain", session.ID, ".system_generated", "logs", "transcript.jsonl"):
				if _, err := os.Lstat(session.SourcePath); err != nil {
					return err
				}
			default:
				return fmt.Errorf("agy: unexpected session source %q", session.SourcePath)
			}
		}
		for _, table := range scope.tables {
			rows, err := scope.exportRows(table)
			if err != nil {
				return err
			}
			if table.name == "conversation_summaries" && len(rows) != len(scope.args) {
				return fmt.Errorf("agy: missing conversation summary for %q or its descendants", session.ID)
			}
			data, err := json.Marshal(rows)
			if err != nil {
				return err
			}
			if err := e.Write(table.name+".json", data); err != nil {
				return err
			}
		}
		for _, target := range targets {
			name, err := filepath.Rel(root, target.path)
			if err != nil {
				return err
			}
			if err := e.Copy(target.path, name); err != nil {
				return err
			}
		}
		return nil
	})
}

// Export every column, including fields not used by the session list.
func (scope *rowScope) exportRows(table rowTarget) ([]map[string]any, error) {
	rows, err := scope.tx.Query("SELECT * FROM "+table.name+" WHERE "+table.where, scope.args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	columns, err := rows.Columns()
	if err != nil {
		return nil, err
	}
	values := make([]any, len(columns))
	dest := make([]any, len(columns))
	for i := range values {
		dest[i] = &values[i]
	}
	result := []map[string]any{}
	for rows.Next() {
		if err := rows.Scan(dest...); err != nil {
			return nil, err
		}
		row := make(map[string]any, len(columns))
		for i, column := range columns {
			if text, ok := values[i].(string); ok && !utf8.ValidString(text) {
				return nil, fmt.Errorf("agy: invalid UTF-8 in %s.%s", table.name, column)
			}
			row[column] = values[i]
		}
		result = append(result, row)
	}
	return result, rows.Err()
}
