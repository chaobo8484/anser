package main

import (
	"os"
	"path/filepath"
	"testing"
)

// Core workspace contract: switching must update chat and crew at the same time.
//
// This is a regression test for "the agent's working area is wrong". Before the fix:
//
//	Settings page → only called CrewService.SetWorkDir
//	Chat page → ChatService.workdir was never set, stayed at the install directory
//
// The user picked a project in settings, opened Build chat, and the agent read/wrote files
// in Anser's own source directory.
func TestWorkspaceOpenUpdatesBothServices(t *testing.T) {
	chat := NewChatService()
	defer chat.Close()
	crew := NewCrewService()

	w := NewWorkspaceService(chat, crew)

	dir := t.TempDir()
	if err := w.Open(dir); err != nil {
		t.Fatalf("切换工作区失败: %v", err)
	}

	// chat must follow.
	chat.mu.Lock()
	chatDir := chat.workdir
	chat.mu.Unlock()
	if normalizePath(chatDir) != normalizePath(dir) {
		t.Errorf("chat 没跟着切: %q，期望 %q", chatDir, dir)
	}

	// crew must follow too.
	crew.mu.Lock()
	crewDir := crew.repoRoot
	crew.mu.Unlock()
	if normalizePath(crewDir) != normalizePath(dir) {
		t.Errorf("crew 没跟着切: %q，期望 %q", crewDir, dir)
	}

	// The current workspace is the new directory.
	if normalizePath(w.Current()) != normalizePath(dir) {
		t.Errorf("Current 不对: %q", w.Current())
	}
}

// Alignment must happen at construction time, not wait for the user to switch manually.
//
// Scenario: the user picked a project last time and starts the app now. If the constructor only
// recorded the current path without notifying both services, the first conversation would still
// run in the install directory.
func TestWorkspaceConstructorAlignsServices(t *testing.T) {
	dir := t.TempDir()

	chat := NewChatService()
	defer chat.Close()
	crew := NewCrewService()
	// Simulate "crew already points to some project" (it reads crew.json itself).
	crew.mu.Lock()
	crew.repoRoot = dir
	crew.mu.Unlock()

	NewWorkspaceService(chat, crew)

	chat.mu.Lock()
	chatDir := chat.workdir
	chat.mu.Unlock()

	// chat should be aligned to crew's directory, not stay at os.Getwd().
	if normalizePath(chatDir) != normalizePath(dir) {
		t.Errorf("构造函数没把 chat 对齐: %q，期望 %q", chatDir, dir)
	}
}

// Opening a nonexistent directory must error and must not pollute current state.
func TestWorkspaceOpenRejectsMissing(t *testing.T) {
	chat := NewChatService()
	defer chat.Close()
	crew := NewCrewService()
	w := NewWorkspaceService(chat, crew)

	good := t.TempDir()
	if err := w.Open(good); err != nil {
		t.Fatalf("先设一个好目录: %v", err)
	}
	before := w.Current()

	err := w.Open(filepath.Join(good, "does-not-exist"))
	if err == nil {
		t.Fatal("不存在的目录应该被拒绝")
	}

	// After a failure the current workspace must not change — otherwise the UI shows an unusable directory.
	if w.Current() != before {
		t.Errorf("失败的切换污染了当前工作区: %q → %q", before, w.Current())
	}
}

