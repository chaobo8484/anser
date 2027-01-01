package main

import (
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

/*
 * P2.5: Run-scoped shared board.
 *
 * Sharing progress, findings, and failed hypotheses directly among workers is
 * more effective than routing all information through the lead. The board is
 * scoped to a single run, survives across attempts (retries / restart
 * recovery), and is persisted to both SQLite and
 * .anser/runs/<id>/board.jsonl; prompts only receive a compact digest of
 * recent posts to avoid context bloat.
 */

const (
	crewBoardMaxPostsPerRun = 200
	crewBoardMaxChars       = 1200
	crewBoardDigestMaxChars = 4000
	crewBoardDigestLimit    = 16
	crewBoardReadLimit      = 40
)

type CrewBoardPost struct {
	ID         string `json:"id"`
	RunID      string `json:"runId,omitempty"`
	NodeID     string `json:"nodeId,omitempty"`
	NodeName   string `json:"nodeName,omitempty"`
	Kind       string `json:"kind"`
	Text       string `json:"text"`
	ToNodeID   string `json:"toNodeId,omitempty"`
	ToNodeName string `json:"toNodeName,omitempty"`
	CreatedAt  int64  `json:"createdAt,omitempty"`
}

func normalizeCrewBoardKind(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "update", "info", "note":
		return "update"
	case "progress", "working":
		return "progress"
	case "finding", "result", "done", "conclusion":
		return "finding"
	case "failed_hypothesis", "failed-hypothesis", "fail", "failed", "failure", "error":
		return "failed_hypothesis"
	case "blocker", "blocked", "block", "stuck":
		return "blocker"
	case "request", "question", "ask", "help":
		return "request"
	default:
		return "update"
	}
}

func crewBoardKindLabel(kind string) string {
	switch normalizeCrewBoardKind(kind) {
	case "progress":
		return "进展"
	case "finding":
		return "发现"
	case "failed_hypothesis":
		return "失败假设"
	case "blocker":
		return "阻塞"
	case "request":
		return "求助"
	default:
		return "更新"
	}
}

func (s *crewStore) AddBoardPost(post CrewBoardPost) error {
	if s == nil || s.db == nil {
		return nil
	}
	if post.CreatedAt == 0 {
		post.CreatedAt = time.Now().UnixMilli()
	}
	if strings.TrimSpace(post.ID) == "" {
		post.ID = crewNewID("b")
	}
	_, err := s.db.Exec(
		`INSERT OR REPLACE INTO crew_board_posts(id,run_id,node_id,node_name,kind,text,to_node_id,to_node_name,created_at)
		 VALUES(?,?,?,?,?,?,?,?,?)`,
		post.ID, post.RunID, post.NodeID, post.NodeName, post.Kind, post.Text,
		post.ToNodeID, post.ToNodeName, post.CreatedAt,
	)
	return err
}

