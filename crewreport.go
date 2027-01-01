package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

// Long-report compaction.
//
// The lead's context only holds a summary plus the full-text file path;
// the complete report is still kept in the run tree and the right-side
// panel. When details are needed, the lead can open the full-text file with
// its own file-reading tool instead of stuffing every member's long report
// into each turn's prompt.

const (
	crewReportInlineLimit   = 2000
	crewReportHeadlineLimit = 180
	crewReportBulletLimit   = 6
	crewReportBulletChars   = 600
)

// truncateRunes truncates to n runes and appends an ellipsis when exceeded.
func truncateReportRunes(s string, n int) string {
	if n <= 0 || utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return strings.TrimSpace(string(r[:n])) + "…"
}

// reportSummaryBullets picks the most informative lines from a long report:
// headings, list items, and sentences containing keywords such as conclusion,
// verification, failure, or remaining issues. If none are found, it takes the
// lines immediately following the heading.
func reportSummaryBullets(lines []string) string {
	var picked []string
	seen := map[string]bool{}
	add := func(line string) {
		line = strings.TrimSpace(line)
		if line == "" || seen[line] {
			return
		}
		seen[line] = true
		if len(picked) < crewReportBulletLimit {
			picked = append(picked, truncateReportRunes(line, 160))
		}
	}
	for _, raw := range lines {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "#") ||
			strings.HasPrefix(line, "-") || strings.HasPrefix(line, "*") ||
			strings.HasPrefix(line, "•") ||
			(len(line) > 1 && line[0] >= '0' && line[0] <= '9' && strings.Contains(line[:minInt(3, len(line))], ".")) {
			add(line)
			continue
		}
		for _, kw := range []string{"结论", "总结", "完成", "修改", "变更", "验证", "测试", "失败", "遗留", "待处理", "风险", "注意"} {
			if strings.Contains(line, kw) {
				add(line)
				break
			}
		}
	}
	if len(picked) == 0 {
		for _, raw := range lines {
			if line := strings.TrimSpace(raw); line != "" {
				add(line)
			}
		}
	}
	if len(picked) == 0 {
		return ""
	}
	out := strings.Join(picked, "\n")
	return truncateReportRunes(out, crewReportBulletChars)
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

// compactCrewReportForLead builds a report summary for the lead; short reports are returned as-is.
func compactCrewReportForLead(report, relPath string) string {
	report = strings.TrimSpace(report)
	if report == "" {
		return ""
	}
	if utf8.RuneCountInString(report) <= crewReportInlineLimit {
		return report
	}
	lines := strings.Split(strings.ReplaceAll(report, "\r\n", "\n"), "\n")
	headline := ""
	rest := lines
	for i, line := range lines {
		if strings.TrimSpace(line) != "" {
			headline = strings.TrimSpace(line)
			rest = lines[i+1:]
			break
		}
	}
	if headline == "" {
		headline = report
	}
	headline = truncateReportRunes(strings.TrimLeft(headline, "# "), crewReportHeadlineLimit)
	var b strings.Builder
	b.WriteString("摘要：")
	b.WriteString(headline)
	if bullets := reportSummaryBullets(rest); bullets != "" {
		b.WriteString("\n")
		b.WriteString(bullets)
	}
	total := utf8.RuneCountInString(report)
	if relPath != "" {
		b.WriteString(fmt.Sprintf("\n（完整回报共 %d 字，已保存到 %s；需要细节时请读取该文件）", total, relPath))
	} else {
		b.WriteString(fmt.Sprintf("\n（完整回报共 %d 字，已截断）", total))
	}
	return b.String()
}

// saveCrewReport writes the full report into the run directory and returns its path relative to the project root.
func (c *CrewService) saveCrewReport(run *crewRun, node *crewNode, report string) string {
	if run == nil || node == nil || strings.TrimSpace(report) == "" {
		return ""
	}
	run.mu.Lock()
	run.reportSeq++
	seq := run.reportSeq
	root := run.root
	runID := run.id
	run.mu.Unlock()

	dir := filepath.Join(root, ".anser", "runs", runID, "reports")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return ""
	}
	name := sanitizeReportFileName(node.id)
	if name == "" {
		name = "member"
	}
	file := filepath.Join(dir, fmt.Sprintf("%02d-%s.md", seq, name))
	if err := os.WriteFile(file, []byte(report), 0o644); err != nil {
		return ""
	}
	rel, err := filepath.Rel(root, file)
	if err != nil {
		return ""
	}
	relSlash := filepath.ToSlash(rel)
	c.appendRunEvent(run, CrewEvent{
		Kind:     "report_saved",
		Node:     node.id,
		NodeName: node.name,
		Detail:   relSlash,
		Text:     truncateReportRunes(report, 1000),
	})
	c.addCrewReport(run, "progress", node, crewStoreSummary(report), report, relSlash)
	return relSlash
}

func sanitizeReportFileName(s string) string {
	var b strings.Builder
	for _, r := range strings.TrimSpace(s) {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
			b.WriteRune(r)
		case r == '-' || r == '_':
			b.WriteRune(r)
		default:
			b.WriteByte('-')
		}
	}
	return strings.Trim(b.String(), "-")
}