// Opening a file (not a directory) must also be rejected.
func TestWorkspaceOpenRejectsFile(t *testing.T) {
	chat := NewChatService()
	defer chat.Close()
	crew := NewCrewService()
	w := NewWorkspaceService(chat, crew)

	dir := t.TempDir()
	f := filepath.Join(dir, "a.txt")
	if err := os.WriteFile(f, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := w.Open(f); err == nil {
		t.Error("文件路径应该被拒绝")
	}
}

// List must include the current workspace, ranked first.
func TestWorkspaceListPutsCurrentFirst(t *testing.T) {
	chat := NewChatService()
	defer chat.Close()
	crew := NewCrewService()
	w := NewWorkspaceService(chat, crew)

	a := t.TempDir()
	b := t.TempDir()

	if err := w.Open(a); err != nil {
		t.Fatal(err)
	}
	if err := w.Open(b); err != nil {
		t.Fatal(err)
	}

	list := w.List()
	if len(list) == 0 {
		t.Fatal("列表为空")
	}
	if !list[0].Current {
		t.Errorf("第一项应该是当前工作区，实际 %+v", list[0])
	}
	if normalizePath(list[0].Path) != normalizePath(b) {
		t.Errorf("第一项应该是最后打开的 b: %q", list[0].Path)
	}

	// Both directories should be in the list (b first, a after).
	var hasA bool
	for _, item := range list {
		if normalizePath(item.Path) == normalizePath(a) {
			hasA = true
		}
	}
	if !hasA {
		t.Error("用过的目录 a 应该还在最近列表里")
	}
}

// Deleted directories are still listed, but marked Missing.
//
// Silently dropping them would leave the user wondering "where did the project I just used go".
func TestWorkspaceListMarksMissing(t *testing.T) {
	chat := NewChatService()
	defer chat.Close()
	crew := NewCrewService()
	w := NewWorkspaceService(chat, crew)

	gone := t.TempDir()
	if err := w.Open(gone); err != nil {
		t.Fatal(err)
	}
	keep := t.TempDir()
	if err := w.Open(keep); err != nil {
		t.Fatal(err)
	}

	// Delete gone.
	if err := os.RemoveAll(gone); err != nil {
		t.Fatal(err)
	}

	var found bool
	for _, item := range w.List() {
		if normalizePath(item.Path) == normalizePath(gone) {
			found = true
			if !item.Missing {
				t.Error("已删除的目录应该标记 Missing")
			}
		}
	}
	if !found {
		t.Error("已删除的目录不该从列表里消失")
	}
}

// The recent list must be capped and not grow indefinitely.
func TestWorkspaceRecentIsBounded(t *testing.T) {
	chat := NewChatService()
	defer chat.Close()
	crew := NewCrewService()
	w := NewWorkspaceService(chat, crew)

	for i := 0; i < maxRecentWorkspaces+5; i++ {
		dir := t.TempDir()
		if err := w.Open(dir); err != nil {
			t.Fatal(err)
		}
	}

	w.mu.Lock()
	n := len(w.recent)
	w.mu.Unlock()

	if n > maxRecentWorkspaces {
		t.Errorf("最近列表超上限: %d > %d", n, maxRecentWorkspaces)
	}
}

// Opening the same directory repeatedly must not list it twice.
func TestWorkspaceRecentDeduplicates(t *testing.T) {
	chat := NewChatService()
	defer chat.Close()
	crew := NewCrewService()
	w := NewWorkspaceService(chat, crew)

	dir := t.TempDir()
	for i := 0; i < 3; i++ {
		if err := w.Open(dir); err != nil {
			t.Fatal(err)
		}
	}

	var count int
	for _, item := range w.List() {
		if normalizePath(item.Path) == normalizePath(dir) {
			count++
		}
	}
	if count != 1 {
		t.Errorf("同一个目录在列表里出现了 %d 次", count)
	}
}

// Forget must not remove the current workspace — that would put the UI in a contradictory state.
func TestWorkspaceForgetKeepsCurrent(t *testing.T) {
	chat := NewChatService()
	defer chat.Close()
	crew := NewCrewService()
	w := NewWorkspaceService(chat, crew)

	dir := t.TempDir()
	if err := w.Open(dir); err != nil {
		t.Fatal(err)
	}

	w.Forget(dir)

	var found bool
	for _, item := range w.List() {
		if normalizePath(item.Path) == normalizePath(dir) {
			found = true
		}
	}
	if !found {
		t.Error("当前工作区不该被 Forget 掉")
	}
}

// workspaceName takes the last path segment.
func TestWorkspaceName(t *testing.T) {
	cases := []struct {
		path string
		want string
	}{
		{"/home/me/project", "project"},
		{"D:\\AAA_Dev\\anser", "anser"},
		{"/home/me/project/", "project"},
	}
	for _, c := range cases {
		if got := workspaceName(c.path); got != c.want {
			t.Errorf("workspaceName(%q) = %q，期望 %q", c.path, got, c.want)
		}
	}
}
