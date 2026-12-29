package common

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/hmepas/resume/internal/archive"
	"github.com/hmepas/resume/internal/resume"
)

var (
	buf64KPool = sync.Pool{
		New: func() any {
			b := make([]byte, 64*1024)
			return &b
		},
	}
	buf128KPool = sync.Pool{
		New: func() any {
			b := make([]byte, 128*1024)
			return &b
		},
	}
)

func getBuf(size int64) (*[]byte, []byte, *sync.Pool) {
	switch {
	case size <= 64*1024:
		p := buf64KPool.Get().(*[]byte)
		return p, (*p)[:size], &buf64KPool
	case size <= 128*1024:
		p := buf128KPool.Get().(*[]byte)
		return p, (*p)[:size], &buf128KPool
	default:
		b := make([]byte, size)
		return nil, b, nil
	}
}

func putBuf(p *[]byte, pool *sync.Pool) {
	if p != nil && pool != nil {
		pool.Put(p)
	}
}

// ForEachParallel runs fn over items using up to GOMAXPROCS workers.
func ForEachParallel[T any](items []T, fn func(idx int, item T)) {
	n := len(items)
	if n == 0 {
		return
	}
	if n == 1 {
		fn(0, items[0])
		return
	}
	workers := runtime.GOMAXPROCS(0)
	if workers < 1 {
		workers = 1
	}
	if workers > n {
		workers = n
	}
	if workers == 1 {
		for i, item := range items {
			fn(i, item)
		}
		return
	}

	var (
		wg sync.WaitGroup
		ch = make(chan int, n)
	)
	for i := range items {
		ch <- i
	}
	close(ch)

	wg.Add(workers)
	for range workers {
		go func() {
			defer wg.Done()
			for idx := range ch {
				fn(idx, items[idx])
			}
		}()
	}
	wg.Wait()
}

func HomePath(parts ...string) (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(append([]string{home}, parts...)...), nil
}

func Exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

const maxJSONLLine = 8 * 1024 * 1024

// JSONLLines parses each line as a JSON object. Lines longer than maxJSONLLine
// are skipped so one oversized entry does not hide the rest of the file.
func JSONLLines(path string, fn func(map[string]any)) error {
	return JSONLLinesRaw(path, func(line []byte) {
		var obj map[string]any
		if err := json.Unmarshal(line, &obj); err == nil {
			fn(obj)
		}
	})
}

// JSONLLinesRaw yields each trimmed non-empty line up to maxJSONLLine bytes.
// Lines longer than maxJSONLLine are skipped so one oversized entry does not
// hide the rest of the file. The slice passed to fn is reused between calls.
func JSONLLinesRaw(path string, fn func([]byte)) error {
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()

	return scanReaderLines(file, fn)
}

func scanReaderLines(r io.Reader, fn func([]byte)) error {
	reader := bufio.NewReaderSize(r, 64*1024)
	line := make([]byte, 0, 4*1024)
	skipping := false
	for {
		part, readErr := reader.ReadSlice('\n')
		if readErr == nil {
			part = part[:len(part)-1]
		}
		if !skipping && len(line)+len(part) > maxJSONLLine {
			skipping = true
			line = line[:0]
		}
		if !skipping {
			line = append(line, part...)
		}
		if readErr == bufio.ErrBufferFull {
			continue
		}

		if !skipping {
			if trimmed := bytes.TrimSpace(line); len(trimmed) > 0 {
				fn(trimmed)
			}
		}
		line = line[:0]
		skipping = false

		if readErr == io.EOF {
			return nil
		}
		if readErr != nil {
			return readErr
		}
	}
}

// JSONLBounded parses complete JSONL lines from the first headMax bytes and
// the last tailMax bytes of the file, skipping the middle. Small files are
// parsed in full. Lines cut by either boundary are dropped.
func JSONLBounded(path string, headMax, tailMax int64, fn func(map[string]any)) error {
	_, _, err := JSONLBoundedRaw(path, headMax, tailMax, func(line []byte) {
		var obj map[string]any
		if err := json.Unmarshal(line, &obj); err == nil {
			fn(obj)
		}
	})
	return err
}

