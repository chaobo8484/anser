package main

import (
	"context"
	"fmt"
	"strings"
)

// AdapterResolver 用 coding agent 来解决冲突。
//
// 它复用已有的 Adapter，但用途不同：节点跑的是「按产物契约完成一个
// 任务」，这里跑的是「在这个工作区里把冲突解开」。没有产物契约、
// 没有 Needs/Produces —— 只要求它改文件。
//
// 为什么不复用 NodeRunner：那个状态机是围绕产物收集和验证闸门建的，
// 而这里的成败判据完全不同（存活检查、冲突标记）。硬套会让两边
// 都变难读，而共用的部分只有「起进程、收事件流」这一层，那正是
// Adapter 的职责。
type AdapterResolver struct {
	Adapter Adapter
	Model   string
	// OnActivity 在 agent 有动作时被调用，用于把状态推给前端。
	OnActivity func(string)
}

// Resolve 在 dir 里跑一次 agent，让它解开 conflicts 的冲突。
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

	// 收集 agent 的文本输出，最后作为「它说怎么合的」交给用户。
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
