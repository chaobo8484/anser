package main

import (
	"fmt"
	"strings"
)

/*
 * Dynamic Workflow mode (P2.7).
 *
 * For explicit, repeatable tasks, the lead no longer decides the next step freely on every turn.
 * Instead, the caller provides a deterministic step graph supporting dependsOn parallel fan-out,
 * artifact handoff, verification gates, automatic retry on failure, and per-step agent/model
 * selection (an empty Agent falls back to the default OpenCode adapter).
 * Execution reuses the existing sequential task-graph executor, P1 Ticket/Assignment persistence,
 * and run recovery.
 */

type CrewWorkflowStep struct {
	ID        string   `json:"id,omitempty"`
	Name      string   `json:"name,omitempty"`
	Role      string   `json:"role,omitempty"`
	Agent     string   `json:"agent,omitempty"`
	Model     string   `json:"model,omitempty"`
	Prompt    string   `json:"prompt"`
	Produces  []string `json:"produces,omitempty"`
	Notes     []string `json:"notes,omitempty"`
	Needs     []string `json:"needs,omitempty"`
	Writes    []string `json:"writes,omitempty"`
	DependsOn []string `json:"dependsOn,omitempty"`
	NoVerify  bool     `json:"noVerify,omitempty"`
	Verify    []string `json:"verify,omitempty"`
	// Retries is the number of retries after failure (0 means no retry, capped at 5).
	Retries int `json:"retries,omitempty"`
}

type CrewWorkflow struct {
	Name        string             `json:"name,omitempty"`
	Goal        string             `json:"goal"`
	Dir         string             `json:"dir,omitempty"`
	MaxParallel int                `json:"maxParallel,omitempty"`
	Steps       []CrewWorkflowStep `json:"steps"`
}

// StartCrewWorkflow starts a run in deterministic workflow mode.
func (c *CrewService) StartCrewWorkflow(workflow CrewWorkflow) (string, error) {
	goal := strings.TrimSpace(workflow.Goal)
	if goal == "" {
		return "", fmt.Errorf("workflow 缺少 goal")
	}
	if len(workflow.Steps) == 0 {
		return "", fmt.Errorf("workflow 没有步骤")
	}
	if dir := strings.TrimSpace(workflow.Dir); dir != "" {
		if err := c.SetWorkDir(dir); err != nil {
			return "", err
		}
	}

	names := make([]string, len(workflow.Steps))
	idToName := map[string]string{}
	seen := map[string]bool{}
	for i, step := range workflow.Steps {
		name := strings.TrimSpace(step.Name)
		if name == "" {
			name = strings.TrimSpace(step.ID)
		}
		if name == "" {
			name = fmt.Sprintf("步骤 %d", i+1)
		}
		if seen[name] {
			name = fmt.Sprintf("%s (%d)", name, i+1)
		}
		seen[name] = true
		names[i] = name
		if id := strings.TrimSpace(step.ID); id != "" {
			idToName[id] = name
		}
		idToName[name] = name
	}

	req := StartRequest{
		Goal:        goal,
		MaxParallel: workflow.MaxParallel,
	}
	if req.MaxParallel <= 0 {
		req.MaxParallel = 4
	}
	for i, step := range workflow.Steps {
		role := normalizeRole(step.Role)
		prompt := strings.TrimSpace(step.Prompt)
		if prompt == "" {
			prompt = strings.TrimSpace(step.Name)
		}
		if prompt == "" {
			prompt = goal
		}
		deps := make([]string, 0, len(step.DependsOn))
		for _, dep := range step.DependsOn {
			dep = strings.TrimSpace(dep)
			if dep == "" {
				continue
			}
			if mapped, ok := idToName[dep]; ok {
				dep = mapped
			}
			deps = append(deps, dep)
		}
		retries := step.Retries
		if retries < 0 {
			retries = 0
		}
		if retries > 5 {
			retries = 5
		}
		req.Tasks = append(req.Tasks, StartTask{
			Name:      names[i],
			Role:      role,
			Agent:     strings.TrimSpace(step.Agent),
			Model:     strings.TrimSpace(step.Model),
			Prompt:    prompt,
			Produces:  append([]string(nil), step.Produces...),
			Notes:     append([]string(nil), step.Notes...),
			Needs:     append([]string(nil), step.Needs...),
			Writes:    append([]string(nil), step.Writes...),
			DependsOn: deps,
			NoVerify:  step.NoVerify,
			Verify:    Verify{Commands: append([]string(nil), step.Verify...)},
			Retries:   retries,
		})
	}
	return c.Start(req)
}
