# resume

Find and resume your last AI coding session, even when you forgot which agent you used.

`resume` is a small terminal tool that scans local session history for multiple AI coding agents, filters it to the current project, and opens an fzf-like picker sorted by recent activity.

```sh
cd ~/projects/my-app
resume
```

It answers the boring question that keeps stealing time:

> Was this project last touched in Claude Code, Codex, Cursor, Gemini, Antigravity (`agy`), Prime Agent, Pi, or something else?

## Features

- Cross-agent session discovery for the current Git repository.
- Interactive fuzzy picker with Vim-style navigation and mouse support.
- Native resume launching for supported agents.
- Stable agent colors using your terminal theme palette.
- JSON and table output for scripts.
- Read-only scanning by default; confirmed removal can archive sessions for later analysis.
- No daemon, database, telemetry, or cloud sync.
- Single Go binary for macOS and Linux.

## Install

### Homebrew

```sh
brew install hmepas/resume/resume
```

The Homebrew formula should install prebuilt GitHub Release artifacts by default. Users should not need Go or a compiler unless they explicitly choose a source build.

### curl

```sh
curl -fsSL https://raw.githubusercontent.com/hmepas/resume/main/scripts/install.sh | sh
```

Install a specific release:

```sh
curl -fsSL https://raw.githubusercontent.com/hmepas/resume/main/scripts/install.sh | RESUME_VERSION=v0.1.0 sh
```

Install somewhere else:

```sh
curl -fsSL https://raw.githubusercontent.com/hmepas/resume/main/scripts/install.sh | INSTALL_DIR="$HOME/bin" sh
```

The installer downloads a prebuilt binary from GitHub Releases and verifies it with `checksums.txt` when `sha256sum` or `shasum` is available.

### From Source

```sh
go install github.com/hmepas/resume/cmd/resume@latest
```

## Usage

Run from a project directory:

```sh
resume
```

By default, `resume` opens the interactive picker when stdin/stdout are terminals. Select a session and press Enter to launch the matching native agent command.

Print the command instead of running it:

```sh
resume --print-command
```

Print a table:

```sh
resume --no-interactive
```

Show every discovered session, not just the current project:

```sh
resume --all
```

Machine-readable output:

```sh
resume --json
```

Print only the session count for the current project (useful for prompts):

```sh
resume --count
```

Include subagent sessions (Codex subagents, pi subagents extension children), hidden by default:

```sh
resume --subagents
```

List the 200 most recent sessions by default. Use `--limit 0` for all sessions or set a different limit:

```sh
resume --limit 20
```

Show version:

```sh
resume --version
```

## Starship Prompt

