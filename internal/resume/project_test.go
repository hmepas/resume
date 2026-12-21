package resume

import (
	"os"
	"path/filepath"
	"testing"
)

func TestExpandHome(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	if got := ExpandHome("~"); got != home {
		t.Fatalf("ExpandHome(~) = %q, want %q", got, home)
	}
	if got, want := ExpandHome("~/x"), filepath.Join(home, "x"); got != want {
		t.Fatalf("ExpandHome(~/x) = %q, want %q", got, want)
	}
	if got := ExpandHome("/abs/path"); got != "/abs/path" {
		t.Fatalf("ExpandHome(/abs/path) = %q, want unchanged", got)
	}
	if got := ExpandHome("~other/x"); got != "~other/x" {
		t.Fatalf("ExpandHome(~other/x) = %q, want unchanged", got)
	}
}

func TestPathMatchesProjectSubdirectory(t *testing.T) {
	project := Project{
		Path: "/repo",
		Root: "/repo",
	}

	if !PathMatches(project, "/repo/apps/api") {
		t.Fatal("PathMatches() rejected project subdirectory")
	}
	if PathMatches(project, "/repo-other") {
		t.Fatal("PathMatches() accepted sibling path")
	}
}

func TestDetectProjectGitRoot(t *testing.T) {
	t.Setenv("GIT_DIR", "")
	t.Setenv("GIT_WORK_TREE", "")

	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	// Standard .git directory.
	repo := filepath.Join(base, "repo")
	sub := filepath.Join(repo, "a", "b")
	if err := os.MkdirAll(filepath.Join(repo, ".git", "hooks"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	got, err := DetectProject(sub)
	if err != nil {
		t.Fatal(err)
	}
	if got.Root != repo || got.Path != sub {
		t.Fatalf("DetectProject(sub) = %+v, want root=%q path=%q", got, repo, sub)
	}

	// Inside .git directory itself: Root falls back to Path.
	hooks := filepath.Join(repo, ".git", "hooks")
	got, err = DetectProject(hooks)
	if err != nil {
		t.Fatal(err)
	}
	if got.Root != hooks {
		t.Fatalf("DetectProject(.git/hooks) Root = %q, want %q", got.Root, hooks)
	}

	// Worktree / submodule .git file.
	wt := filepath.Join(base, "wt")
	wtSub := filepath.Join(wt, "pkg")
	if err := os.MkdirAll(wtSub, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wt, ".git"), []byte("gitdir: ../repo/.git/worktrees/wt\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err = DetectProject(wtSub)
	if err != nil {
		t.Fatal(err)
	}
	if got.Root != wt {
		t.Fatalf("DetectProject(worktree sub) Root = %q, want %q", got.Root, wt)
	}

	// Plain non-git directory.
	plain := filepath.Join(base, "plain")
	if err := os.MkdirAll(plain, 0o755); err != nil {
		t.Fatal(err)
	}
	got, err = DetectProject(plain)
	if err != nil {
		t.Fatal(err)
	}
	if got.Root != plain {
		t.Fatalf("DetectProject(plain) Root = %q, want %q", got.Root, plain)
	}
}