func (s *crewStore) ListBoardPosts(runID string, limit int) ([]CrewBoardPost, error) {
	if s == nil || s.db == nil {
		return nil, nil
	}
	runID = strings.TrimSpace(runID)
	var rows interface {
		Next() bool
		Scan(...any) error
		Err() error
		Close() error
	}
	var err error
	if limit > 0 {
		rows, err = s.db.Query(
			`SELECT id,run_id,node_id,node_name,kind,text,to_node_id,to_node_name,created_at
			 FROM crew_board_posts WHERE run_id=? ORDER BY created_at DESC, id DESC LIMIT ?`, runID, limit)
	} else {
		rows, err = s.db.Query(
			`SELECT id,run_id,node_id,node_name,kind,text,to_node_id,to_node_name,created_at
			 FROM crew_board_posts WHERE run_id=? ORDER BY created_at ASC, id ASC`, runID)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []CrewBoardPost
	for rows.Next() {
		var p CrewBoardPost
		if err := rows.Scan(&p.ID, &p.RunID, &p.NodeID, &p.NodeName, &p.Kind, &p.Text,
			&p.ToNodeID, &p.ToNodeName, &p.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if limit > 0 {
		for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
			out[i], out[j] = out[j], out[i]
		}
	}
	return out, nil
}

func (c *CrewService) crewRunByID(runID string) *crewRun {
	if c == nil {
		return nil
	}
	c.mu.RLock()
	run := c.runs[strings.TrimSpace(runID)]
	c.mu.RUnlock()
	return run
}

func findCrewBoardNode(run *crewRun, ref string) *crewNode {
	ref = strings.TrimSpace(ref)
	if run == nil || ref == "" {
		return nil
	}
	run.mu.RLock()
	lead := run.lead
	nodes := append([]*crewNode(nil), run.nodes...)
	run.mu.RUnlock()
	if lead != nil && (strings.EqualFold(lead.id, ref) || strings.EqualFold(lead.name, ref) ||
		strings.EqualFold(strings.TrimPrefix(lead.id, run.id+"-"), ref)) {
		return lead
	}
	if n := findCrewMemberNode(run, ref); n != nil {
		return n
	}
	for _, n := range nodes {
		if n != nil && strings.EqualFold(n.id, ref) {
			return n
		}
	}
	return nil
}

// loadCrewBoard loads previous board posts from SQLite when a run starts
// (including resume/retry).
func (c *CrewService) loadCrewBoard(run *crewRun) {
	if c == nil || c.store == nil || run == nil || run.boardDisabled {
		return
	}
	posts, err := c.store.ListBoardPosts(run.id, crewBoardMaxPostsPerRun)
	if err != nil || len(posts) == 0 {
		return
	}
	run.boardMu.Lock()
	run.board = posts
	run.boardSeq = int64(len(posts))
	run.boardMu.Unlock()
}

func appendCrewBoardJSONL(run *crewRun, post CrewBoardPost) {
	if run == nil || strings.TrimSpace(run.root) == "" || strings.TrimSpace(run.id) == "" {
		return
	}
	dir := filepath.Join(run.root, ".anser", "runs", run.id)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return
	}
	data, err := json.Marshal(post)
	if err != nil {
		return
	}
	run.logMu.Lock()
	defer run.logMu.Unlock()
	f, err := os.OpenFile(filepath.Join(dir, "board.jsonl"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return
	}
	_, _ = f.Write(append(data, '\n'))
	_ = f.Close()
}

// postCrewBoard publishes a board post (members via MCP or automatic reports;
// the lead may call it directly).
func (c *CrewService) postCrewBoard(run *crewRun, node *crewNode, kind, text, toRef string) (CrewBoardPost, error) {
	if run == nil {
		return CrewBoardPost{}, fmt.Errorf("没有这个运行")
	}
	if run.boardDisabled {
		return CrewBoardPost{}, fmt.Errorf("团队黑板已关闭")
	}
	text = strings.TrimSpace(text)
	if text == "" {
		return CrewBoardPost{}, fmt.Errorf("黑板消息不能为空")
	}
	if len([]rune(text)) > crewBoardMaxChars {
		text = truncateReportRunes(text, crewBoardMaxChars)
	}
	kind = normalizeCrewBoardKind(kind)
	post := CrewBoardPost{
		RunID: run.id,
		Kind:  kind,
		Text:  text,
	}
	if node != nil {
		post.NodeID = node.id
		post.NodeName = node.name
	} else {
		post.NodeName = "系统"
	}
	if strings.TrimSpace(toRef) != "" {
		target := findCrewBoardNode(run, toRef)
		if target == nil {
			return CrewBoardPost{}, fmt.Errorf("没有找到黑板接收成员 %q", toRef)
		}
		post.ToNodeID = target.id
		post.ToNodeName = target.name
	}
	if c.now != nil {
		post.CreatedAt = c.now().UnixMilli()
	} else {
		post.CreatedAt = time.Now().UnixMilli()
	}

	run.boardMu.Lock()
	if len(run.board) >= crewBoardMaxPostsPerRun {
		run.boardMu.Unlock()
		return CrewBoardPost{}, fmt.Errorf("本次运行的黑板消息已达上限（%d 条）", crewBoardMaxPostsPerRun)
	}
	run.boardSeq++
	post.ID = fmt.Sprintf("b-%s-%d", run.id, run.boardSeq)
	run.board = append(run.board, post)
	run.boardMu.Unlock()

	if c.store != nil {
		if err := c.store.AddBoardPost(post); err != nil {
			log.Printf("保存 Crew 黑板消息失败（忽略）: %v", err)
		}
	}
	appendCrewBoardJSONL(run, post)
	c.appendRunEvent(run, CrewEvent{
		Kind:     "board_post",
		Node:     post.NodeID,
		NodeName: post.NodeName,
		Detail:   post.Kind,
		To:       post.ToNodeID,
		Text:     truncateReportRunes(post.Text, 500),
	})
	c.emitUpdate(run.id)
	return post, nil
}

func (c *CrewService) postCrewBoardAuto(run *crewRun, node *crewNode, kind, text string) {
	if c == nil || run == nil || run.boardDisabled {
		return
	}
	if _, err := c.postCrewBoard(run, node, kind, text, ""); err != nil {
		log.Printf("自动发布 Crew 黑板消息失败（忽略）: %v", err)
	}
}

func (c *CrewService) autoPostNodeResult(run *crewRun, node *crewNode, report string, err error) {
	if run == nil || node == nil {
		return
	}
	text := strings.TrimSpace(report)
	if text == "" && err != nil {
		text = err.Error()
	}
	if text == "" {
		return
	}
	kind := "finding"
	if err != nil {
		kind = "blocker"
	}
	c.postCrewBoardAuto(run, node, kind, text)
}

func (c *CrewService) postCrewBoardByNode(runID, nodeID, kind, text, toRef string) (CrewBoardPost, error) {
	run := c.crewRunByID(runID)
	if run == nil {
		return CrewBoardPost{}, fmt.Errorf("没有这个运行: %s", runID)
	}
	node := findCrewBoardNode(run, nodeID)
	if node == nil {
		return CrewBoardPost{}, fmt.Errorf("没有找到节点: %s", nodeID)
	}
	return c.postCrewBoard(run, node, kind, text, toRef)
}

func (c *CrewService) readCrewBoardPosts(runID, kind string, limit int) ([]CrewBoardPost, error) {
	return c.readCrewBoardPostsAfter(runID, kind, "", limit)
}

func (c *CrewService) readCrewBoardPostsAfter(runID, kind, afterID string, limit int) ([]CrewBoardPost, error) {
	run := c.crewRunByID(runID)
	if run == nil {
		return nil, fmt.Errorf("没有这个运行: %s", runID)
	}
	if run.boardDisabled {
		return nil, nil
	}
	run.boardMu.Lock()
	posts := append([]CrewBoardPost(nil), run.board...)
	run.boardMu.Unlock()
	kind = strings.ToLower(strings.TrimSpace(kind))
	minSeq := crewBoardSeqOf(afterID)
	afterIdx := -1
	if afterID != "" && minSeq == 0 {
		for i, p := range posts {
			if p.ID == afterID {
				afterIdx = i
				break
			}
		}
	}
	filtered := make([]CrewBoardPost, 0, len(posts))
	for i, p := range posts {
		if afterID != "" && minSeq > 0 && crewBoardSeqOf(p.ID) <= minSeq {
			continue
		}
		if afterIdx >= 0 && i <= afterIdx {
			continue
		}
		if kind != "" && kind != "*" && kind != "all" &&
			strings.ToLower(p.Kind) != kind && strings.ToLower(normalizeCrewBoardKind(kind)) != strings.ToLower(p.Kind) {
			continue
		}
		filtered = append(filtered, p)
	}
	if limit <= 0 {
		limit = crewBoardReadLimit
	}
	if len(filtered) > limit {
		filtered = filtered[len(filtered)-limit:]
	}
	return filtered, nil
}

func crewBoardSeqOf(id string) int64 {
	id = strings.TrimSpace(id)
	if id == "" {
		return 0
	}
	i := strings.LastIndexByte(id, '-')
	if i < 0 || i+1 >= len(id) {
		return 0
	}
	seq, err := strconv.ParseInt(id[i+1:], 10, 64)
	if err != nil || seq < 0 {
		return 0
	}
	return seq
}

func CrewBoardPostLine(p CrewBoardPost) string {
	text := strings.ReplaceAll(strings.TrimSpace(p.Text), "\n", " ")
	label := crewBoardKindLabel(p.Kind)
	switch normalizeCrewBoardKind(p.Kind) {
	case "blocker", "failed_hypothesis", "request":
		label = "⚠ " + label
	}
	line := fmt.Sprintf("[%s] %s: %s", label, firstNonEmpty(p.NodeName, p.NodeID, "系统"), text)
	if p.ToNodeName != "" || p.ToNodeID != "" {
		line += " → " + firstNonEmpty(p.ToNodeName, p.ToNodeID)
	}
	return truncateReportRunes(line, 600)
}

func formatCrewBoardDigest(posts []CrewBoardPost, limit int) string {
	if len(posts) == 0 {
		return ""
	}
	if limit <= 0 {
		limit = crewBoardDigestLimit
	}
	if len(posts) > limit {
		posts = posts[len(posts)-limit:]
	}
	var lines []string
	total := 0
	for i := len(posts) - 1; i >= 0; i-- {
		line := CrewBoardPostLine(posts[i])
		if total+len([]rune(line))+1 > crewBoardDigestMaxChars && len(lines) > 0 {
			break
		}
		lines = append(lines, line)
		total += len([]rune(line)) + 1
	}
	for i, j := 0, len(lines)-1; i < j; i, j = i+1, j-1 {
		lines[i], lines[j] = lines[j], lines[i]
	}
	return strings.Join(lines, "\n")
}

// crewBoardDigestFor builds a board digest for a node: keeps only recent
// posts and excludes the member's own posts.
func crewBoardDigestFor(run *crewRun, viewerNodeID string, limit int) string {
	if run == nil || run.boardDisabled {
		return ""
	}
	run.boardMu.Lock()
	posts := append([]CrewBoardPost(nil), run.board...)
	run.boardMu.Unlock()
	if len(posts) == 0 {
		return ""
	}
	run.mu.RLock()
	leadID := ""
	if run.lead != nil {
		leadID = run.lead.id
	}
	run.mu.RUnlock()
	isLead := strings.TrimSpace(viewerNodeID) != "" && viewerNodeID == leadID
	filtered := make([]CrewBoardPost, 0, len(posts))
	for _, p := range posts {
		if !isLead && viewerNodeID != "" && p.NodeID == viewerNodeID {
			continue
		}
		filtered = append(filtered, p)
	}
	return formatCrewBoardDigest(filtered, limit)
}

// consumeCrewBoardDigest injects incremental board posts for a member: the
// first injection gets a recent digest, later ones only get new posts.
func consumeCrewBoardDigest(run *crewRun, node *crewNode, limit int) (string, bool) {
	if run == nil || node == nil || run.boardDisabled {
		return "", false
	}
	node.mu.Lock()
	seen := node.boardSeen
	node.mu.Unlock()
	run.boardMu.Lock()
	posts := append([]CrewBoardPost(nil), run.board...)
	run.boardMu.Unlock()
	if len(posts) == 0 {
		return "", false
	}
	latest := crewBoardSeqOf(posts[len(posts)-1].ID)
	if latest == 0 {
		latest = int64(len(posts))
	}
	incremental := seen > 0
	var section string
	if seen == 0 {
		section = crewBoardDigestFor(run, node.id, limit)
	} else {
		filtered := make([]CrewBoardPost, 0, len(posts))
		for _, p := range posts {
			if p.NodeID == node.id {
				continue
			}
			seq := crewBoardSeqOf(p.ID)
			if seq == 0 {
				seq = int64(len(filtered) + 1)
			}
			if seq > seen {
				filtered = append(filtered, p)
			}
		}
		section = formatCrewBoardDigest(filtered, limit)
	}
	node.mu.Lock()
	if latest > node.boardSeen {
		node.boardSeen = latest
	}
	node.mu.Unlock()
	if section == "" {
		incremental = false
	}
	return section, incremental
}
