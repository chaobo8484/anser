package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Agent conflict resolution: let the model try to combine both sides.
//
// Why it is worth doing: conflicts are the most common reason a "run stops", and most conflicts
// are mechanical (both sides changed adjacent lines, or both added an import). Making a human
// resolve them wastes their time.
//
// Why it is dangerous: the model can easily delete one side's implementation to "make the code
// pass". Such a deletion looks like a normal change in the diff, is hard to notice in review, and
// the functionality has quietly disappeared.
//
// So the core here is not "how to make an agent resolve conflicts", but **how to detect that it
// deleted something**. Three gates:
//
//  1. No conflict markers may remain
//  2. Neither side's unique content may vanish entirely (SideSurvival)
//  3. Verification commands must pass
//
// If any gate fails, fall back to needs_review for a human instead of "best effort".
// "Best effort" here means "quietly delete half the functionality", which is not help.

// ResolveOutcome is the result of an agent resolving conflicts.
type ResolveOutcome struct {
	// Resolved means the conflict was resolved and all checks passed.
	Resolved bool
	// Attempted means the agent was actually given a try.
	//
	// Kept separate from Resolved: Attempted && !Resolved is "tried but untrustworthy",
	// while !Attempted is "not tried" (no adapter, explicitly disabled).
	// The two mean different things to the user; merging them would distort reports.
	Attempted bool
	// Files are the files involved in the resolution.
	Files []string
	// Reason is the failure reason (set when Resolved is false).
	Reason string
	// Note is the agent's own explanation of how it merged.
	//
	// Kept separate from Reason: when a check fails, Reason is the failure reason, while Note is
	// still worth showing to the user — "it planned to delete betaFeature" and "it deleted
	// betaFeature so it was rejected" are two complementary pieces of information.
	Note string
	// Warnings are places that are "resolved but suspicious".
	//
	// Even when Resolved is true there may be warnings: for example both sides were kept, but one
	// side only has a third left. Allow that through but say so.
	Warnings []string
}

// significantLines splits content into "meaningful lines".
//
// Blank lines, punctuation-only lines and lines that are too short are ignored. Reason: lines like
// `}`, `end`, `}` are almost always identical on both sides, and counting them as "unique content"
// would distort survival rates — a resolution that deletes an entire implementation could still
// look like it "survived well" by keeping a few braces.
func significantLines(s string) map[string]bool {
	out := make(map[string]bool)
	for _, line := range strings.Split(s, "\n") {
		t := strings.TrimSpace(line)
		if len([]rune(t)) < 6 {
			continue
		}
		// Punctuation-only lines: only braces, semicolons, commas, etc.
		if isPunctuationOnly(t) {
			continue
		}
		out[t] = true
	}
	return out
}

// isPunctuationOnly reports whether a line contains only punctuation.
func isPunctuationOnly(s string) bool {
	for _, r := range s {
		switch r {
		case '{', '}', '(', ')', '[', ']', ';', ',', ':', '=', '>', '<', '/', '*', '+', '-', '|', '&':
			continue
		default:
			return false
		}
	}
	return true
}

// SideSurvival describes how much of one conflict side's content survived in the resolution.
type SideSurvival struct {
	// Unique is the number of meaningful lines unique to this side (absent on the other side).
	Unique int
	// Kept is how many of those lines still appear in the resolution.
	Kept int
}

// Deleted reports whether this side was deleted entirely.
//
// The threshold is "at least 3 unique lines, and none of them remain", rather than a ratio:
//
//   - Fewer than 3 lines is too small a sample. In a conflict where both sides add one import,
//     leaving only one import after resolving is normal and should not raise an alarm.
//   - Ratios would flag legitimate resolutions. The failure mode we really want to catch is
//     "an entire side disappears", which is all-or-nothing — partial retention usually means
//     the merge is genuine.
func (s SideSurvival) Deleted() bool {
	return s.Unique >= 3 && s.Kept == 0
}

// MostlyDeleted reports whether less than a third of this side remains.
//
// This is not a failure, only a warning: a legitimate resolution may heavily rewrite one side
// (e.g. combining two segments into one shorter one), but that is worth a human look.
func (s SideSurvival) MostlyDeleted() bool {
	if s.Unique < 3 {
		return false
	}
	return s.Kept*3 < s.Unique
}

// AnalyzeSurvival compares both sides' original content with the resolved result.
//
// "Unique" means "lines appearing only on this side". Lines shared by both sides do not
// participate: they are expected to appear in the result anyway, and keeping them does not show
// that the agent preserved this side's intent.
func AnalyzeSurvival(ours, theirs, resolved string) (SideSurvival, SideSurvival) {
	o := significantLines(ours)
	t := significantLines(theirs)
	r := significantLines(resolved)

	var so, st SideSurvival
	for ln := range o {
		if t[ln] {
			continue
		}
		so.Unique++
		if r[ln] {
			so.Kept++
		}
	}
	for ln := range t {
		if o[ln] {
			continue
		}
		st.Unique++
		if r[ln] {
			st.Kept++
		}
	}
	return so, st
}

// conflictMarkers are the marker prefixes git writes into conflicted files.
var conflictMarkers = []string{"<<<<<<< ", ">>>>>>> ", "||||||| "}

