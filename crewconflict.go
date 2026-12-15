package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// 冲突的 agent 解决：让模型试着把两边合到一起。
//
// 为什么值得做：冲突是最常见的「运行停住了」的原因，而多数冲突是
// 机械的（两边改了相邻的行、都加了一个 import）。让人来做是在浪费
// 他的时间。
//
// 为什么危险：模型很容易为了「让代码能通过」而删掉一方的实现。
// 那种删除在 diff 里看起来是正常改动，review 时很难注意到，而功能
// 已经悄悄消失了。
//
// 所以这里的核心不是「怎么让 agent 解冲突」，而是**怎么发现它删掉了
// 东西**。三道闸门：
//
//  1. 不能残留冲突标记
//  2. 两侧的独有内容不能整侧消失（SideSurvival）
//  3. 验证命令必须通过
//
// 任何一道不过就退回 needs_review 交给人，而不是「尽力而为」。
// 「尽力而为」在这里的含义是「悄悄删掉一半功能」，那不是帮助。

// ResolveOutcome 是一次 agent 解冲突的结果。
type ResolveOutcome struct {
	// Resolved 表示冲突已经解开且通过了全部检查。
	Resolved bool
	// Attempted 表示确实让 agent 试过了。
	//
	// 和 Resolved 分开：Attempted && !Resolved 是「试了但不可信」，
	// 而 !Attempted 是「没试」（没有 adapter、显式关闭）。
	// 两种情况对用户的含义不同，混在一起会让报告失真。
	Attempted bool
	// Files 是参与解决的文件。
	Files []string
	// Reason 是失败原因（Resolved 为 false 时有值）。
	Reason string
	// Note 是 agent 自己说它怎么合的。
	//
	// 和 Reason 分开：检查失败时 Reason 是失败原因，而 Note 仍然
	// 值得让用户看到 ——「它打算删掉 betaFeature」和「它删掉了
	// betaFeature 所以被拒」是两条互补的信息。
	Note string
	// Warnings 是「解开了但可疑」的地方。
	//
	// 即使 Resolved 为 true 也可能有警告：比如两侧都保留了，
	// 但某一侧只剩三分之一。那种情况放行但要说出来。
	Warnings []string
}

// significantLines 把内容拆成「有意义的行」。
//
// 忽略空行、纯符号行、以及过短的行。理由：`}`、`end`、`}` 这类行
// 在两侧几乎总是相同，把它们算进「独有内容」会让存活率失真 ——
// 一个把整段实现删掉的解决方式，也可能因为保留了几个花括号
// 而看起来「存活良好」。
func significantLines(s string) map[string]bool {
	out := make(map[string]bool)
	for _, line := range strings.Split(s, "\n") {
		t := strings.TrimSpace(line)
		if len([]rune(t)) < 6 {
			continue
		}
		// 纯符号行：只剩括号、分号、逗号之类
		if isPunctuationOnly(t) {
			continue
		}
		out[t] = true
	}
	return out
}

// isPunctuationOnly 判断一行是不是只有标点。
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

// SideSurvival 描述冲突某一侧的内容在解决结果里存活了多少。
type SideSurvival struct {
	// Unique 是这一侧独有的有意义行数（另一侧没有的）。
	Unique int
	// Kept 是这些行里仍然出现在解决结果中的数量。
	Kept int
}

// Deleted 判断这一侧是否被整体删掉了。
//
// 阈值选「独有内容至少 3 行、且一行都没留下」，而不是按比例：
//
//   - 少于 3 行时样本太小。两侧各加一行 import 的冲突，
//     解完只留一个 import 是正常的，不该报警。
//   - 按比例会误伤合法解决。真正要抓的失败模式是「整侧消失」，
//     而那是一个非零即一的现象 —— 部分保留通常是真在合并。
func (s SideSurvival) Deleted() bool {
	return s.Unique >= 3 && s.Kept == 0
}

// MostlyDeleted 判断这一侧是否保留了不到三分之一。
//
// 这不判失败，只用来产生警告：一个合法的解决也可能大量重写某一侧
// （比如把两段合并成一段更短的），但那值得让人看一眼。
func (s SideSurvival) MostlyDeleted() bool {
	if s.Unique < 3 {
		return false
	}
	return s.Kept*3 < s.Unique
}

// AnalyzeSurvival 对比两侧的原始内容和解决后的结果。
//
// 「独有」的定义是「只在这一侧出现的行」。两侧共有的行不参与判断：
// 它们本来就该出现在结果里，而保留它们不能说明 agent 保留了这一侧
// 的意图。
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

// conflictMarkers 是 git 写入冲突文件的标记前缀。
var conflictMarkers = []string{"<<<<<<< ", ">>>>>>> ", "||||||| "}

// HasConflictMarkers 返回仍然残留冲突标记的文件。
//
// `=======` 单独不算：它可能是 Markdown 的下划线标题、也可能出现在
// 注释分隔线里。只有和 `<<<<<<<` / `>>>>>>>` 成对出现才有意义，
// 而那两个已经足够判定。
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

// readFileIn 读 dir 下的一个相对路径文件。
func readFileIn(dir, rel string) (string, error) {
	body, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(rel)))
	if err != nil {
		return "", err
	}
	return string(body), nil
}

// CheckResolution 检查一次解决结果是否可信。
//
// sides 是冲突发生时抓下来的两侧原始内容（在 agent 动手之前抓的，
// 因为解决之后 git 的 stage 2/3 就没了）。
func CheckResolution(dir string, sides map[string][2]string) (warnings []string, err error) {
	var files []string
	for rel := range sides {
		files = append(files, rel)
	}

	// 闸门一：不能残留冲突标记。
	if dirty := HasConflictMarkers(dir, files); len(dirty) > 0 {
		return nil, fmt.Errorf("仍然残留冲突标记: %s", strings.Join(dirty, ", "))
	}

	// 闸门二：两侧的独有内容不能整侧消失。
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

// BuildConflictPrompt 组装解冲突的 prompt。
//
// 措辞上刻意强调「不要删掉任何一方的功能」，因为那是模型最容易做的
// 取巧。但真正兜底的不是这句话，是 CheckResolution —— 提示只是提高
// 一次成功的概率，检查才是保证。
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
