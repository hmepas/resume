package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"

	"github.com/hmepas/resume/internal/adapters"
	"github.com/hmepas/resume/internal/adapters/common"
	"github.com/hmepas/resume/internal/launcher"
	"github.com/hmepas/resume/internal/resume"
	"github.com/hmepas/resume/internal/tui"
)

var version = "dev"

func main() {
	var (
		all       bool
		countOnly bool
		jsonOut   bool
		limit     int
		noTUI     bool
		printCmd  bool
		showHelp  bool
		showVer   bool
		subagents bool
	)

	flag.BoolVar(&all, "all", false, "show sessions for all projects")
	flag.BoolVar(&countOnly, "count", false, "print only the number of sessions")
	flag.BoolVar(&jsonOut, "json", false, "print JSON")
	flag.IntVar(&limit, "limit", 200, "maximum sessions to list before search (0 for all)")
	flag.BoolVar(&noTUI, "no-interactive", false, "print table instead of interactive picker")
	flag.BoolVar(&printCmd, "print-command", false, "print selected launch command instead of running it")
	flag.BoolVar(&showHelp, "help", false, "show help")
	flag.BoolVar(&showVer, "version", false, "show version")
	flag.BoolVar(&subagents, "subagents", false, "include subagent sessions (toggle with s in the picker)")
	flag.Parse()

	if showHelp {
		usage()
		return
	}
	if showVer {
		fmt.Println(version)
		return
	}

	project, err := resume.DetectProject(".")
	if err != nil {
		fatal(err)
	}

	interactive := !countOnly && !jsonOut && !noTUI && tui.CanRun(os.Stdin, os.Stdout)
	opts := resume.CollectOptions{
		Project: project,
		All:     all,
	}

	builtin := adapters.Builtin()
	registry := resume.NewRegistry(builtin)
	found, diagnostics := resume.Collect(context.Background(), builtin, opts)
	defer common.FlushCache()
	viewLimit := limit
	if countOnly {
		viewLimit = 0
	}
	sessions := resume.Visible(found, subagents, viewLimit)

	if countOnly {
		fmt.Println(len(sessions))
		return
	}

	if jsonOut {
		out := struct {
			Project     resume.Project      `json:"project"`
			Sessions    []resume.Session    `json:"sessions"`
			Diagnostics []resume.Diagnostic `json:"diagnostics,omitempty"`
		}{Project: project, Sessions: sessions, Diagnostics: diagnostics}
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(out); err != nil {
			fatal(err)
		}
		return
	}

	if interactive && len(found) > 0 {
		cfg, err := loadConfig()
		if err != nil {
			fatal(err)
		}
		go common.FlushCache()
		result, err := tui.Pick(os.Stdin, os.Stdout, found, registry, tui.Options{
			Limit: limit, Subagents: subagents, ArchiveDir: cfg.ArchiveDir,
		})
		if err != nil {
			fatal(err)
		}
		if !result.OK {
			return
		}
		command, err := registry.Command(result.Session)
		if err != nil {
			fatal(err)
		}
		if printCmd {
			fmt.Println(command.ShellString())
			return
		}
		if err := launcher.Run(command); err != nil {
			fatal(err)
		}
		return
	}

	if err := resume.RenderTable(os.Stdout, sessions, diagnostics, resume.RenderOptions{All: all}); err != nil {
		fatal(err)
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, `Usage:
  resume [--all] [--count] [--json] [--limit N] [--no-interactive] [--print-command] [--subagents]

Shows recent AI coding sessions for the current project across supported agents.

Options:`)
	flag.PrintDefaults()
}

func fatal(err error) {
	fmt.Fprintf(os.Stderr, "resume: %v\n", err)
	os.Exit(1)
}
