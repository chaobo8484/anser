package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
)

// Registry of coding agents.
//
// The selector at the top of the Build page (opencode / Claude Code / Codex / Cursor) used to be
// a static list hardcoded in the frontend; the selection was only written into assistant-ui's modelContext
// and never reached Go -- so whichever agent was selected, the backend always launched `opencode acp`.
//
// Here, "how to launch an agent" becomes data: each agent maps to an ACP bridge
// process (`opencode acp` / `claude-agent-acp` / `codex-acp`). ACP is a unified
// protocol, so sessions, streaming events, permission requests, and history replay need no changes --
// only the command line and id differ.

// AgentInfo is an agent record exposed to the frontend.
type AgentInfo struct {
	// ID is the stable identifier used by the frontend for selection and for SetAgent.
	ID string `json:"id"`
	// Name is the human-readable name.
	Name string `json:"name"`
	// Available reports whether the agent can actually be launched on this machine (false when the bridge process is not installed).
	Available bool `json:"available"`
	// Version is the locally installed Agent / CLI version (empty string if detection fails).
	Version string `json:"version"`
	// Command is the actual command line that will run, useful for troubleshooting.
	Command string `json:"command"`
}

// agentSpec describes how to launch an agent.
type agentSpec struct {
	id   string
	name string
	// bin is the executable name (resolved via PATH).
	bin string
	// args are the arguments for starting the ACP server.
	args []string
	// pkg is the npm package name; if bin is not found, fall back to `node <pkg>/dist/index.js`.
	pkg string
	// entry is the entry file inside pkg (relative to the package root).
	entry string
	// resolve is a custom resolver that takes precedence over the generic rules above.
	// Used for opencode: it has its own .cmd shim resolution logic.
	resolve func() (bin string, args []string, ok bool)
}

// agentSpecs is the built-in agent list; its order is the UI order.
//
// Why opencode comes first: it is the default and the only one that needs no extra ACP
// bridge -- `opencode acp` is a built-in subcommand.
var agentSpecs = []agentSpec{
	{
		id:   "opencode",
		name: "OpenCode",
		bin:  "opencode",
		args: []string{"acp"},
		// opencode is the only one with a built-in ACP subcommand; reuse the existing resolver --
		// it follows the npm .cmd shim to find the real opencode.exe.
		resolve: func() (string, []string, bool) {
			return resolveOpenCodeBinary(), []string{"acp"}, true
		},
	},
	{
		id:    "claudecode",
		name:  "Claude Code",
		bin:   "claude-agent-acp",
		pkg:   "@agentclientprotocol/claude-agent-acp",
		entry: "dist/index.js",
	},
	{
		id:    "codex",
		name:  "Codex",
		bin:   "codex-acp",
		pkg:   "@agentclientprotocol/codex-acp",
		entry: "dist/index.js",
	},
}

// agentByID returns the spec for id, or nil if not found.
func agentByID(id string) *agentSpec {
	id = strings.TrimSpace(strings.ToLower(id))
	for i := range agentSpecs {
		if agentSpecs[i].id == id {
			return &agentSpecs[i]
		}
	}
	return nil
}

// defaultAgentID is the default agent when none has been chosen.
const defaultAgentID = "opencode"

// resolveAgentCommand computes the full command line to launch an agent.
//
// Why this is convoluted: on Windows, npm global installs are .cmd / .ps1
// shims, not exes. Directly exec'ing that .cmd goes through cmd.exe, and cmd.exe
// loses cmd.Dir semantics -- in testing, agent file writes landed in the install directory,
// not the worktree we specified. So prefer locating the real entry point:
//
//  1. PATH has an .exe -> use it directly (fastest, and the norm on Linux/macOS)
//  2. npm shim found -> follow it to node + the package's index.js, launch node directly
//  3. Neither found -> return empty, meaning the agent is unavailable
func resolveAgentCommand(spec *agentSpec) (bin string, args []string, ok bool) {
	if spec == nil {
		return "", nil, false
	}

	// 0. Custom resolver (opencode uses its own shim handling).
	if spec.resolve != nil {
		return spec.resolve()
	}

	// 1. Directly executable (including .exe).
	if p, err := exec.LookPath(spec.bin); err == nil {
		lower := strings.ToLower(p)
		if !strings.HasSuffix(lower, ".cmd") && !strings.HasSuffix(lower, ".ps1") && !strings.HasSuffix(lower, ".bat") {
			return p, append([]string{}, spec.args...), true
		}
	}

	// 2. npm shim -> node + package entry.
	if spec.pkg != "" {
		if root := npmGlobalRoot(); root != "" {
			entry := filepath.Join(root, filepath.FromSlash(spec.pkg), filepath.FromSlash(spec.entry))
			if _, err := os.Stat(entry); err == nil {
				if node := resolveNodeBinary(); node != "" {
					return node, append([]string{entry}, spec.args...), true
				}
			}
		}
	}

	// 3. Shim exists but no usable node entry: fall back to letting the system resolve it.
	//    This path behaves poorly on Windows (see above), but it is better than
	//    "completely unusable" and covers machines where npm installs an exe.
	if p, err := exec.LookPath(spec.bin); err == nil {
		return p, append([]string{}, spec.args...), true
	}
	return "", nil, false
}

// npmGlobalRoot returns the npm global node_modules directory.
//
// Ask npm itself first (most accurate); on failure, guess common platform locations. Cached:
// this value does not change during a run, and `npm root -g` takes 300ms+.
var (
	npmRootOnce  sync.Once
	npmRootValue string
)

