package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadConfig(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	path := filepath.Join(home, ".config", "resume.toml")
	if got, err := loadConfig(); err != nil || got.ArchiveDir != "" {
		t.Fatalf("no config: %+v, %v", got, err)
	}
	if err := os.Mkdir(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ text, want string }{
		{"# comment only", ""},
		{`archive_dir = ""`, ""},
		{`archive_dir = "~/.local/share/resume/archive" # backup`, filepath.Join(home, ".local/share/resume/archive")},
		{`archive_dir = '/mnt/backup #1/'`, "/mnt/backup #1"},
	} {
		if err := os.WriteFile(path, []byte(tc.text), 0o600); err != nil {
			t.Fatal(err)
		}
		if got, err := loadConfig(); err != nil || got.ArchiveDir != tc.want {
			t.Errorf("%q: got %+v, %v, want %q", tc.text, got, err, tc.want)
		}
	}
}

func TestBadConfigNeverFallsBackToDeletion(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	path := filepath.Join(home, ".config", "resume.toml")
	if err := os.Mkdir(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{
		`archive_dir =`, `archiv_dir = "/a"`, `archive_dir = true`, `archive_dir = "relative"`,
		`ARCHIVE_DIR = ""`, "archive_dir = '/backup'\nARCHIVE_DIR = ''",
	} {
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := loadConfig(); err == nil || !strings.Contains(err.Error(), path) {
			t.Errorf("%q: expected error naming the config file, got %v", text, err)
		}
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("missing", path); err != nil {
		t.Fatal(err)
	}
	if _, err := loadConfig(); err == nil {
		t.Error("ignored a broken config symlink")
	}
}

func TestConfigDirectorySymlink(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	dir := filepath.Join(home, "dotfiles")
	if err := os.Symlink(dir, filepath.Join(home, ".config")); err != nil {
		t.Fatal(err)
	}
	if _, err := loadConfig(); err == nil {
		t.Fatal("ignored a broken .config symlink")
	}
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if got, err := loadConfig(); err != nil || got.ArchiveDir != "" {
		t.Fatalf("existing directory without resume.toml: %+v, %v", got, err)
	}
}
