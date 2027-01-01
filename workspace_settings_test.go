package main

import (
	"testing"
)

// Tests must not write user config files under test.
//
// This guard came from a past pitfall: SetWorkDir is called many times in tests, and if it really wrote files,
// the last test's temp directory would remain in user config, pointing at an already-deleted directory on next launch.
func TestWorkspaceSettingsPathEmptyUnderTest(t *testing.T) {
	if p := workspaceSettingsPath(); p != "" {
		t.Errorf("测试环境下路径应该为空，实际 %q", p)
	}
	if p := crewSettingsPath(); p != "" {
		t.Errorf("crew 配置路径也应该为空，实际 %q", p)
	}
}

// Saving must be a no-op under test.
func TestWorkspaceSaveIsNoopUnderTest(t *testing.T) {
	chat := NewChatService()
	defer chat.Close()
	crew := NewCrewService()

	w := NewWorkspaceService(chat, crew)
	dir := t.TempDir()
	if err := w.Open(dir); err != nil {
		t.Fatal(err)
	}

	// save must not panic or persist anything (it returns immediately when the path is empty).
	w.save()
}
