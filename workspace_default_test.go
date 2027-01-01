package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDefaultWorkspaceWorksWithoutSelection(t *testing.T) {
	root := t.TempDir()
	defDir := filepath.Join(root, "default-workspace")
	t.Setenv("ANSER_WORKSPACE_DIR", defDir)

	chat := NewChatService()
	defer chat.Close()
	crew := NewCrewService()

	// Simulate "workspace never selected": no valid directory in memory.
	chat.mu.Lock()
	chat.workdir = ""
	chat.mu.Unlock()
	crew.mu.Lock()
	crew.repoRoot = ""
	crew.mu.Unlock()

	w := NewWorkspaceService(chat, crew)
	current := w.Current()
	if normalizePath(current) != normalizePath(defDir) {
		t.Fatalf("未选择工作区时应落到默认工作区 %q，实际 %q", defDir, current)
	}
	if !isDir(current) {
		t.Fatalf("默认工作区目录不存在: %s", current)
	}
	list := w.List()
	if len(list) == 0 || !list[0].Current || list[0].Name != "默认工作区" {
		t.Fatalf("默认工作区应出现在列表首位: %+v", list)
	}

	// Even if crew's working directory is empty, Crew definitions must be
	// savable in the default workspace.
	crew.mu.Lock()
	crew.repoRoot = ""
	crew.mu.Unlock()
	saved, err := crew.SaveCrew(CrewDef{
		Name:    "默认工作区 Crew",
		Members: []CrewMember{{Name: "成员"}},
	})
	if err != nil {
		t.Fatalf("默认工作区里构建 Crew 失败: %v", err)
	}
	if saved.ID == "" {
		t.Fatal("保存后缺少 Crew id")
	}
	if _, err := os.Stat(filepath.Join(defDir, ".anser", "crews", saved.ID+".json")); err != nil {
		t.Fatalf("Crew 定义未写入默认工作区: %v", err)
	}
}