// JSONLBoundedRaw yields complete trimmed JSONL lines from the first headMax
// bytes and last tailMax bytes of path, skipping the middle. Small files are
// read in full in a single read. Returns the file's size and modtime from the
// single Stat call so callers avoid redundant os.Stat calls.
func JSONLBoundedRaw(path string, headMax, tailMax int64, fn func([]byte)) (int64, time.Time, error) {
	file, err := os.Open(path)
	if err != nil {
		return 0, time.Time{}, err
	}
	defer file.Close()

	info, err := file.Stat()
	if err != nil {
		return 0, time.Time{}, err
	}
	size := info.Size()
	modTime := info.ModTime()
	if size == 0 {
		return 0, modTime, nil
	}

	if size <= headMax+tailMax {
		p, buf, pool := getBuf(size)
		defer putBuf(p, pool)
		n, err := io.ReadFull(file, buf)
		if err != nil && err != io.EOF && err != io.ErrUnexpectedEOF {
			return size, modTime, err
		}
		scanChunkLines(buf[:n], fn)
		return size, modTime, nil
	}

	hp, head, hpool := getBuf(headMax)
	defer putBuf(hp, hpool)
	n, err := io.ReadFull(file, head)
	if err != nil && err != io.EOF && err != io.ErrUnexpectedEOF {
		return size, modTime, err
	}
	if i := bytes.LastIndexByte(head[:n], '\n'); i >= 0 {
		scanChunkLines(head[:i+1], fn)
	}

	tp, tail, tpool := getBuf(tailMax)
	defer putBuf(tp, tpool)
	n, err = file.ReadAt(tail, size-tailMax)
	if err != nil && err != io.EOF {
		return size, modTime, err
	}
	// The first tail line is usually cut in the middle; skip it.
	if i := bytes.IndexByte(tail[:n], '\n'); i >= 0 {
		scanChunkLines(tail[i+1:n], fn)
	}
	return size, modTime, nil
}

func scanChunkLines(data []byte, fn func([]byte)) {
	for len(data) > 0 {
		var line []byte
		if i := bytes.IndexByte(data, '\n'); i >= 0 {
			line = data[:i]
			data = data[i+1:]
		} else {
			line = data
			data = nil
		}
		if len(line) > maxJSONLLine {
			continue
		}
		if line = bytes.TrimSpace(line); len(line) > 0 {
			fn(line)
		}
	}
}

// FirstLine reads the first line of path up to maxBytes. It uses a small initial
// read buffer to avoid large per-file allocations on typical JSONL headers.
func FirstLine(path string, maxBytes int) ([]byte, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	return ReadFirstLine(file, maxBytes)
}

// ReadFirstLine reads the first line from r up to maxBytes.
func ReadFirstLine(r io.Reader, maxBytes int) ([]byte, error) {
	var small [4096]byte
	n, err := r.Read(small[:])
	if n > 0 {
		if i := bytes.IndexByte(small[:n], '\n'); i >= 0 {
			line := small[:i]
			if len(line) > maxBytes {
				return nil, errors.New("line too long")
			}
			out := make([]byte, len(line))
			copy(out, line)
			return out, nil
		}
	}
	if err == io.EOF {
		if n > maxBytes {
			return nil, errors.New("line too long")
		}
		out := make([]byte, n)
		copy(out, small[:n])
		return out, nil
	}
	if err != nil {
		return nil, err
	}

	line := make([]byte, n, 8192)
	copy(line, small[:n])
	reader := bufio.NewReaderSize(r, 16*1024)
	for {
		part, readErr := reader.ReadSlice('\n')
		if readErr == nil {
			part = part[:len(part)-1]
		}
		if len(line)+len(part) > maxBytes {
			return nil, errors.New("line too long")
		}
		line = append(line, part...)
		if readErr == bufio.ErrBufferFull {
			continue
		}
		if readErr != nil && readErr != io.EOF {
			return nil, readErr
		}
		return line, nil
	}
}

