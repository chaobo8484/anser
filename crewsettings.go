package main

import (
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// Persistence for the crew working directory.
//
// Why this is needed: repoRoot exists only in memory and starts as os.Getwd(),
// which is Anser's install directory. A directory configured in settings was
// lost on restart — the next time the user clicked "run as Crew", crew would
// again create worktrees and branches in the install directory.
//
// Measured cost: during development this created three anser/run-* branches
// and a .anser directory in the Anser repo itself, requiring manual cleanup.
//
// Stored in the user config directory (the same place as window.json), not in
// the project: this is a "user preference" and does not belong to any project.
const crewSettingsFile = "crew.json"

// runningUnderTest reports whether the current process is running under go test.
//
// Go has no official API for this, but `go test` registers a `test.v` flag on
// the test binary — checking whether it is registered is the most reliable
// community practice. Do not match the end of os.Args[0]: that guesses from
// the file name and breaks if the binary is renamed.
func runningUnderTest() bool {
	return flag.Lookup("test.v") != nil
}

// CrewGuardLimits are safety guards for a single Crew run. 0 disables the
// corresponding limit. Enabled is the main guard switch: when off, no cost /
// token / duration / no-progress limits are enforced.
type CrewGuardLimits struct {
	Enabled bool `json:"enabled"`
	// MaxCostUSD is the cumulative cost limit per run (USD).
	MaxCostUSD float64 `json:"maxCostUsd"`
	// MaxTokens is the cumulative token limit per run (lead and members included).
	MaxTokens int `json:"maxTokens"`
	// MaxMinutes is the maximum duration of a single run (minutes).
	MaxMinutes int `json:"maxMinutes"`
	// StallMinutes is how many minutes a node may go without progress before
	// it is automatically paused.
	StallMinutes int `json:"stallMinutes"`
}

func defaultCrewGuardLimits() CrewGuardLimits {
	return CrewGuardLimits{
		Enabled:      false,
		MaxCostUSD:   5,
		MaxTokens:    3_000_000,
		MaxMinutes:   90,
		StallMinutes: 10,
	}
}

func normalizeCrewGuardLimits(l CrewGuardLimits) CrewGuardLimits {
	if l.MaxCostUSD < 0 {
		l.MaxCostUSD = 0
	}
	if l.MaxTokens < 0 {
		l.MaxTokens = 0
	}
	if l.MaxMinutes < 0 {
		l.MaxMinutes = 0
	}
	if l.StallMinutes < 0 {
		l.StallMinutes = 0
	}
	return l
}

func loadCrewGuardLimits() CrewGuardLimits {
	st := loadCrewSettings()
	if st.Guard == nil {
		return defaultCrewGuardLimits()
	}
	return normalizeCrewGuardLimits(*st.Guard)
}

// crewSettings is the crew configuration to persist.
//
// Fields use lowercase json tags: this is a private format and should not be
// depended on externally.
type crewSettings struct {
	SchemaVersion int `json:"schemaVersion,omitempty"`
	// WorkDir is the crew target directory, i.e. which project it runs on.
	WorkDir string `json:"workDir,omitempty"`
	// ModelContextLimits remembers the context window size each model reported
	// through an agent. This way, when the Crew page is reopened or on the next
	// run, the correct context size can be shown before a new usage event
	// arrives, instead of a fixed 200k.
	ModelContextLimits map[string]int `json:"modelContextLimits,omitempty"`
	// Guard holds the run guard settings; defaults to defaultCrewGuardLimits when absent.
	Guard *CrewGuardLimits `json:"guard,omitempty"`
	// SelectedCrew is the Crew id active when the app was last closed; restored on next launch.
	SelectedCrew string `json:"selectedCrew,omitempty"`
	// BoardEnabled enables the shared team board for subsequent new runs. Off by default.
	BoardEnabled bool `json:"boardEnabled,omitempty"`
}

// SelectedCrewID returns the last selected Crew id; empty means no record or failed to read the config.
func (c *CrewService) SelectedCrewID() string {
	crewSettingsMu.Lock()
	defer crewSettingsMu.Unlock()
	return strings.TrimSpace(loadCrewSettings().SelectedCrew)
}

// RememberSelectedCrew remembers the currently selected Crew to restore on next launch.
func (c *CrewService) RememberSelectedCrew(id string) {
	id = strings.TrimSpace(id)
	if id == "" {
		return
	}
	crewSettingsMu.Lock()
	defer crewSettingsMu.Unlock()
	st := loadCrewSettings()
	if st.SelectedCrew == id {
		return
	}
	st.SelectedCrew = id
	saveCrewSettings(st)
}

// crewSettingsMu serializes read-modify-write of the config file, avoiding
// lost updates when SetWorkDir and remembering model context sizes write
// concurrently.
var crewSettingsMu sync.Mutex

// crewSettingsPath returns the full path of the config file.
//
// In tests it returns an empty string — callers skip reading/writing accordingly.
//
// Why this is needed: SetWorkDir is called many times in tests (every test using
// a temp directory sets it once), and if it really wrote the file, the last
// test's temp directory would linger in the user config. This actually happened:
// crew.json contained `TestSetWorkDir1328583588`, pointing crew on next launch
// to a temp directory that had already been deleted.
func crewSettingsPath() string {
	if runningUnderTest() {
		return ""
	}
	return filepath.Join(configDir(), crewSettingsFile)
}

// loadCrewSettings reads the config. Any error returns a zero value — a broken
// config file must not prevent the app from starting; falling back to defaults
// is enough.
func loadCrewSettings() crewSettings {
	p := crewSettingsPath()
	if p == "" {
		return crewSettings{}
	}
	data, err := os.ReadFile(p)
	if err != nil {
		return crewSettings{}
	}
	var st crewSettings
	if err := json.Unmarshal(data, &st); err != nil {
		quarantineCorruptFile(p)
		return crewSettings{}
	}
	return st
}

// saveCrewSettings writes the config.
//
// Failures are silently ignored: persistence is "nicer next launch", not a
// prerequisite for functionality. Showing an error for it would only disturb users.
func saveCrewSettings(st crewSettings) {
	p := crewSettingsPath()
	if p == "" {
		return
	}
	st.SchemaVersion = storageSchemaVersion
	_ = atomicWriteJSON(p, st, 0o644)
}
