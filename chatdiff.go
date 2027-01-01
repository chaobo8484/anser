package main

import (
	"encoding/json"
	"strings"
)

// Code change line statistics.
//
// Each assistant answer in the chat page shows "+added / -removed lines" at the
// bottom. The data comes from two sources:
//   - diff content / rawOutput.metadata.files in ACP tool-call updates (with
//     exact additions / deletions);
//   - old/new text in tool inputs from historical sessions (OpenCode SQLite /
//     Claude JSONL).
//
// Both are normalized to added / removed line counts when possible. When no
// data is available it returns ok=false and the UI hides this statistic rather
// than fabricating numbers.

// splitDiffLines splits text into lines, ignoring the trailing empty line caused
// by a final newline.
func splitDiffLines(text string) []string {
	if text == "" {
		return nil
	}
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")
	text = strings.TrimSuffix(text, "\n")
	if text == "" {
		return []string{""}
	}
	return strings.Split(text, "\n")
}

// lineDiffStats computes added / removed line counts from oldText -> newText
// using LCS. For very large texts it falls back to the net line-count
// difference to avoid O(n*m) slowing down history loading.
func lineDiffStats(oldText, newText string) (added, removed int) {
	if oldText == newText {
		return 0, 0
	}
	a := splitDiffLines(oldText)
	b := splitDiffLines(newText)

	// Trim the common prefix and suffix first; typical small edits shrink to a
	// few lines quickly.
	prefix := 0
	for prefix < len(a) && prefix < len(b) && a[prefix] == b[prefix] {
		prefix++
	}
	suffix := 0
	for suffix < len(a)-prefix && suffix < len(b)-prefix &&
		a[len(a)-1-suffix] == b[len(b)-1-suffix] {
		suffix++
	}
	a = a[prefix : len(a)-suffix]
	b = b[prefix : len(b)-suffix]

	if len(a) == 0 && len(b) == 0 {
		return 0, 0
	}
	if len(a) == 0 {
		return len(b), 0
	}
	if len(b) == 0 {
		return 0, len(a)
	}
	if len(a)*len(b) > 4_000_000 {
		if len(b) >= len(a) {
			return len(b) - len(a), 0
		}
		return 0, len(a) - len(b)
	}

	dp := make([]int, len(b)+1)
	for i := 1; i <= len(a); i++ {
		prev := 0
		for j := 1; j <= len(b); j++ {
			cur := dp[j]
			if a[i-1] == b[j-1] {
				dp[j] = prev + 1
			} else if dp[j-1] > dp[j] {
				dp[j] = dp[j-1]
			}
			prev = cur
		}
	}
	lcs := dp[len(b)]
	return len(b) - lcs, len(a) - lcs
}

// parsePatchStats counts +/- lines in unified diff / apply_patch text.
func parsePatchStats(patch string) (added, removed int, ok bool) {
	if strings.TrimSpace(patch) == "" {
		return 0, 0, false
	}
	for _, line := range splitDiffLines(patch) {
		switch {
		case strings.HasPrefix(line, "+++"), strings.HasPrefix(line, "---"):
			continue
		case strings.HasPrefix(line, "+"):
			added++
			ok = true
		case strings.HasPrefix(line, "-"):
			removed++
			ok = true
		}
	}
	return added, removed, ok
}

type diffStatsFile struct {
	File      string `json:"file"`
	Path      string `json:"path"`
	Additions *int   `json:"additions"`
	Deletions *int   `json:"deletions"`
	Patch     string `json:"patch"`
}

type diffStatsBlock struct {
	Files     []diffStatsFile `json:"files"`
	Metadata  *diffStatsBlock `json:"metadata"`
	Additions *int            `json:"additions"`
	Deletions *int            `json:"deletions"`
	Ok        bool
}

func (b *diffStatsBlock) collect() {
	if b == nil {
		return
	}
	if b.Additions != nil || b.Deletions != nil {
		if b.Additions != nil {
			b.Ok = true
		}
		if b.Deletions != nil {
			b.Ok = true
		}
	}
	for _, file := range b.Files {
		if file.Additions != nil || file.Deletions != nil {
			b.Ok = true
			continue
		}
		if strings.TrimSpace(file.Patch) != "" {
			if _, _, ok := parsePatchStats(file.Patch); ok {
				b.Ok = true
			}
		}
	}
	if b.Metadata != nil {
		b.Metadata.collect()
		if b.Metadata.Ok {
			b.Ok = true
		}
	}
}

