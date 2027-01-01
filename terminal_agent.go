package main

import (
	"path/filepath"
	"strings"
)

// terminalAgentByToken maps common CLI names / executable stems to the agent
// ids shared with the frontend's AgentIcon set.
var terminalAgentByToken = map[string]string{
	"opencode":     "opencode",
	"opencode-cli": "opencode",
	"opencode-ai":  "opencode",
	"opencode-pty": "opencode",

	"claude":           "claudecode",
	"claude-code":      "claudecode",
	"claudecode":       "claudecode",
	"claude-agent-acp": "claudecode",

	"codex":     "codex",
	"codex-cli": "codex",
	"codex-acp": "codex",

	"cursor":       "cursor",
	"cursor-agent": "cursor",

	"gemini":     "geminicli",
	"gemini-cli": "geminicli",
	"geminicli":  "geminicli",

	"amp":     "amp",
	"amp-cli": "amp",

	"goose":        "goose",
	"openhands":    "openhands",
	"kilocode":     "kilocode",
	"kilocode-cli": "kilocode",
	"kilo":         "kilocode",
	"cline":        "cline",
	"roocode":      "roocode",
	"roo":          "roocode",
	"trae":         "trae",
	"trae-cli":     "trae",
	"qoder":        "qoder",
	"qoder-cli":    "qoder",
	"qodercli":     "qoder",
	"kiro":         "kiro",
	"kiro-cli":     "kiro",
	"junie":        "junie",
	"hermes":       "hermesagent",
	"hermes-agent": "hermesagent",
}

var terminalAgentWrappers = map[string]bool{
	"npx": true, "pnpx": true, "bunx": true,
	"npm": true, "pnpm": true, "yarn": true,
	"node": true, "bun": true, "deno": true,
	"uv": true, "uvx": true, "python": true, "python3": true, "py": true,
}

func terminalAgentFromToken(token string) string {
	token = strings.TrimSpace(token)
	if token == "" {
		return ""
	}
	token = strings.Trim(token, `"'`)
	if token == "" || token == "&" || token == "." {
		return ""
	}
	if strings.ContainsAny(token, `\/`) {
		token = filepath.Base(strings.ReplaceAll(token, `\`, "/"))
	}
	token = strings.ToLower(token)
	for _, ext := range []string{".exe", ".cmd", ".bat", ".ps1", ".js", ".mjs", ".cjs"} {
		token = strings.TrimSuffix(token, ext)
	}
	// npm scoped packages like @openai/codex or @anthropic-ai/claude-code.
	if idx := strings.LastIndexAny(token, "@/"); idx >= 0 && idx < len(token)-1 {
		token = token[idx+1:]
	}
	return terminalAgentByToken[token]
}

// terminalAgentFromExe recognises agent processes by executable name.
func terminalAgentFromExe(name string) string {
	name = strings.TrimSpace(strings.ToLower(name))
	name = strings.TrimSuffix(name, ".exe")
	return terminalAgentByToken[name]
}

// terminalAgentCommandID extracts a known agent CLI from a command line typed
// at the shell prompt. Used when an agent is started through a node wrapper so
// the process tree only shows node.exe.
func terminalAgentCommandID(line string) string {
	line = strings.TrimSpace(line)
	if line == "" {
		return ""
	}
	var tokens []string
	var cur strings.Builder
	var quote rune
	flush := func() {
		if cur.Len() > 0 {
			tokens = append(tokens, cur.String())
			cur.Reset()
		}
	}
	for _, r := range line {
		if quote != 0 {
			if r == quote {
				quote = 0
			} else {
				cur.WriteRune(r)
			}
			continue
		}
		if r == '\'' || r == '"' {
			flush()
			quote = r
			continue
		}
		if r == ' ' || r == '\t' || r == ';' || r == '|' || r == '&' {
			flush()
			continue
		}
		cur.WriteRune(r)
	}
	flush()
	for _, token := range tokens {
		clean := strings.TrimSpace(token)
		if clean == "" || clean == "&" {
			continue
		}
		if strings.HasPrefix(clean, "-") {
			continue
		}
		base := strings.ToLower(filepath.Base(strings.ReplaceAll(clean, `\`, "/")))
		if terminalAgentWrappers[base] {
			continue
		}
		if id := terminalAgentFromToken(clean); id != "" {
			return id
		}
		// The first real command was not an agent CLI; don't scan its args.
		return ""
	}
	return ""
}
