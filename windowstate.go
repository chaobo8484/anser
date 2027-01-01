package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
)

// Persistence of window size and position.
//
// Goal: on next launch, restore the size and proportions from the last close.
//
// What is stored: width, height, x, y, and "whether it was maximized on close".
// What is not stored: the actual maximized size. When maximized, Bounds() returns the size filling
// the screen; if saved and restored, the window becomes a normal window that happens to fill the
// screen — dragging the title bar would pop it back to a small size, not the maximization the
// user expects. So maximization is stored only as a boolean, and Maximise() is replayed on next launch.
//
// Why the user config directory rather than the repo or localStorage:
//   - localStorage belongs to WebView's data directory; clearing the cache would lose the window size too;
//   - Window size must be read before the window is created, when the frontend is not running yet.
//
// On corrupt files, missing fields, or out-of-bounds positions after the screen shrinks, fall back
// to defaults — never let a broken JSON prevent the app from starting.

const (
	// windowStateFile is the filename under the config directory.
	windowStateFile = "window.json"

	// Default size on first launch.
	// These two numbers come from an actual window in use (1263×781 DIP), a bit wider than the
	// Wails template's 1024×768 — that is the width needed for three crew cards side by side;
	// narrower would require horizontal scrolling.
	defaultWindowWidth  = 1263
	defaultWindowHeight = 781

	// Global minimum window: any smaller and the sidebar, history list and content area squeeze
	// each other, and crew cards and the settings page wrap out of alignment.
	minWindowWidth  = 1080
	minWindowHeight = 700
)

// windowState is what gets persisted.
// Field names are lowercase because this is a private format, not exposed externally.
type windowState struct {
	SchemaVersion int  `json:"schemaVersion,omitempty"`
	Width         int  `json:"width"`
	Height        int  `json:"height"`
	X             int  `json:"x"`
	Y             int  `json:"y"`
	HasPos        bool `json:"hasPos"`
	Maximised     bool `json:"maximised"`
}

// windowStore reads and writes window.json.
// A mutex is used because window events are called back from multiple goroutines, and on Windows
// drag-end and close may happen almost simultaneously.
type windowStore struct {
	mu   sync.Mutex
	path string
}

func newWindowStore() *windowStore {
	return &windowStore{path: filepath.Join(configDir(), windowStateFile)}
}

// load reads the last saved state. Returns nil on any error; callers use defaults.
func (s *windowStore) load() *windowState {
	s.mu.Lock()
	defer s.mu.Unlock()

	data, err := os.ReadFile(s.path)
	if err != nil {
		return nil
	}
	var st windowState
	if err := json.Unmarshal(data, &st); err != nil {
		quarantineCorruptFile(s.path)
		return nil
	}
	// Clearly invalid size (corrupted file, or an old version wrote 0): treat as not saved.
	if st.Width <= 0 || st.Height <= 0 {
		return nil
	}
	return &st
}

// save writes atomically: write a temporary file first, then rename.
// Direct overwrite could leave a truncated JSON if it crashes halfway,
// which could not be read on next launch.
func (s *windowStore) save(st windowState) {
	s.mu.Lock()
	defer s.mu.Unlock()

	st.SchemaVersion = storageSchemaVersion
	_ = atomicWriteJSON(s.path, st, 0o644)
}

// configDir returns the directory for configuration files.
// Prefer the OS standard location (Windows: %AppData%\Anser), falling back to the current
// directory if unavailable, so the feature does not fail completely.
func configDir() string {
	base, err := os.UserConfigDir()
	if err != nil || base == "" {
		return "."
	}
	return filepath.Join(base, "Anser")
}
