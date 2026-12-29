package main

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/BurntSushi/toml"
	"github.com/hmepas/resume/internal/resume"
)

type config struct {
	ArchiveDir string `toml:"archive_dir"`
}

func loadConfig() (config, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return config{}, err
	}
	dir := filepath.Join(home, ".config")
	path := filepath.Join(dir, "resume.toml")
	if _, err := os.Lstat(path); os.IsNotExist(err) {
		// A dangling .config symlink also produces ENOENT for resume.toml.
		if _, err := os.Lstat(dir); !os.IsNotExist(err) {
			if _, err := os.Stat(dir); err != nil {
				return config{}, fmt.Errorf("%s: %w", path, err)
			}
		}
		return config{}, nil
	}
	// Never silently fall back to permanent deletion on a broken config or typo.
	var cfg config
	meta, err := toml.DecodeFile(path, &cfg)
	if err != nil {
		return config{}, fmt.Errorf("%s: %w", path, err)
	}
	// TOML keys are case-sensitive, but the struct decoder also matches
	// ARCHIVE_DIR, which could otherwise override a valid archive_dir.
	for _, key := range meta.Keys() {
		if len(key) != 1 || key[0] != "archive_dir" {
			return config{}, fmt.Errorf("%s: unknown setting %q", path, key)
		}
	}
	if cfg.ArchiveDir != "" {
		cfg.ArchiveDir = resume.ExpandHome(cfg.ArchiveDir)
		if !filepath.IsAbs(cfg.ArchiveDir) {
			return config{}, fmt.Errorf("%s: archive_dir must be an absolute path or start with ~/", path)
		}
		cfg.ArchiveDir = filepath.Clean(cfg.ArchiveDir)
	}
	return cfg, nil
}
