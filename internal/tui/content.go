package tui

import (
	"bytes"
	"context"
	"io"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync"

	"github.com/hmepas/resume/internal/resume"
)

type searchEntry struct {
	scanned map[string]bool
	matched map[string]bool
}

// contentSearcher greps session source files with the first available of
// rg/ag/grep (or an in-process parallel scan for small narrowed candidate sets)
// so `/` also matches transcript content, not just titles.
type contentSearcher struct {
	tool  []string
	mu    sync.Mutex
	cache map[string]*searchEntry
}

func newContentSearcher() *contentSearcher {
	s := &contentSearcher{cache: map[string]*searchEntry{}}
	for _, candidate := range [][]string{
		{"rg", "-l", "-i", "-F", "--no-messages", "--no-config", "--no-ignore", "--"},
		{"ag", "-l", "-i", "-Q", "--silent", "--"},
		{"grep", "-l", "-i", "-F", "-s", "--"},
	} {
		if _, err := exec.LookPath(candidate[0]); err == nil {
			s.tool = candidate
			break
		}
	}
	return s
}

func uniqueSourcePaths(sessions []resume.Session) []string {
	seen := make(map[string]bool, len(sessions))
	paths := make([]string, 0, len(sessions))
	for _, session := range sessions {
		if session.SourcePath == "" || seen[session.SourcePath] {
			continue
		}
		seen[session.SourcePath] = true
		paths = append(paths, session.SourcePath)
	}
	return paths
}

