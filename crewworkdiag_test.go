package main

import (
	"os"
	"path/filepath"
	"testing"
)

// TestWorkspaceHasProjectFiles 验证工作区里有项目文件。
//
// 这是一个诊断测试，回答一个具体问题：非 git 目录下，
// 节点的工作区里到底有没有项目原有的文件？
//
// 如果没有，那么 guessVerify 看不到 go.mod，推断不出任何
// 验证命令 —— 闸门在非 git 项目里等于不存在。而且 agent 也
// 看不到项目结构，写出来的代码大概率是错的。
func TestWorkspaceHasProjectFiles(t *testing.T) {
	root := t.TempDir() // 不是 git 仓库

	// 放几个项目文件，模拟真实项目
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module demo\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "main.go"), []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	ws, err := NewWorkspace(root, "run-diag", "node-a")
	if err != nil {
		t.Fatal(err)
	}

	entries, err := os.ReadDir(ws.Dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("非 git 工作区里的内容（共 %d 项）:", len(entries))
	for _, e := range entries {
		t.Logf("  %s", e.Name())
	}

	if _, err := os.Stat(filepath.Join(ws.Dir, "go.mod")); err != nil {
		t.Errorf("工作区里没有 go.mod —— agent 看不到项目结构，闸门也推断不出验证命令")
	}
}