// HasConflictMarkers returns files that still contain conflict markers.
//
// `=======` alone does not count: it could be a Markdown underline heading or appear in a
// comment separator. It is only meaningful paired with `<<<<<<<` / `>>>>>>>`, and those two
// are already enough to decide.
func HasConflictMarkers(dir string, files []string) []string {
	var dirty []string
	for _, rel := range files {
		body, err := readFileIn(dir, rel)
		if err != nil {
			continue
		}
		for _, line := range strings.Split(body, "\n") {
			hit := false
			for _, m := range conflictMarkers {
				if strings.HasPrefix(line, m) {
					hit = true
					break
				}
			}
			if hit {
				dirty = append(dirty, rel)
				break
			}
		}
	}
	return dirty
}

// readFileIn reads a relative-path file under dir.
func readFileIn(dir, rel string) (string, error) {
	body, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(rel)))
	if err != nil {
		return "", err
	}
	return string(body), nil
}

// CheckResolution verifies whether a resolution is trustworthy.
//
// sides are the original contents of both sides captured when the conflict occurred (captured
// before the agent touched them, because git's stage 2/3 are gone after resolution).
func CheckResolution(dir string, sides map[string][2]string) (warnings []string, err error) {
	var files []string
	for rel := range sides {
		files = append(files, rel)
	}

	// Gate one: no conflict markers may remain.
	if dirty := HasConflictMarkers(dir, files); len(dirty) > 0 {
		return nil, fmt.Errorf("仍然残留冲突标记: %s", strings.Join(dirty, ", "))
	}

	// Gate two: neither side's unique content may vanish entirely.
	for rel, pair := range sides {
		resolved, rerr := readFileIn(dir, rel)
		if rerr != nil {
			return nil, fmt.Errorf("读不到解决后的 %s: %w", rel, rerr)
		}
		so, st := AnalyzeSurvival(pair[0], pair[1], resolved)

		if so.Deleted() || st.Deleted() {
			which := "我方"
			if st.Deleted() {
				which = "对方"
			}
			if so.Deleted() && st.Deleted() {
				which = "两侧"
			}
			return nil, fmt.Errorf(
				"%s 的独有内容被整体删掉了（%s）；这通常意味着为了消除冲突而放弃了某个实现",
				which, rel)
		}
		if so.MostlyDeleted() {
			warnings = append(warnings, fmt.Sprintf(
				"%s 我方独有内容只保留了 %d/%d 行，值得确认", rel, so.Kept, so.Unique))
		}
		if st.MostlyDeleted() {
			warnings = append(warnings, fmt.Sprintf(
				"%s 对方独有内容只保留了 %d/%d 行，值得确认", rel, st.Kept, st.Unique))
		}
	}
	return warnings, nil
}

// BuildConflictPrompt assembles the conflict-resolution prompt.
//
// The wording deliberately emphasizes "do not delete either side's functionality", because that
// is the easiest shortcut for the model. But the real safety net is not this sentence; it is
// CheckResolution — the prompt only raises the chance of success on the first try, the check is
// the guarantee.
func BuildConflictPrompt(conflicts []string, verify []string) string {
	var b strings.Builder

	b.WriteString("# 任务：解决合并冲突\n\n")
	b.WriteString("这个工作区里有一次未完成的合并，以下文件存在冲突：\n\n")
	for _, rel := range conflicts {
		b.WriteString("- `" + rel + "`\n")
	}

	b.WriteString("\n## 怎么解决\n\n")
	b.WriteString("每个冲突块形如：\n\n")
	b.WriteString("```\n<<<<<<< HEAD\n第一方的代码\n=======\n第二方的代码\n>>>>>>> 分支名\n```\n\n")
	b.WriteString("把每个冲突块替换成正确的最终代码，然后删掉 `<<<<<<<`、`=======`、`>>>>>>>` 这三行标记。\n\n")

	b.WriteString("## 硬性要求\n\n")
	b.WriteString("1. **不要删掉任何一方的功能。** 两侧的改动都是有意的，")
	b.WriteString("你的任务是让它们共存，不是选一个留下。\n")
	b.WriteString("2. 如果两侧逻辑真的互斥（比如对同一个变量赋不同的值），")
	b.WriteString("保留能同时满足双方意图的写法；做不到时选更保守的那个，")
	b.WriteString("并在下面的说明里写清楚为什么。\n")
	b.WriteString("3. 不要为了让代码通过而删除、注释掉、或简化某一侧的实现。\n")
	b.WriteString("4. 只改有冲突的文件。不要顺手重构其他代码。\n")

	if len(verify) > 0 {
		b.WriteString("\n## 验收\n\n")
		b.WriteString("解决后会执行以下检查，任何一条失败都会导致这次解决被丢弃：\n\n")
		for _, cmd := range verify {
			b.WriteString("- `" + cmd + "`\n")
		}
		b.WriteString("\n请自己先跑一遍确认能通过。\n")
	}

	b.WriteString("\n## 说明\n\n")
	b.WriteString("解决完之后，用一两句话说明每个文件是怎么合的，")
	b.WriteString("特别是有没有放弃某一侧的某个行为。\n")

	return b.String()
}