// lookup returns cached content matches if every path in sessions is already
// resolved (either scanned directly or eliminated via a shorter cached query).
// The second return value is true when no disk scan is needed.
func (s *contentSearcher) lookup(sessions []resume.Session, query string) (map[string]bool, bool) {
	trimmed := strings.TrimSpace(query)
	if s == nil || s.tool == nil || len([]rune(trimmed)) < 2 {
		return nil, true
	}
	lower := strings.ToLower(trimmed)
	paths := uniqueSourcePaths(sessions)
	if len(paths) == 0 {
		return nil, true
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	entry := s.ensureEntryLocked(lower)
	toScan := s.resolveLocked(lower, entry, paths)
	if len(toScan) == 0 {
		return cloneBoolMap(entry.matched), true
	}
	return nil, false
}

// matches returns the source paths whose file content contains query as a
// case-insensitive substring. Nil when no tool is available or the query is
// too short to be worth a scan.
func (s *contentSearcher) matches(sessions []resume.Session, query string) map[string]bool {
	return s.searchContext(context.Background(), sessions, query)
}

// searchContext runs a cancellable content search over sessions for query.
// Returns nil when canceled or when no search is needed.
func (s *contentSearcher) searchContext(ctx context.Context, sessions []resume.Session, query string) map[string]bool {
	trimmed := strings.TrimSpace(query)
	if s == nil || s.tool == nil || len([]rune(trimmed)) < 2 {
		return nil
	}
	lower := strings.ToLower(trimmed)
	paths := uniqueSourcePaths(sessions)
	if len(paths) == 0 {
		return nil
	}

	s.mu.Lock()
	entry := s.ensureEntryLocked(lower)
	toScan := s.resolveLocked(lower, entry, paths)
	if len(toScan) == 0 {
		res := cloneBoolMap(entry.matched)
		s.mu.Unlock()
		return res
	}
	tool := s.tool
	s.mu.Unlock()

	var found map[string]bool
	if isASCII(lower) && canScanInProcess(toScan) {
		found = scanFilesASCII(ctx, toScan, []byte(lower))
	} else {
		found = runExternalSearch(ctx, tool, trimmed, toScan)
	}
	if ctx.Err() != nil {
		return nil
	}

	s.mu.Lock()
	for _, p := range toScan {
		entry.scanned[p] = true
	}
	for p := range found {
		entry.matched[p] = true
	}
	res := cloneBoolMap(entry.matched)
	s.mu.Unlock()
	return res
}

func (s *contentSearcher) ensureEntryLocked(lower string) *searchEntry {
	entry, ok := s.cache[lower]
	if !ok {
		entry = &searchEntry{
			scanned: make(map[string]bool),
			matched: make(map[string]bool),
		}
		s.cache[lower] = entry
	}
	return entry
}

// resolveLocked checks which paths still need scanning for lower, pruning any
// path already proven non-matching by a shorter cached substring query.
func (s *contentSearcher) resolveLocked(lower string, entry *searchEntry, paths []string) []string {
	var supersets []*searchEntry
	for prevQ, prevEntry := range s.cache {
		if len(prevQ) < len(lower) && strings.Contains(lower, prevQ) {
			supersets = append(supersets, prevEntry)
		}
	}

	var toScan []string
	for _, p := range paths {
		if entry.scanned[p] {
			continue
		}
		pruned := false
		for _, sup := range supersets {
			if sup.scanned[p] && !sup.matched[p] {
				pruned = true
				break
			}
		}
		if pruned {
			entry.scanned[p] = true
			continue
		}
		toScan = append(toScan, p)
	}
	return toScan
}

func cloneBoolMap(m map[string]bool) map[string]bool {
	if len(m) == 0 {
		return map[string]bool{}
	}
	out := make(map[string]bool, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

const (
	inProcessMaxFiles = 32
	inProcessMaxBytes = 4 * 1024 * 1024
)

func canScanInProcess(paths []string) bool {
	if len(paths) == 0 || len(paths) > inProcessMaxFiles {
		return false
	}
	var total int64
	for _, p := range paths {
		info, err := os.Stat(p)
		if err != nil {
			continue
		}
		total += info.Size()
		if total > inProcessMaxBytes {
			return false
		}
	}
	return true
}

func scanFilesASCII(ctx context.Context, paths []string, lowerNeedle []byte) map[string]bool {
	if len(paths) == 0 || len(lowerNeedle) == 0 {
		return map[string]bool{}
	}
	hits := make([]bool, len(paths))
	workers := runtime.GOMAXPROCS(0)
	if workers > len(paths) {
		workers = len(paths)
	}
	if workers < 1 {
		workers = 1
	}

	var (
		wg sync.WaitGroup
		ch = make(chan int, len(paths))
	)
	for i := range paths {
		ch <- i
	}
	close(ch)

	wg.Add(workers)
	for range workers {
		go func() {
			defer wg.Done()
			buf := make([]byte, 64*1024+len(lowerNeedle))
			for idx := range ch {
				if ctx.Err() != nil {
					return
				}
				if fileContainsASCII(ctx, paths[idx], lowerNeedle, buf) {
					hits[idx] = true
				}
			}
		}()
	}
	wg.Wait()

	matched := make(map[string]bool)
	for i, hit := range hits {
		if hit {
			matched[paths[i]] = true
		}
	}
	return matched
}

func fileContainsASCII(ctx context.Context, path string, lowerNeedle, buf []byte) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()

	overlap := len(lowerNeedle) - 1
	carry := 0
	first := true
	for {
		if ctx.Err() != nil {
			return false
		}
		n, readErr := f.Read(buf[carry:])
		if n > 0 {
			chunk := buf[:carry+n]
			// Match ripgrep's binary heuristic: skip files with NUL in the first block.
			if first {
				first = false
				checkLen := min(len(chunk), 4096)
				if bytes.IndexByte(chunk[:checkLen], 0) >= 0 {
					return false
				}
			}
			asciiLowerInPlace(chunk[carry : carry+n])
			if bytes.Index(chunk, lowerNeedle) >= 0 {
				return true
			}
			if overlap > 0 {
				if len(chunk) >= overlap {
					copy(buf[:overlap], chunk[len(chunk)-overlap:])
					carry = overlap
				} else {
					carry = len(chunk)
				}
			}
		}
		if readErr == io.EOF {
			return false
		}
		if readErr != nil {
			return false
		}
	}
}

func asciiLowerInPlace(b []byte) {
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			b[i] = c + ('a' - 'A')
		}
	}
}

func runExternalSearch(ctx context.Context, tool []string, query string, paths []string) map[string]bool {
	// Full histories can exceed the OS argument size limit.
	base := append(append([]string{}, tool[1:]...), query)
	matched := map[string]bool{}
	for len(paths) > 0 {
		if ctx.Err() != nil {
			return nil
		}
		n, size := 0, 0
		for n < len(paths) && size < 128*1024 {
			size += len(paths[n]) + 1
			n++
		}
		out, _ := exec.CommandContext(ctx, tool[0], append(base, paths[:n]...)...).Output()
		if ctx.Err() != nil {
			return nil
		}
		paths = paths[n:]
		for _, line := range strings.Split(string(out), "\n") {
			if line = strings.TrimSpace(line); line != "" {
				matched[line] = true
			}
		}
	}
	return matched
}