func (b *diffStatsBlock) sum() (added, removed int) {
	if b == nil {
		return 0, 0
	}
	if b.Additions != nil {
		added += *b.Additions
	}
	if b.Deletions != nil {
		removed += *b.Deletions
	}
	for _, file := range b.Files {
		if file.Additions != nil {
			added += *file.Additions
		}
		if file.Deletions != nil {
			removed += *file.Deletions
		}
		if file.Additions == nil && file.Deletions == nil && strings.TrimSpace(file.Patch) != "" {
			a, r, _ := parsePatchStats(file.Patch)
			added += a
			removed += r
		}
	}
	if b.Metadata != nil {
		a, r := b.Metadata.sum()
		added += a
		removed += r
	}
	return added, removed
}

// diffStatsFromMetadata parses OpenCode's additions/deletions metadata.
// Supports two locations: state.metadata.files and the tool_call_update
// rawOutput.metadata.files.
func diffStatsFromMetadata(raw json.RawMessage) (added, removed int, ok bool) {
	if len(strings.TrimSpace(string(raw))) == 0 {
		return 0, 0, false
	}
	var block diffStatsBlock
	if err := json.Unmarshal(raw, &block); err != nil {
		return 0, 0, false
	}
	block.collect()
	if !block.Ok {
		return 0, 0, false
	}
	added, removed = block.sum()
	return added, removed, true
}

func diffInputString(input map[string]any, keys ...string) (string, bool) {
	for _, key := range keys {
		if value, ok := input[key]; ok {
			if text, ok := value.(string); ok {
				return text, true
			}
		}
	}
	return "", false
}

func diffStatsFromEditInput(input map[string]any) (added, removed int, ok bool) {
	oldText, hasOld := diffInputString(input, "oldString", "old_string", "oldText", "old_text", "oldStr", "old_str")
	newText, hasNew := diffInputString(input, "newString", "new_string", "newText", "new_text", "newStr", "new_str")
	if hasOld && hasNew {
		a, r := lineDiffStats(oldText, newText)
		return a, r, true
	}
	if edits, ok := input["edits"].([]any); ok && len(edits) > 0 {
		totalAdded, totalRemoved := 0, 0
		found := false
		for _, raw := range edits {
			edit, ok := raw.(map[string]any)
			if !ok {
				continue
			}
			o, hasO := diffInputString(edit, "oldString", "old_string", "oldText", "old_text", "oldStr", "old_str")
			n, hasN := diffInputString(edit, "newString", "new_string", "newText", "new_text", "newStr", "new_str")
			if !hasO || !hasN {
				continue
			}
			a, r := lineDiffStats(o, n)
			totalAdded += a
			totalRemoved += r
			found = true
		}
		if found {
			return totalAdded, totalRemoved, true
		}
	}
	return 0, 0, false
}

// diffStatsFromToolInputMap infers changed line counts from tool inputs.
//
// The parameter formats of common file-writing tools such as
// Edit/Write/MultiEdit/apply_patch differ slightly between agents; this accepts
// the common field names and returns ok=false when no data can be derived.
func diffStatsFromToolInputMap(name string, input map[string]any) (added, removed int, ok bool) {
	if len(input) == 0 {
		return 0, 0, false
	}
	lowName := strings.ToLower(strings.TrimSpace(name))

	if a, r, ok := diffStatsFromEditInput(input); ok {
		return a, r, true
	}

	patchLike := strings.Contains(lowName, "patch") ||
		strings.Contains(lowName, "apply")
	if !patchLike {
		for _, key := range []string{"patch", "diff", "input"} {
			if text, ok := input[key].(string); ok {
				trimmed := strings.TrimSpace(text)
				if strings.HasPrefix(trimmed, "---") ||
					strings.Contains(trimmed, "@@") ||
					strings.Contains(trimmed, "*** Begin Patch") {
					patchLike = true
					break
				}
			}
		}
	}
	if patchLike {
		for _, key := range []string{"patch", "diff", "input"} {
			if text, ok := input[key].(string); ok {
				if a, r, ok := parsePatchStats(text); ok {
					return a, r, true
				}
			}
		}
	}

	if strings.Contains(lowName, "write") || strings.Contains(lowName, "create") {
		for _, key := range []string{"content", "fileContent", "file_content", "fileText", "file_text", "text"} {
			if text, ok := input[key].(string); ok && text != "" {
				return len(splitDiffLines(text)), 0, true
			}
		}
	}
	return 0, 0, false
}