// ExtractContentText decodes a message content field that is either a JSON
// string or an array of objects with "text" string fields.
func ExtractContentText(raw json.RawMessage) string {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 {
		return ""
	}
	switch raw[0] {
	case '"':
		var s string
		if json.Unmarshal(raw, &s) == nil {
			return s
		}
	case '[':
		var items []struct {
			Text string `json:"text"`
		}
		if json.Unmarshal(raw, &items) == nil {
			var parts []string
			for _, item := range items {
				if item.Text != "" {
					parts = append(parts, item.Text)
				}
			}
			return strings.Join(parts, " ")
		}
	}
	return ""
}

// LooseDirMatch reports whether an encoded project dir name could refer to a
// path inside the project. Path separators and punctuation are normalized to
// "-", so over-matching is possible (caller filters precisely by cwd), while
// under-matching is prevented.
func LooseDirMatch(dirName string, project resume.Project) bool {
	dir := looseKey(dirName)
	for _, path := range []string{project.Root, project.Path} {
		key := looseKey(path)
		if key == "" {
			continue
		}
		if dir == key || strings.HasPrefix(dir, key+"-") {
			return true
		}
	}
	return false
}

func looseKey(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
		} else {
			b.WriteRune('-')
		}
	}
	return strings.Trim(b.String(), "-")
}

func FileModTime(path string) time.Time {
	info, err := os.Stat(path)
	if err != nil {
		return time.Time{}
	}
	return info.ModTime()
}

func WalkFiles(root string, fn func(string)) error {
	if !Exists(root) {
		return nil
	}
	return filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if archive.IsEntry(d) {
			return filepath.SkipDir
		}
		if d.Type().IsRegular() {
			fn(path)
		}
		return nil
	})
}

func String(obj map[string]any, keys ...string) string {
	var cur any = obj
	for _, key := range keys {
		m, ok := cur.(map[string]any)
		if !ok {
			return ""
		}
		cur = m[key]
	}
	switch v := cur.(type) {
	case string:
		return v
	default:
		return ""
	}
}

var parseTimeLayouts = []string{
	time.RFC3339Nano,
	"2006-01-02T15-04-05.000Z",
	"2006-01-02T15-04",
}

func ParseTime(s string) time.Time {
	if s == "" {
		return time.Time{}
	}
	for _, layout := range parseTimeLayouts {
		if t, err := time.Parse(layout, s); err == nil {
			return t
		}
	}
	return time.Time{}
}

func FirstUserText(obj map[string]any) string {
	if isMeta, _ := obj["isMeta"].(bool); isMeta {
		return ""
	}

	if typ, _ := obj["type"].(string); typ == "event_msg" {
		payload, _ := obj["payload"].(map[string]any)
		if payloadType, _ := payload["type"].(string); payloadType != "user_message" {
			return ""
		}
		if text, _ := payload["message"].(string); text != "" {
			return text
		}
	}

	msg, ok := obj["message"].(map[string]any)
	if ok {
		if role, _ := msg["role"].(string); role == "user" {
			return contentText(msg["content"])
		}
	}
	if typ, _ := obj["type"].(string); typ == "user" {
		return contentText(obj["content"])
	}
	return ""
}

var localCommandPrefixes = []string{
	"<local-command-caveat>",
	"<local-command-stdout>",
	"<local-command-stderr>",
	"<command-name>",
}

func UsefulTitle(text string) bool {
	text = strings.TrimSpace(text)
	if text == "" || text == "." {
		return false
	}
	for _, prefix := range localCommandPrefixes {
		if strings.HasPrefix(text, prefix) {
			return false
		}
	}
	return true
}

func contentText(v any) string {
	switch c := v.(type) {
	case string:
		return c
	case []any:
		var parts []string
		for _, item := range c {
			if m, ok := item.(map[string]any); ok {
				if text, _ := m["text"].(string); text != "" {
					parts = append(parts, text)
				}
			}
		}
		return strings.Join(parts, " ")
	default:
		return ""
	}
}

func Missing(path string) error {
	if Exists(path) {
		return nil
	}
	return errors.New(path + " not found")
}