func npmGlobalRoot() string {
	npmRootOnce.Do(func() {
		/* Must hideWindow: npm on Windows is npm.cmd, launched via cmd.exe.
		 * A GUI app (-H windowsgui) has no console, so the child process gets a new one --
		 * without this, entering the Build page (ListAgents -> here) flashes a black
		 * window; observed in testing. */
		npm := exec.Command("npm", "root", "-g")
		hideWindow(npm)
		if out, err := npm.Output(); err == nil {
			p := strings.TrimSpace(string(out))
			if p != "" {
				npmRootValue = p
				return
			}
		}
		// Fallback: when npm is not in PATH, guess default install locations.
		if home, err := os.UserHomeDir(); err == nil {
			candidates := []string{
				filepath.Join(home, ".npm-global", "lib", "node_modules"),
				filepath.Join(home, ".local", "lib", "node_modules"),
				filepath.Join(home, "node_modules"),
				"/opt/homebrew/lib/node_modules",
				"/usr/local/lib/node_modules",
				"/usr/lib/node_modules",
			}
			if runtime.GOOS == "windows" {
				candidates = append([]string{
					filepath.Join(home, "AppData", "Roaming", "npm", "node_modules"),
				}, candidates...)
			}
			for _, c := range candidates {
				if _, err := os.Stat(c); err == nil {
					npmRootValue = c
					return
				}
			}
		}
	})
	return npmRootValue
}

// resolveNodeBinary finds node.
//
// Found separately instead of exec "node": on Windows, node may also be only a .cmd shim,
// and we need the one that can be passed directly to StartProcess.
func resolveNodeBinary() string {
	if p, err := exec.LookPath("node"); err == nil {
		lower := strings.ToLower(p)
		if !strings.HasSuffix(lower, ".cmd") && !strings.HasSuffix(lower, ".ps1") {
			return p
		}
	}
	// On Windows, node.exe is usually next to the npm shim.
	if runtime.GOOS == "windows" {
		for _, dir := range strings.Split(os.Getenv("PATH"), string(os.PathListSeparator)) {
			c := filepath.Join(dir, "node.exe")
			if _, err := os.Stat(c); err == nil {
				return c
			}
		}
	}
	return ""
}

// agentCommandString joins the command line into one line for UI display and logs.
func agentCommandString(bin string, args []string) string {
	if bin == "" {
		return ""
	}
	return strings.Join(append([]string{bin}, args...), " ")
}

// ListAgents returns the agents available on this machine.
//
// The order comes from agentOrder saved in settings (the first item is the preferred agent);
// when never reordered, the built-in order is kept. Available is the result of real detection, not a guess:
// the frontend uses it to disable uninstalled entries, since clicking an agent that cannot start only yields a cryptic ACP error.
func (c *ChatService) ListAgents() []AgentInfo {
	c.mu.Lock()
	order := normalizeAgentOrder(c.agentOrder)
	c.mu.Unlock()

	out := make([]AgentInfo, 0, len(order))
	for _, id := range order {
		spec := agentByID(id)
		if spec == nil {
			continue
		}
		bin, args, ok := resolveAgentCommand(spec)
		version := ""
		if ok {
			version = agentVersionFor(spec)
		}
		out = append(out, AgentInfo{
			ID:        spec.id,
			Name:      spec.name,
			Available: ok,
			Version:   version,
			Command:   agentCommandString(bin, args),
		})
	}
	return out
}

// SetAgent switches the agent used for the conversation.
//
// Invalidates the current session: an ACP session belongs to one bridge process, and switching agents means switching processes.
// An empty string resets to the default.
func (c *ChatService) SetAgent(id string) error {
	id = strings.TrimSpace(strings.ToLower(id))
	if id == "" {
		id = defaultAgentID
	}
	spec := agentByID(id)
	if spec == nil {
		return errUnknownAgent(id)
	}
	if _, _, ok := resolveAgentCommand(spec); !ok {
		return errAgentUnavailable(spec.name)
	}
	c.mu.Lock()
	// Save the old agent's model / effort first, then switch to the new agent and restore its last selection.
	// Existing sessions keep their ACP processes running; the next time a message is sent in a session,
	// ensureSession detects the agent mismatch and rebuilds only that session.
	c.switchAgentLocked(id)
	agent := c.agent
	// The query connection also belongs to the previous agent process and must be invalidated too.
	oldQuery := c.queryClient
	c.queryClient = nil
	c.queryDir = ""
	c.persistSelectionLocked()
	c.mu.Unlock()

	if oldQuery != nil {
		_ = oldQuery.Close()
	}
	// After switching agents, read the context window from the new agent's model catalog.
	warmModelContextLimits(agent)
	return nil
}

// Agent returns the current agent id.
func (c *ChatService) Agent() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.agent == "" {
		return defaultAgentID
	}
	return c.agent
}

// WorkDir returns the current working directory.
func (c *ChatService) WorkDir() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.workdir
}

// errUnknownAgent / errAgentUnavailable use plain errors and need no extra type --
// the frontend only displays err.Error().
type agentError string

func (e agentError) Error() string { return string(e) }

func errUnknownAgent(id string) error {
	return agentError("未知的 agent: " + id)
}

func errAgentUnavailable(name string) error {
	return agentError(name + " 未安装：找不到它的 ACP 桥进程（claude-agent-acp / codex-acp）。")
}
