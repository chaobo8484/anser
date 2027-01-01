package main

import (
	"context"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"
)

// Direct asks between members (lightweight P1 implementation).
//
// Each Crew session's ACP session/new mounts a local HTTP MCP service
// (/crew-mcp/<run-id>/<node-id>) exposing the ask_agent tool to the agent:
// members can ask another member a question while working and wait for the answer.
//
// To keep the implementation lightweight and controllable:
//   - At most 6 questions per run;
//   - Questions max 2000 characters; answers over 4000 characters are truncated;
//   - The answering party replies in a separate one-shot ACP session without ask_agent,
//     and the prompt requires answering only, without modifying files or running state-changing commands;
//   - Questions/answers are logged to the event log and the handoff timeline on the right for observing collaboration.

const (
	crewAskMaxPerRun = 6
	crewAskMaxChars  = 2000
	crewAskMaxReply  = 4000
	crewAskTimeout   = 2 * time.Minute
)

func findCrewMemberNode(run *crewRun, ref string) *crewNode {
	ref = strings.TrimSpace(ref)
	if ref == "" || run == nil {
		return nil
	}
	run.mu.RLock()
	nodes := append([]*crewNode(nil), run.nodes...)
	runID := run.id
	run.mu.RUnlock()
	for _, n := range nodes {
		if strings.EqualFold(n.id, ref) || strings.EqualFold(n.name, ref) {
			return n
		}
		if strings.EqualFold(strings.TrimPrefix(n.id, runID+"-"), ref) {
			return n
		}
	}
	return nil
}

func crewMemberNames(run *crewRun) string {
	if run == nil {
		return ""
	}
	run.mu.RLock()
	nodes := append([]*crewNode(nil), run.nodes...)
	runID := run.id
	run.mu.RUnlock()
	names := make([]string, 0, len(nodes))
	for _, n := range nodes {
		names = append(names, fmt.Sprintf("%s(%s)", n.name, strings.TrimPrefix(n.id, runID+"-")))
	}
	return strings.Join(names, "、")
}

// askCrewPeer lets member fromNodeID ask member toRef a question and waits for the answer.
func (c *CrewService) askCrewPeer(ctx context.Context, runID, fromNodeID, toRef, question string) (string, error) {
	runID = strings.TrimSpace(runID)
	fromNodeID = strings.TrimSpace(fromNodeID)
	toRef = strings.TrimSpace(toRef)
	question = strings.TrimSpace(question)
	if strings.TrimSpace(toRef) == "" {
		return "", fmt.Errorf("缺少提问对象 to")
	}
	if question == "" {
		return "", fmt.Errorf("问题不能为空")
	}
	if utf8.RuneCountInString(question) > crewAskMaxChars {
		question = truncateReportRunes(question, crewAskMaxChars)
	}

	c.mu.RLock()
	run := c.runs[runID]
	c.mu.RUnlock()
	if run == nil {
		return "", fmt.Errorf("没有这个运行: %s", runID)
	}
	target := findCrewMemberNode(run, toRef)
	if target == nil {
		return "", fmt.Errorf("没有找到成员 %q；可用成员：%s", toRef, crewMemberNames(run))
	}
	if target.id == fromNodeID {
		return "", fmt.Errorf("不能向自己提问")
	}

	run.mu.RLock()
	goal := run.goal
	root := run.root
	lead := run.lead
	nodes := append([]*crewNode(nil), run.nodes...)
	run.mu.RUnlock()
	fromName := fromNodeID
	if lead != nil && lead.id == fromNodeID {
		fromName = lead.name
	} else {
		for _, n := range nodes {
			if n.id == fromNodeID {
				fromName = n.name
				break
			}
		}
	}

	run.askMu.Lock()
	if run.askCount >= crewAskMaxPerRun {
		run.askMu.Unlock()
		return "", fmt.Errorf("本次运行提问次数已达上限（%d 次）", crewAskMaxPerRun)
	}
	run.askCount++
	run.askMu.Unlock()

	target.mu.Lock()
	targetName := target.name
	targetRole := normalizeRole(target.role)
	agent := strings.TrimSpace(target.agent)
	if agent == "" {
		agent = defaultAgentID
	}
	model := strings.TrimSpace(target.model)
	if target.state.Model != "" {
		model = strings.TrimSpace(target.state.Model)
	}
	workdir := strings.TrimSpace(target.lastWorkdir)
	target.mu.Unlock()
	if workdir == "" {
		workdir = root
	}

	c.appendRunEvent(run, CrewEvent{
		Kind: "peer_ask",
		From: fromNodeID,
		To:   target.id,
		Text: question,
	})
	c.emitCrewHandoff(run, fromNodeID, target.id, "提问："+truncateReportRunes(question, 80))
	fromNode := findCrewBoardNode(run, fromNodeID)
	if fromNode != nil {
		_, _ = c.postCrewBoard(run, fromNode, "request", "向 "+target.name+" 提问："+question, target.id)
	}

	prompt := fmt.Sprintf(
		"你是 Crew 成员「%s」，角色：%s。\n\n"+
			"另一位成员「%s」在协作中向你提出了一个问题。这只是一次问答：请直接、简洁地回答，不要修改文件，不要运行会改变状态的命令，也不要向用户提问。\n\n"+
			"## 团队目标（仅作背景）\n\n%s\n\n"+
			"## 问题\n\n%s\n",
		targetName, targetRole, fromName, goal, question,
	)
	if board := crewBoardDigestFor(run, target.id, 10); board != "" {
		prompt += "\n## 团队黑板（当前进展与失败假设，供参考）\n\n" + board + "\n"
	}

	askCtx, cancel := context.WithTimeout(ctx, crewAskTimeout)
	defer cancel()
	cap := &capturingAdapter{inner: c.crewAdapter()}
	events := make(chan Event, 64)
	errCh := make(chan error, 1)
	go func() {
		defer close(events)
		errCh <- cap.Run(askCtx, Spec{
			Agent:   agent,
			Model:   model,
			Prompt:  prompt,
			Workdir: workdir,
			Title:   "Crew ask · " + targetName,
		}, events)
	}()
	for range events {
	}
	err := <-errCh
	if err != nil {
		c.appendRunEvent(run, CrewEvent{
			Kind:  "peer_ask_failed",
			From:  fromNodeID,
			To:    target.id,
			Error: err.Error(),
		})
		return "", fmt.Errorf("%s 没能回答问题：%w", targetName, err)
	}
	answer := strings.TrimSpace(cap.Text())
	if answer == "" {
		answer = "（对方没有返回内容）"
	}
	if utf8.RuneCountInString(answer) > crewAskMaxReply {
		answer = truncateReportRunes(answer, crewAskMaxReply) + "\n（回答过长，已截断）"
	}

	c.appendRunEvent(run, CrewEvent{
		Kind: "peer_answer",
		From: target.id,
		To:   fromNodeID,
		Text: truncateReportRunes(answer, 1000),
	})
	c.emitCrewHandoff(run, target.id, fromNodeID, "回答")
	c.postCrewBoardAuto(run, target, "finding", fmt.Sprintf("回答 %s 的提问：%s", fromName, answer))
	return answer, nil
}