func diffStatsFromToolInput(name string, raw json.RawMessage) (added, removed int, ok bool) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return 0, 0, false
	}
	// Some tools (especially apply_patch) pass the entire patch directly as a
	// JSON string.
	if strings.HasPrefix(trimmed, "\"") {
		var text string
		if err := json.Unmarshal(raw, &text); err == nil {
			if a, r, ok := parsePatchStats(text); ok {
				return a, r, true
			}
		}
		return 0, 0, false
	}
	var input map[string]any
	if err := json.Unmarshal(raw, &input); err != nil {
		if strings.Contains(strings.ToLower(name), "patch") {
			if a, r, ok := parsePatchStats(trimmed); ok {
				return a, r, true
			}
		}
		return 0, 0, false
	}
	return diffStatsFromToolInputMap(name, input)
}

func diffStatsFromContentItems(items []acpToolContent) (added, removed int, ok bool) {
	for _, item := range items {
		if item.OldText == "" && item.NewText == "" {
			continue
		}
		a, r := lineDiffStats(item.OldText, item.NewText)
		added += a
		removed += r
		ok = true
	}
	return added, removed, ok
}

// diffStatsFromACPUpdate gets changed line counts from a tool update in order
// of reliability: rawOutput.metadata.files is the most accurate, then diff
// content items, and finally inference from the input.
func diffStatsFromACPUpdate(u acpUpdate) (added, removed int, ok bool) {
	if a, r, ok := diffStatsFromMetadata(u.RawOutput); ok {
		return a, r, true
	}
	if a, r, ok := diffStatsFromContentItems(u.Content.Items); ok {
		return a, r, true
	}
	return diffStatsFromToolInput(acpToolName(u), u.RawInput)
}

/* ------------------------------------------------------------------ */
/* Diff lines for the CodeDiff tool-timeline card                      */
/* ------------------------------------------------------------------ */

const maxToolDiffLines = 160

type ToolDiffLine struct {
	Kind string `json:"kind"` // context | added | removed
	Text string `json:"text"`
}

type ToolDiff struct {
	File      string         `json:"file,omitempty"`
	Additions int            `json:"additions"`
	Deletions int            `json:"deletions"`
	Lines     []ToolDiffLine `json:"lines"`
}

func diffContextLines() int { return 2 }

// buildToolDiff generates a line-level diff from oldText -> newText (with a
// small amount of context).
func buildToolDiff(oldText, newText, file string) *ToolDiff {
	if oldText == newText {
		return nil
	}
	a := splitDiffLines(oldText)
	b := splitDiffLines(newText)
	if len(a) == 0 && len(b) == 0 {
		return nil
	}
	prefix := 0
	for prefix < len(a) && prefix < len(b) && a[prefix] == b[prefix] {
		prefix++
	}
	suffix := 0
	for suffix < len(a)-prefix && suffix < len(b)-prefix &&
		a[len(a)-1-suffix] == b[len(b)-1-suffix] {
		suffix++
	}
	midA := a[prefix : len(a)-suffix]
	midB := b[prefix : len(b)-suffix]
	ctxN := diffContextLines()

	lines := make([]ToolDiffLine, 0, len(midA)+len(midB)+ctxN*2)
	startCtx := prefix - ctxN
	if startCtx < 0 {
		startCtx = 0
	}
	for i := startCtx; i < prefix; i++ {
		lines = append(lines, ToolDiffLine{Kind: "context", Text: a[i]})
	}

	if len(midA) == 0 && len(midB) == 0 {
		return nil
	}
	if len(midA)*len(midB) > 4_000_000 || len(midA)+len(midB) > 2000 {
		for _, line := range midA {
			lines = append(lines, ToolDiffLine{Kind: "removed", Text: line})
		}
		for _, line := range midB {
			lines = append(lines, ToolDiffLine{Kind: "added", Text: line})
		}
	} else if len(midA) == 0 {
		for _, line := range midB {
			lines = append(lines, ToolDiffLine{Kind: "added", Text: line})
		}
	} else if len(midB) == 0 {
		for _, line := range midA {
			lines = append(lines, ToolDiffLine{Kind: "removed", Text: line})
		}
	} else {
		rows := len(midA) + 1
		cols := len(midB) + 1
		dp := make([]int, rows*cols)
		at := func(i, j int) int { return i*cols + j }
		for i := 1; i <= len(midA); i++ {
			for j := 1; j <= len(midB); j++ {
				if midA[i-1] == midB[j-1] {
					dp[at(i, j)] = dp[at(i-1, j-1)] + 1
				} else if dp[at(i-1, j)] >= dp[at(i, j-1)] {
					dp[at(i, j)] = dp[at(i-1, j)]
				} else {
					dp[at(i, j)] = dp[at(i, j-1)]
				}
			}
		}
		rev := make([]ToolDiffLine, 0, len(midA)+len(midB))
		i, j := len(midA), len(midB)
		for i > 0 || j > 0 {
			switch {
			case i > 0 && j > 0 && midA[i-1] == midB[j-1]:
				rev = append(rev, ToolDiffLine{Kind: "context", Text: midA[i-1]})
				i--
				j--
			case j > 0 && (i == 0 || dp[at(i, j-1)] >= dp[at(i-1, j)]):
				rev = append(rev, ToolDiffLine{Kind: "added", Text: midB[j-1]})
				j--
			default:
				rev = append(rev, ToolDiffLine{Kind: "removed", Text: midA[i-1]})
				i--
			}
		}
		for k := len(rev) - 1; k >= 0; k-- {
			lines = append(lines, rev[k])
		}
	}
	endCtx := suffix
	if endCtx > ctxN {
		endCtx = ctxN
	}
	for i := len(b) - suffix; i < len(b)-suffix+endCtx; i++ {
		if i >= 0 && i < len(b) {
			lines = append(lines, ToolDiffLine{Kind: "context", Text: b[i]})
		}
	}

	additions, deletions := 0, 0
	for _, line := range lines {
		switch line.Kind {
		case "added":
			additions++
		case "removed":
			deletions++
		}
	}
	if additions == 0 && deletions == 0 {
		return nil
	}
	if len(lines) > maxToolDiffLines {
		lines = lines[:maxToolDiffLines]
	}
	return &ToolDiff{
		File:      strings.TrimSpace(file),
		Additions: additions,
		Deletions: deletions,
		Lines:     lines,
	}
}

