package common

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/hmepas/resume/internal/resume"
)

const cacheVersion = 1

type cacheEntry struct {
	Size    int64          `json:"sz"`
	ModNano int64          `json:"mt"`
	Empty   bool           `json:"e,omitempty"`
	Session resume.Session `json:"s,omitempty"`
}

type cacheFile struct {
	Version int                   `json:"v"`
	Entries map[string]cacheEntry `json:"entries"`
}

// FileCache stores parsed session metadata keyed by adapter + path and
// validated against the file's size and modification time.
type FileCache struct {
	path    string
	mu      sync.RWMutex
	entries map[string]cacheEntry
	dirty   bool
}

func OpenFileCache(path string) *FileCache {
	c := &FileCache{
		path:    path,
		entries: make(map[string]cacheEntry),
	}
	if path == "" {
		return c
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return c
	}
	var cf cacheFile
	if json.Unmarshal(data, &cf) != nil || cf.Version != cacheVersion || cf.Entries == nil {
		return c
	}
	c.entries = cf.Entries
	return c
}

func cacheKey(adapter, path string) string {
	return adapter + "\x00" + path
}

// Get returns the cached session when the file's size and modTime match.
// The second return value reports whether a valid entry (including a cached
// negative/empty result) was found.
func (c *FileCache) Get(adapter, path string, size int64, modTime time.Time) (resume.Session, bool) {
	if c == nil {
		return resume.Session{}, false
	}
	key := cacheKey(adapter, path)
	modNano := modTime.UnixNano()
	c.mu.RLock()
	entry, ok := c.entries[key]
	c.mu.RUnlock()
	if !ok || entry.Size != size || entry.ModNano != modNano {
		return resume.Session{}, false
	}
	if entry.Empty {
		return resume.Session{}, true
	}
	return entry.Session, true
}

func (c *FileCache) Put(adapter, path string, size int64, modTime time.Time, session resume.Session) {
	if c == nil || c.path == "" {
		return
	}
	key := cacheKey(adapter, path)
	entry := cacheEntry{
		Size:    size,
		ModNano: modTime.UnixNano(),
		Empty:   session.SourcePath == "",
		Session: session,
	}
	c.mu.Lock()
	c.entries[key] = entry
	c.dirty = true
	c.mu.Unlock()
}

func (c *FileCache) Flush() error {
	if c == nil || c.path == "" {
		return nil
	}
	c.mu.Lock()
	if !c.dirty {
		c.mu.Unlock()
		return nil
	}
	snapshot := make(map[string]cacheEntry, len(c.entries))
	for k, v := range c.entries {
		snapshot[k] = v
	}
	c.dirty = false
	c.mu.Unlock()

	if err := os.MkdirAll(filepath.Dir(c.path), 0o755); err != nil {
		return err
	}
	data, err := json.Marshal(cacheFile{
		Version: cacheVersion,
		Entries: snapshot,
	})
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(c.path), "sessions-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		os.Remove(tmpName)
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpName)
		return err
	}
	if err := os.Rename(tmpName, c.path); err != nil {
		os.Remove(tmpName)
		return err
	}
	return nil
}

var (
	defaultCacheOnce sync.Once
	defaultCacheInst *FileCache
)

func defaultCache() *FileCache {
	defaultCacheOnce.Do(func() {
		if testing.Testing() || os.Getenv("RESUME_NO_CACHE") != "" {
			return
		}
		dir, err := os.UserCacheDir()
		if err != nil || dir == "" {
			return
		}
		defaultCacheInst = OpenFileCache(filepath.Join(dir, "resume", "sessions-v1.json"))
	})
	return defaultCacheInst
}

// CacheGet looks up a cached session for (adapter, path, size, modTime).
func CacheGet(adapter, path string, size int64, modTime time.Time) (resume.Session, bool) {
	return defaultCache().Get(adapter, path, size, modTime)
}

// CachePut records a parsed session in the process cache.
func CachePut(adapter, path string, size int64, modTime time.Time, session resume.Session) {
	defaultCache().Put(adapter, path, size, modTime, session)
}

// FlushCache persists any newly cached entries to disk.
func FlushCache() {
	if defaultCacheInst != nil {
		_ = defaultCacheInst.Flush()
	}
}
