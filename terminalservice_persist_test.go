package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestTerminalPersistRoundTrip(t *testing.T) {
	dir := t.TempDir()
	s := &terminalSession{
		historyDir: dir,
		info: TerminalSession{
			ID:    "term_123_1",
			Shell: "pwsh.exe",
			Cwd:   `D:\work`,
			Cols:  120,
			Rows:  40,
		},
		buffer: []byte("hello history"),
		total:  120,
	}
	s.persistNow()

	meta, ok := loadTerminalPersistMeta(dir, "term_123_1")
	if !ok {
		t.Fatal("expected persisted meta")
	}
	if meta.Cwd != `D:\work` || meta.Cols != 120 || meta.Rows != 40 || meta.Total != 120 {
		t.Fatalf("unexpected meta: %+v", meta)
	}
	got := loadTerminalPersistBuffer(dir, "term_123_1")
	if string(got) != "hello history" {
		t.Fatalf("buffer = %q", got)
	}
}

func TestSanitizeRestoredTerminalHistoryAltScreen(t *testing.T) {
	raw := []byte("before\x1b[?1049hTUI screen\x1b[?1049l")
	out := sanitizeRestoredTerminalHistory(raw)
	if bytes.Contains(out, []byte("\x1b[?1049")) {
		t.Fatalf("alt-screen sequence should be removed: %q", out)
	}
	if !bytes.Contains(out, []byte("TUI screen")) {
		t.Fatalf("content should be kept: %q", out)
	}
	if !strings.HasSuffix(string(out), "\x1b[0m\x1b[?25h\r\n") {
		t.Fatalf("should reset attrs and show cursor: %q", out)
	}
}

func TestTerminalPersistRejectsUnsafeID(t *testing.T) {
	dir := t.TempDir()
	if _, ok := loadTerminalPersistMeta(dir, "../escape"); ok {
		t.Fatal("unsafe id must not load")
	}
}
