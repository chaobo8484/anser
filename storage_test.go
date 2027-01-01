package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestAtomicWriteFileReplacesAndLeavesNoTemp(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "state.json")
	if err := atomicWriteFile(path, []byte(`{"v":1}`), 0o644); err != nil {
		t.Fatalf("first write: %v", err)
	}
	if err := atomicWriteFile(path, []byte(`{"v":2}`), 0o644); err != nil {
		t.Fatalf("second write: %v", err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != `{"v":2}` {
		t.Fatalf("content = %q", got)
	}
	entries, _ := os.ReadDir(dir)
	for _, entry := range entries {
		if strings.Contains(entry.Name(), ".tmp-") {
			t.Errorf("temp file left behind: %s", entry.Name())
		}
	}
}

func TestQuarantineCorruptFilePreservesContent(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "broken.json")
	if err := os.WriteFile(path, []byte("{not-json"), 0o644); err != nil {
		t.Fatal(err)
	}
	backup := quarantineCorruptFile(path)
	if backup == "" {
		t.Fatal("expected backup path")
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("original corrupt file should be moved away, stat err=%v", err)
	}
	got, err := os.ReadFile(backup)
	if err != nil || string(got) != "{not-json" {
		t.Errorf("backup content = %q, err=%v", got, err)
	}
}

func TestEnsureProjectAnserGitignore(t *testing.T) {
	root := t.TempDir()
	ensureProjectAnserGitignore(root)
	path := filepath.Join(root, ".anser", ".gitignore")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "runs/") {
		t.Fatalf(".gitignore 应忽略 runs/: %q", data)
	}
	// Repeated calls must not append the block again.
	ensureProjectAnserGitignore(root)
	again, _ := os.ReadFile(path)
	if strings.Count(string(again), "runs/") != 1 {
		t.Fatalf("重复调用产生重复规则: %q", again)
	}
}

func TestGCProjectStorageCleansResidualWorktrees(t *testing.T) {
	root := t.TempDir()
	runDir := filepath.Join(root, ".anser", "runs", "run-old")
	wsFile := filepath.Join(runDir, "ws", "m1", "file.txt")
	if err := os.MkdirAll(filepath.Dir(wsFile), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(wsFile, []byte("leftover"), 0o644); err != nil {
		t.Fatal(err)
	}
	record := filepath.Join(runDir, "record.json")
	if err := os.WriteFile(record, []byte(`{"record":{"id":"run-old","crewID":"c1"}}`), 0o644); err != nil {
		t.Fatal(err)
	}

	svc := &CrewService{runs: map[string]*crewRun{}}
	svc.gcProjectStorage(root)

	if _, err := os.Stat(filepath.Join(runDir, "ws")); !os.IsNotExist(err) {
		t.Errorf("残留 ws 应被清理，stat err=%v", err)
	}
	if _, err := os.Stat(record); err != nil {
		t.Errorf("运行归档 record.json 不应被删除: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, ".anser", ".gitignore")); err != nil {
		t.Errorf(".anser/.gitignore 应被创建: %v", err)
	}
}

func TestGCProjectStorageSkipsActiveRunWorktree(t *testing.T) {
	root := t.TempDir()
	runID := "run-active"
	ws := filepath.Join(root, ".anser", "runs", runID, "ws", "m1")
	if err := os.MkdirAll(ws, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ws, "keep.txt"), []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	svc := &CrewService{runs: map[string]*crewRun{runID: {}}}
	svc.gcProjectStorage(root)
	if _, err := os.Stat(ws); err != nil {
		t.Errorf("活跃运行的 ws 不应被清理: %v", err)
	}
}

func TestGCProjectStorageRetention(t *testing.T) {
	root := t.TempDir()
	runsDir := filepath.Join(root, ".anser", "runs")
	old := time.Now().Add(-crewRunRetentionMaxAge - 24*time.Hour)
	for i := 0; i < crewRunArchiveRetention+2; i++ {
		id := fmt.Sprintf("run-%02d", i)
		dir := filepath.Join(runsDir, id)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "record.json"), []byte(`{}`), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(dir, old, old); err != nil {
			t.Fatal(err)
		}
	}
	svc := &CrewService{runs: map[string]*crewRun{}}
	svc.gcProjectStorage(root)
	entries, _ := os.ReadDir(runsDir)
	if len(entries) != crewRunArchiveRetention {
		t.Fatalf("保留数量 = %d, want %d", len(entries), crewRunArchiveRetention)
	}
}
