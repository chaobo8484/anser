package main

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

/* Version numbers of locally installed agents.
 *
 * The Agent list on the settings page shows each agent's version. Prefer reading
 * package.json from the global npm package (milliseconds, no process spawn); for
 * non-npm installs (standalone binaries, executables on PATH), fall back to running
 * `<cli> --version`.
 *
 * Versions do not change during a process lifetime, so caching by agent id is enough.
 * Every read also calls hideWindow so no black console window pops up on Windows. */

var agentVersionCache sync.Map

var agentVersionSources = map[string]struct {
	pkg string
	bin string
}{
	"opencode":   {pkg: "@opencode/cli", bin: "opencode"},
	"claudecode": {pkg: "@anthropic-ai/claude-code", bin: "claude"},
	"codex":      {pkg: "@openai/codex", bin: "codex"},
}

var versionTokenPattern = regexp.MustCompile(`\d+\.\d+(?:\.\d+)?(?:[-+][0-9A-Za-z.-]+)?`)

func agentVersionFor(spec *agentSpec) string {
	if spec == nil || spec.id == "" {
		return ""
	}
	if cached, ok := agentVersionCache.Load(spec.id); ok {
		return cached.(string)
	}
	version := resolveAgentVersion(spec.id)
	agentVersionCache.Store(spec.id, version)
	return version
}

func resolveAgentVersion(id string) string {
	source, ok := agentVersionSources[id]
	if !ok {
		return ""
	}
	if version := npmPackageVersion(source.pkg); version != "" {
		return version
	}
	return commandVersion(source.bin)
}

func npmPackageVersion(pkg string) string {
	if pkg == "" {
		return ""
	}
	root := npmGlobalRoot()
	if root == "" {
		return ""
	}
	data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(pkg), "package.json"))
	if err != nil {
		return ""
	}
	var meta struct {
		Version string `json:"version"`
	}
	if json.Unmarshal(data, &meta) != nil {
		return ""
	}
	return strings.TrimSpace(meta.Version)
}

func commandVersion(bin string) string {
	if strings.TrimSpace(bin) == "" {
		return ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	cmd := exec.CommandContext(ctx, bin, "--version")
	hideWindow(cmd)
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	return parseVersionOutput(string(out))
}

func parseVersionOutput(output string) string {
	return versionTokenPattern.FindString(output)
}
