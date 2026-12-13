package resume

import (
	"context"
	"errors"
	"testing"
)

func TestDedupeUsesSessionIDWhenAvailable(t *testing.T) {
	sessions := []Session{
		{Agent: "opencode", ID: "ses_one", SourcePath: "/tmp/opencode.db"},
		{Agent: "opencode", ID: "ses_two", SourcePath: "/tmp/opencode.db"},
		{Agent: "opencode", ID: "ses_one", SourcePath: "/tmp/opencode.db"},
	}

	got := dedupe(sessions)
	if len(got) != 2 {
		t.Fatalf("len(dedupe) = %d, want 2", len(got))
	}
	if got[0].ID != "ses_one" || got[1].ID != "ses_two" {
		t.Fatalf("dedupe IDs = %q, %q; want ses_one, ses_two", got[0].ID, got[1].ID)
	}
}

type fakeAdapter struct {
	sessions []Session
}

func (fakeAdapter) ID() string                            { return "fake" }
func (fakeAdapter) Color() Color                          { return ColorRed }
func (a fakeAdapter) Sessions(Context) ([]Session, error) { return a.sessions, nil }
func (fakeAdapter) Command(session Session) (Command, error) {
	if session.ID == "" {
		return Command{}, errors.New("fake session has no resume id")
	}
	return Command{Name: "fake", Args: []string{"--resume", session.ID}, Dir: "/repo"}, nil
}

func TestCollectDerivesResumeHint(t *testing.T) {
	adapter := fakeAdapter{sessions: []Session{
		{Agent: "fake", ID: "abc", SourcePath: "/tmp/a"},
		{Agent: "fake", SourcePath: "/tmp/b"},
	}}

	sessions, diagnostics := Collect(context.Background(), []Adapter{adapter}, CollectOptions{All: true})
	if len(diagnostics) != 0 {
		t.Fatalf("diagnostics = %v, want none", diagnostics)
	}
	hints := map[string]string{}
	for _, session := range sessions {
		hints[session.SourcePath] = session.ResumeHint
	}
	if got, want := hints["/tmp/a"], "fake --resume abc"; got != want {
		t.Fatalf("ResumeHint = %q, want %q", got, want)
	}
	if got := hints["/tmp/b"]; got != "" {
		t.Fatalf("ResumeHint = %q, want empty", got)
	}
}

func TestVisibleHidesSubagentsBeforeLimit(t *testing.T) {
	sessions := []Session{
		{ID: "sub1", Subagent: true},
		{ID: "top1"},
		{ID: "sub2", Subagent: true},
		{ID: "top2"},
		{ID: "top3"},
	}

	got := Visible(sessions, false, 2)
	if len(got) != 2 || got[0].ID != "top1" || got[1].ID != "top2" {
		t.Fatalf("Visible(hide, 2) = %v, want top1, top2", got)
	}
	got = Visible(sessions, true, 2)
	if len(got) != 2 || got[0].ID != "sub1" || got[1].ID != "top1" {
		t.Fatalf("Visible(show, 2) = %v, want sub1, top1", got)
	}
	if got := Visible(sessions, true, 0); len(got) != 5 {
		t.Fatalf("Visible(show, 0) len = %d, want 5", len(got))
	}
}