func cleanDiffFilePath(path string) string {
	path = strings.TrimSpace(path)
	if i := strings.IndexByte(path, '\t'); i >= 0 {
		path = strings.TrimSpace(path[:i])
	}
	for _, prefix := range []string{"a/", "b/"} {
		if strings.HasPrefix(path, prefix) {
			path = path[len(prefix):]
			break
		}
	}
	return path
}

func diffFromPatch(patch, file string) *ToolDiff {
	patch = strings.ReplaceAll(patch, "\r\n", "\n")
	if strings.TrimSpace(patch) == "" {
		return nil
	}
	var lines []ToolDiffLine
	for _, raw := range strings.Split(patch, "\n") {
		if raw == "" {
			continue
		}
		switch {
		case strings.HasPrefix(raw, "+++ "):
			if strings.TrimSpace(file) == "" {
				file = cleanDiffFilePath(strings.TrimPrefix(raw, "+++ "))
			}
		case strings.HasPrefix(raw, "--- "),
			strings.HasPrefix(raw, "diff "),
			strings.HasPrefix(raw, "index "),
			strings.HasPrefix(raw, "@@"),
			strings.HasPrefix(raw, "\\"):
			continue
		case strings.HasPrefix(raw, "+"):
			lines = append(lines, ToolDiffLine{Kind: "added", Text: raw[1:]})
		case strings.HasPrefix(raw, "-"):
			lines = append(lines, ToolDiffLine{Kind: "removed", Text: raw[1:]})
		case strings.HasPrefix(raw, " "):
			lines = append(lines, ToolDiffLine{Kind: "context", Text: raw[1:]})
		}
	}
	additions, deletions := 0, 0
	for _, line := range lines {
		switch line.Kind {
		case "added":
			additions++
		case "removed":
			deletions++
		}
	}
	if additions == 0 && deletions == 0 {
		return nil
	}
	if len(lines) > maxToolDiffLines {
		lines = lines[:maxToolDiffLines]
	}
	return &ToolDiff{
		File:      strings.TrimSpace(file),
		Additions: additions,
		Deletions: deletions,
		Lines:     lines,
	}
}

