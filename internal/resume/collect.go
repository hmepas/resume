package resume

import (
	"context"
	"sort"
	"sync"
)

type CollectOptions struct {
	Project Project
	All     bool
}

func Collect(ctx context.Context, adapters []Adapter, opts CollectOptions) ([]Session, []Diagnostic) {
	// Adapters run concurrently; results keep the adapter order for
	// deterministic output.
	found := make([][]Session, len(adapters))
	errs := make([]*Diagnostic, len(adapters))

	var wg sync.WaitGroup
	for i, adapter := range adapters {
		wg.Add(1)
		go func(i int, adapter Adapter) {
			defer wg.Done()
			select {
			case <-ctx.Done():
				errs[i] = &Diagnostic{Agent: adapter.ID(), Error: ctx.Err().Error()}
				return
			default:
			}

			sessions, err := adapter.Sessions(Context{Project: opts.Project, All: opts.All})
			if err != nil {
				errs[i] = &Diagnostic{Agent: adapter.ID(), Error: err.Error()}
				return
			}
			for j := range sessions {
				if command, err := adapter.Command(sessions[j]); err == nil {
					sessions[j].ResumeHint = command.String()
				}
			}
			found[i] = sessions
		}(i, adapter)
	}
	wg.Wait()

	var sessions []Session
	var diagnostics []Diagnostic
	for i := range adapters {
		if errs[i] != nil {
			diagnostics = append(diagnostics, *errs[i])
			continue
		}
		sessions = append(sessions, found[i]...)
	}

	sessions = dedupe(sessions)
	sort.SliceStable(sessions, func(i, j int) bool {
		return sessions[i].UpdatedAt.After(sessions[j].UpdatedAt)
	})
	return sessions, diagnostics
}

// Visible returns a new slice of at most limit sessions (0 means no limit),
// skipping subagent sessions unless subagents is set.
func Visible(sessions []Session, subagents bool, limit int) []Session {
	out := make([]Session, 0, len(sessions))
	for _, session := range sessions {
		if limit > 0 && len(out) == limit {
			break
		}
		if session.Subagent && !subagents {
			continue
		}
		out = append(out, session)
	}
	return out
}

func dedupe(in []Session) []Session {
	seen := make(map[string]bool, len(in))
	out := make([]Session, 0, len(in))
	for _, session := range in {
		key := session.Agent + "\x00" + session.SourcePath
		if session.ID != "" {
			key = session.Agent + "\x00" + session.ID
		}
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, session)
	}
	return out
}
