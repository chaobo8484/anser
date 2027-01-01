package main

import (
	"encoding/json"
	"os"
	"path/filepath"
)

// generalSettingsFile stores preferences under Settings / General that must
// survive across processes.
//
// Appearance theme lives in localStorage (the WebView data directory); Intelligent UI
// changes the prompt Go sends to the agent, so Go must persist it for the settings page
// and chat service to see the same value.
const generalSettingsFile = "general-settings.json"

// generalSettings uses pointers to distinguish "not written" from "explicitly disabled".
//
// Missing values default Intelligent UI to on, preserving the original v1 behavior;
// a plain bool would interpret an empty file left by an older version as disabled.
type generalSettings struct {
	SchemaVersion int   `json:"schemaVersion,omitempty"`
	IntelligentUI *bool `json:"intelligentUI,omitempty"`
	// AutoCheckUpdate controls automatic update checks; defaults to on when unset.
	AutoCheckUpdate *bool `json:"autoCheckUpdate,omitempty"`
}

func (s generalSettings) intelligentUIEnabled() bool {
	return s.IntelligentUI == nil || *s.IntelligentUI
}

func (s generalSettings) autoCheckUpdateEnabled() bool {
	return s.AutoCheckUpdate == nil || *s.AutoCheckUpdate
}

func generalSettingsPath() string {
	if runningUnderTest() {
		return ""
	}
	return filepath.Join(configDir(), generalSettingsFile)
}

func readGeneralSettings(path string) generalSettings {
	if path == "" {
		return generalSettings{}
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return generalSettings{}
	}
	var st generalSettings
	if err := json.Unmarshal(data, &st); err != nil {
		quarantineCorruptFile(path)
		return generalSettings{}
	}
	return st
}

func writeGeneralSettings(path string, st generalSettings) {
	if path == "" {
		return
	}
	st.SchemaVersion = storageSchemaVersion
	_ = atomicWriteJSON(path, st, 0o644)
}

func loadGeneralSettings() generalSettings {
	return readGeneralSettings(generalSettingsPath())
}

func saveGeneralSettings(st generalSettings) {
	writeGeneralSettings(generalSettingsPath(), st)
}

// IntelligentUI reports whether the agent may render interactive UI in replies.
func (c *ChatService) IntelligentUI() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.intelligentUI
}

// SetIntelligentUI enables or disables Intelligent UI and persists it immediately.
//
// It only affects messages sent afterward; already rendered history UI stays interactive.
func (c *ChatService) SetIntelligentUI(enabled bool) {
	c.mu.Lock()
	c.intelligentUI = enabled
	c.mu.Unlock()

	st := loadGeneralSettings()
	st.IntelligentUI = &enabled
	saveGeneralSettings(st)
}