func toolDiffFromInputMap(name string, input map[string]any) *ToolDiff {
	if len(input) == 0 {
		return nil
	}
	lowName := strings.ToLower(strings.TrimSpace(name))
	file, _ := diffInputString(input, "path", "filePath", "file_path", "filepath", "file", "target")
	oldText, hasOld := diffInputString(input, "oldString", "old_string", "oldText", "old_text", "oldStr", "old_str")
	newText, hasNew := diffInputString(input, "newString", "new_string", "newText", "new_text", "newStr", "new_str")
	if hasOld && hasNew {
		return buildToolDiff(oldText, newText, file)
	}
	if edits, ok := input["edits"].([]any); ok && len(edits) > 0 {
		out := &ToolDiff{File: strings.TrimSpace(file)}
		for _, raw := range edits {
			edit, ok := raw.(map[string]any)
			if !ok {
				continue
			}
			oldText, hasOld := diffInputString(edit, "oldString", "old_string", "oldText", "old_text", "oldStr", "old_str")
			newText, hasNew := diffInputString(edit, "newString", "new_string", "newText", "new_text", "newStr", "new_str")
			if !hasOld || !hasNew {
				continue
			}
			if d := buildToolDiff(oldText, newText, file); d != nil {
				out.Additions += d.Additions
				out.Deletions += d.Deletions
				out.Lines = append(out.Lines, d.Lines...)
			}
		}
		if len(out.Lines) > 0 {
			if len(out.Lines) > maxToolDiffLines {
				out.Lines = out.Lines[:maxToolDiffLines]
			}
			return out
		}
	}

	patchLike := strings.Contains(lowName, "patch") || strings.Contains(lowName, "apply")
	if !patchLike {
		for _, key := range []string{"patch", "diff", "input"} {
			if text, ok := input[key].(string); ok {
				trimmed := strings.TrimSpace(text)
				if strings.HasPrefix(trimmed, "---") ||
					strings.Contains(trimmed, "@@") ||
					strings.Contains(trimmed, "*** Begin Patch") {
					patchLike = true
					break
				}
			}
		}
	}
	if patchLike {
		for _, key := range []string{"patch", "diff", "input"} {
			if text, ok := input[key].(string); ok {
				if d := diffFromPatch(text, file); d != nil {
					return d
				}
			}
		}
	}

	if strings.Contains(lowName, "write") || strings.Contains(lowName, "create") {
		for _, key := range []string{"content", "fileContent", "file_content", "fileText", "file_text", "text"} {
			if text, ok := input[key].(string); ok && text != "" {
				return buildToolDiff("", text, file)
			}
		}
	}
	return nil
}

func toolDiffFromInput(name string, raw json.RawMessage) *ToolDiff {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return nil
	}
	if strings.HasPrefix(trimmed, "\"") {
		var text string
		if err := json.Unmarshal(raw, &text); err == nil {
			if d := diffFromPatch(text, ""); d != nil {
				return d
			}
			if strings.Contains(strings.ToLower(name), "write") || strings.Contains(strings.ToLower(name), "create") {
				return buildToolDiff("", text, "")
			}
		}
		return nil
	}
	var input map[string]any
	if err := json.Unmarshal(raw, &input); err != nil {
		if strings.Contains(strings.ToLower(name), "patch") {
			return diffFromPatch(trimmed, "")
		}
		return nil
	}
	return toolDiffFromInputMap(name, input)
}

func diffFromMetadataBlock(b *diffStatsBlock, inheritedFile string) *ToolDiff {
	if b == nil {
		return nil
	}
	for _, f := range b.Files {
		file := strings.TrimSpace(f.File)
		if file == "" {
			file = strings.TrimSpace(f.Path)
		}
		if file == "" {
			file = inheritedFile
		}
		if strings.TrimSpace(f.Patch) != "" {
			if d := diffFromPatch(f.Patch, file); d != nil {
				return d
			}
		}
	}
	if b.Metadata != nil {
		return diffFromMetadataBlock(b.Metadata, inheritedFile)
	}
	return nil
}

func diffFromMetadata(raw json.RawMessage) *ToolDiff {
	if len(strings.TrimSpace(string(raw))) == 0 {
		return nil
	}
	var block diffStatsBlock
	if err := json.Unmarshal(raw, &block); err != nil {
		return nil
	}
	return diffFromMetadataBlock(&block, "")
}

func diffFromACPUpdate(u acpUpdate, name string) *ToolDiff {
	for _, item := range u.Content.Items {
		if item.OldText == "" && item.NewText == "" {
			continue
		}
		if d := buildToolDiff(item.OldText, item.NewText, item.Path); d != nil {
			return d
		}
	}
	if d := toolDiffFromInput(name, u.RawInput); d != nil {
		return d
	}
	return diffFromMetadata(u.RawOutput)
}
