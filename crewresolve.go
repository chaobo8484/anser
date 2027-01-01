package main

import (
	"context"
	"fmt"
	"strings"
)

// AdapterResolver uses a coding agent to resolve conflicts.
//
// It reuses the existing Adapter but for a different purpose: nodes run "complete a
// task per artifact contract", here it runs "resolve conflicts in this workspace".
// No artifact contract, no Needs/Produces — it only has to modify files.
//
// Why not reuse NodeRunner: that state machine is built around artifact collection
// and verification gates, while the success criteria here are completely different
// (survival check, conflict markers). Forcing it would make both harder to read,
// and the only shared part is "start process, collect event stream", which is
// exactly the Adapter's job.
type AdapterResolver struct {
	Adapter Adapter
	Model   string
	// OnActivity is called when the agent has activity, to push state to the frontend.
	OnActivity func(string)
}

// Resolve runs an agent once in dir and lets it resolve conflicts in conflicts.
func (r *AdapterResolver) Resolve(dir string, conflicts []string, prompt string) (string, error) {
	if r == nil || r.Adapter == nil {
		return "", fmt.Errorf("没有可用的 adapter")
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	events := make(chan Event, 64)
	errCh := make(chan error, 1)
	go func() {
		defer close(events)
		errCh <- r.Adapter.Run(ctx, Spec{
			Prompt:  prompt,
			Workdir: dir,
			Model:   r.Model,
			Title:   "解决合并冲突",
		}, events)
	}()

	// Collect the agent's text output, handed to the user as "how it says it merged".
	var said strings.Builder
	for ev := range events {
		switch ev.Kind {
		case EventText:
			said.WriteString(ev.Text)
			if r.OnActivity != nil {
				if line := firstLine(ev.Text); line != "" {
					r.OnActivity("解冲突: " + line)
				}
			}
		case EventTool:
			if r.OnActivity != nil && ev.Tool != nil {
				r.OnActivity("解冲突: 调用 " + ev.Tool.Name)
			}
		}
	}

	if err := <-errCh; err != nil {
		return "", err
	}
	return strings.TrimSpace(said.String()), nil
}
