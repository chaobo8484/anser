package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestGeneralSettingsPathEmptyUnderTest(t *testing.T) {
	if p := generalSettingsPath(); p != "" {
		t.Errorf("测试期间不应写用户配置目录，实际 %q", p)
	}
}

func TestGeneralSettingsDefaultOn(t *testing.T) {
	dir := t.TempDir()
	missing := filepath.Join(dir, generalSettingsFile)
	if !readGeneralSettings(missing).intelligentUIEnabled() {
		t.Error("没有配置文件时 Intelligent UI 应默认开启")
	}

	empty := filepath.Join(dir, "empty.json")
	if err := os.WriteFile(empty, []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	if !readGeneralSettings(empty).intelligentUIEnabled() {
		t.Error("配置里没有 intelligentUI 字段时应默认开启")
	}

	bad := filepath.Join(dir, "bad.json")
	if err := os.WriteFile(bad, []byte("{not-json"), 0o644); err != nil {
		t.Fatal(err)
	}
	if !readGeneralSettings(bad).intelligentUIEnabled() {
		t.Error("配置文件损坏时应回退为默认开启")
	}
}

func TestGeneralSettingsRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), generalSettingsFile)
	off := false
	writeGeneralSettings(path, generalSettings{IntelligentUI: &off})
	if got := readGeneralSettings(path); got.intelligentUIEnabled() {
		t.Fatal("写入关闭后读取应保持关闭")
	}

	on := true
	writeGeneralSettings(path, generalSettings{IntelligentUI: &on})
	if got := readGeneralSettings(path); !got.intelligentUIEnabled() {
		t.Fatal("写入开启后读取应保持开启")
	}
}

func TestChatServiceIntelligentUIToggle(t *testing.T) {
	svc := NewChatService()
	defer svc.Close()

	if !svc.IntelligentUI() {
		t.Fatal("新建 ChatService 时 Intelligent UI 应默认开启")
	}
	svc.SetIntelligentUI(false)
	if svc.IntelligentUI() {
		t.Fatal("关闭后 IntelligentUI() 应返回 false")
	}
	svc.SetIntelligentUI(true)
	if !svc.IntelligentUI() {
		t.Fatal("重新开启后 IntelligentUI() 应返回 true")
	}
}
