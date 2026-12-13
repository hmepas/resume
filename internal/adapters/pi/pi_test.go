package pi

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSubagentSessionsFlagged(t *testing.T) {
	header := `{"type":"session","version":3,"id":"x","timestamp":"2026-12-12T21:20:00.601Z","cwd":"/p"}` + "\n"
	cases := map[string]bool{
		"": false,
		`{"type":"session_info","name":"my session"}`:         false,
		`{"type":"session_info","name":"subagent: Fix CSS"}`:  true,
		`{"type":"session_info","name":"btw: what is this?"}`: true,
	}
	for info, want := range cases {
		p := filepath.Join(t.TempDir(), "2026-12-12T21-20-00-601Z_x.jsonl")
		if err := os.WriteFile(p, []byte(header+info+"\n"), 0600); err != nil {
			t.Fatal(err)
		}
		if got := parseLoose(p).Subagent; got != want {
			t.Errorf("Subagent = %v, want %v for %q", got, want, info)
		}
	}
}