Show the per-project session count in your prompt with a [custom command](https://starship.rs/config/#custom-commands):

```toml
[custom.resume]
command = "resume --count"
when = '[ "$(resume --count)" != "0" ]'
format = '[ 󰚩 $output](fg:#2aa198)'
```

If your `format` string is customized, add `${custom.resume}` to it.

To avoid running `resume` synchronously on every prompt, cache `resume --count` from a shell `precmd` hook into an env var and render it with the `env_var` module instead:

```toml
[env_var.RESUME_SESSIONS]
format = '[ 󰚩 $env_value](fg:#2aa198)'
```

## Interactive Controls

| Key | Action |
| --- | --- |
| `Enter` | launch selected session |
| `Tab` | cycle through harnesses and all, keeping the search query |
| `p` | show or hide the end of each session’s working directory path (hidden by default) |
| `PgUp` / `PgDn` | move by one screen |
| `/` | search all sessions in the selected harness or project scope, ignoring `--limit` (exact ID first, then ID substring, project path substring, fuzzy title or agent, then file content via `rg`/`ag`/`grep`) |
| `Esc` | stop editing search, then clear search, then quit |
| `Ctrl-C` | quit |
| `Ctrl-N`, `Ctrl-J`, `j` | next session |
| `Ctrl-P`, `Ctrl-K`, `k` | previous session |
| `d`, `Ctrl-D` | archive the selected session if configured, otherwise delete it (`y/N` confirmation). While typing a search, use `Ctrl-D`; `d` types a letter. |
| `s` | show/hide subagent sessions |
| mouse click | select and launch |

Russian keyboard fallback outside search mode:

- `т` / `о` behave like next.
- `з` / `л` behave like previous.
- `ы` behaves like `s`.

## Configuration

To keep a backup when removing sessions with `d` or `Ctrl-D`, put this in `~/.config/resume.toml`:

```toml
archive_dir = "~/.local/share/resume/archive"
```

The path doubles as the switch. Use an absolute path or a path starting with `~/`. The directory is created on first use. Choose persistent storage rather than a cache: these backups may be the only copies left.

With no config, no `archive_dir`, or `archive_dir = ""`, both keys **permanently delete** after confirmation. The picker says `archive` or `delete` before you confirm. Invalid settings prevent the picker from opening. If the backup fails, `resume` leaves the originals in place; it never falls back to deletion.

Each backup is a private directory under `<archive_dir>/<agent>/<UTC timestamp>-<unique suffix>.resume-archive/`:

- `metadata.json` contains the same session fields as `resume --json`, including the original `source_path`, plus `archived_at`.
- `files/` holds the original session file or the agent-specific export. Codex includes related guardian reviews. Antigravity includes subagent artifacts and the matching database rows as JSON.

Choose an archive on the **same filesystem** as your file-backed journals. `resume` links each journal into the private archive before removing its old name, so writes through an already-open file remain in the archive. If hard links are unavailable, it leaves the originals in place. Close active sessions before archiving.

**OpenCode:** archiving is unavailable. Its CLI deletes a whole session tree but cannot restrict deletion to the sessions already exported. With `archive_dir` set, `resume` refuses to remove OpenCode sessions rather than risk losing an unarchived child.

Backups are excluded from discovery, search, and counts. To summarize archived sessions by agent with `jq`:

```sh
jq -r '.agent' ~/.local/share/resume/archive/*/*.resume-archive/metadata.json | sort | uniq -c
```

## Supported Agents

Current adapters:

| Agent | Discovery | Launch |
| --- | --- | --- |
| Antigravity CLI | `~/.gemini/antigravity-cli` | `agy --conversation <id>` |
| Claude Code | `~/.claude/projects`, `~/.claude/sessions` | `claude --resume <id>` |
| Codex | `~/.codex/sessions`, `~/.codex/archived_sessions` | `codex resume <id>` |
| Cursor | workspace storage | `cursor <project>` |
| Gemini CLI | `~/.gemini/tmp` | `gemini` |
| OpenCode | local OpenCode storage | `opencode` |
| Pi | known Pi session locations | `pi --session <id>` |
| Prime Agent | `~/.prime/agent/sessions` or configured `sessionDir` | `prime-agent --resume <id>` |

Adapter quality varies because each agent stores local history differently. Antigravity CLI, Claude Code, Codex, and Prime Agent have the richest session metadata today; Cursor, Gemini, OpenCode, and Pi are progressively improving.

## Privacy

`resume` reads local agent metadata and session files. It does not upload anything or start a background service. Only a confirmed `d` or `Ctrl-D` removes data from agent history. Archives may contain full transcripts and sensitive tool output; keep the directory private.

## Release Artifacts

GitHub Releases should publish:

```text
resume_Darwin_arm64.tar.gz
resume_Darwin_x86_64.tar.gz
resume_Linux_arm64.tar.gz
resume_Linux_x86_64.tar.gz
checksums.txt
```

Build them with:

```sh
VERSION=v0.1.0 scripts/build-release.sh
```

Each tarball contains:

```text
resume
README.md
LICENSE
```

## Homebrew Tap

Recommended tap layout:

```text
homebrew-resume/
  Formula/
    resume.rb
```

Formula skeleton:

```ruby
class Resume < Formula
  desc "Cross-agent AI coding session picker"
  homepage "https://github.com/hmepas/resume"
  version "0.1.0"
  license "MIT"

  on_macos do
    if Hardware::CPU.arm?
      url "https://github.com/hmepas/resume/releases/download/v#{version}/resume_Darwin_arm64.tar.gz"
      sha256 "<darwin-arm64-sha256>"
    else
      url "https://github.com/hmepas/resume/releases/download/v#{version}/resume_Darwin_x86_64.tar.gz"
      sha256 "<darwin-x86_64-sha256>"
    end
  end

  on_linux do
    if Hardware::CPU.arm?
      url "https://github.com/hmepas/resume/releases/download/v#{version}/resume_Linux_arm64.tar.gz"
      sha256 "<linux-arm64-sha256>"
    else
      url "https://github.com/hmepas/resume/releases/download/v#{version}/resume_Linux_x86_64.tar.gz"
      sha256 "<linux-x86_64-sha256>"
    end
  end

  def install
    bin.install "resume"
  end

  test do
    assert_match version.to_s, shell_output("#{bin}/resume --version")
  end
end
```

The same template lives in `packaging/homebrew/resume.rb`; copy it into the tap repo and replace the SHA-256 placeholders from `dist/checksums.txt` for each release.

## Development

Run locally:

```sh
go run ./cmd/resume
```

Run tests:

```sh
go test ./...
```

Build:

```sh
go build -o resume ./cmd/resume
```

If your environment cannot write to the default Go build cache:

```sh
GOCACHE="$PWD/.gocache" go test ./...
GOCACHE="$PWD/.gocache" go build -o resume ./cmd/resume
```

## Adapter Architecture

The core stays agent-agnostic:

```go
type Adapter interface {
    ID() string
    Color() resume.Color // picker color, unique per adapter
    Sessions(ctx resume.Context) ([]resume.Session, error)
    Command(session resume.Session) (resume.Command, error)
}

// Optional: adapters whose sessions can be deleted.
type Deleter interface {
    DeleteScope() string // e.g. "session file", shown in the confirmation prompt
    Delete(session resume.Session) error
}

// Archive must back up the entire deletion scope before removing anything.
type Archiver interface {
    Archive(session resume.Session, dir string) error
}
```

Adapters live under `internal/adapters/<agent>` and normalize each agent's local history into:

```text
agent
id
project
started_at
updated_at
title
source_path
resume_hint
confidence
```

`resume_hint` is not set by adapters; it is derived from `Command`.

Adding a new agent should usually mean:

1. Add `internal/adapters/<agent>`.
2. Implement `ID`, `Color`, `Sessions` and `Command`. For the usual `<agent> <flag> <id>` form, use `common.ResumeCommand`.
3. Implement `resume.Deleter` for deletion and `resume.Archiver` only if you can safely archive the entire scope. Embed `common.FileDeleter` when there is one file per session. Never move a shared database as a session file.
4. Register it in `internal/adapters/builtin.go` and add a row to the contract table in `internal/adapters/builtin_test.go`.
5. Add focused parser tests with local fixtures or synthetic JSON.

No external runtime plugin system exists yet. That is intentional: local agent storage formats are still changing quickly, and built-in adapters are easier to test and ship safely.

## Non-Goals

- Windows support.
- Uploading or syncing session history.
- Replacing native agent CLIs.
- Full transcript search.
- Writing back into agent state.

## Status

Early but usable. The most important work before a polished public release is adding more fixture coverage for real agent storage formats and keeping adapter behavior aligned with the agents' own resume UIs.
