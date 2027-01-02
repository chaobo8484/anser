# Anser

Anser is a local-first desktop workspace that brings coding agents, an infinite canvas, terminals, and a real browser together in one native window.

Built with **Wails v3**, **Go**, and **React + TypeScript**. The Go backend owns sessions, terminals, workspaces, and the local web proxy; the frontend bundle is embedded into the single executable with `//go:embed`.

## Contents

- [Features](#features)
- [Quick Start](#quick-start)
- [Architecture](#architecture)
- [Canvas](#canvas)
- [Agents and Crew](#agents-and-crew)
- [Development](#development)
- [Security](#security)
- [Contributing](#contributing)
- [Documentation](#documentation)

## Features

### Infinite Canvas

- Text titles, Markdown notes, images, videos, web pages, terminals, and workspace frames on one zoomable canvas
- Smooth pan/zoom with pixel-aligned rendering, hit-testing, marquee selection, guides, snap alignment, undo/redo, and clipboard support
- Web nodes rendered in iframes through a local Go proxy, with real cookies, tab management, page hibernation, and official Chromium DevTools
- Built-in PTY terminals rendered with xterm.js; URLs in terminal output open as web nodes on the canvas
- Canvas settings for grid, guides, quick-create on double-click, interaction hints, radius, toolbar docking, and custom canvas color
- Light/dark semantic color tokens, high-DPI alignment, and bilingual UI (English / 简体中文)

### Coding Agents

- **Build** workspace using the Agent Client Protocol (ACP)
- Built-in detection for **OpenCode**, **Claude Code**, and **Codex**
- Dynamic model and reasoning-effort discovery with per-agent selection memory
- Streaming text, thinking, tool calls, usage, cancellation, and session history replay
- Workspace bar shared by Build and Crew
- **Intelligent UI** blocks rendered as safe, whitelisted interactive components

### Crew Orchestration

- Goal decomposition into a DAG of agent tasks with isolated git worktrees
- Artifact-based handoff contracts (`Needs` / `Produces` / `Notes`), verify gates, and controlled parallelism
- Optional agent conflict resolution with conflict-marker, survival, and verification checks
- Automatic merge into an isolated branch; user decides whether to accept or discard
- Local HTTP gateway for starting and observing runs

### Settings and Desktop Integration

- Frameless native window with a custom title bar and sidebar toggle
- Light / dark / system theme, UI scale, and language
- Chrome profile cookie import for the canvas browser (experimental, manual sync only)
- Startup page preference, launch at login, and automatic update checks
- Single-instance lock and tray behavior; closing the window keeps background work alive

## Quick Start

### Requirements

| Dependency | Version | Notes |
| --- | --- | --- |
| Go | 1.26+ | Backend and embedded frontend |
| Wails CLI | v3.1.0 | `go install github.com/wailsapp/wails/v3/cmd/wails3@v3.1.0` |
| Task | 3.x | `go install github.com/go-task/task/v3/cmd/task@latest` |
| Node / pnpm | 24 / 10 | Frontend build (`PACKAGE_MANAGER=pnpm`) |
| WebView2 Runtime | Latest | Required on Windows |

Windows does not require gcc or Visual Studio: Wails uses WebView2 and Go runs with `CGO_ENABLED=0`. To chat with agents, install at least one supported agent CLI on your machine.

### Commands

```bash
pnpm --dir frontend install --frozen-lockfile
pnpm --dir frontend build        # creates frontend/dist embedded by Go

task dev                         # Vite HMR + Go rebuild/restart
task build                       # build to bin/anser.exe (DEVTOOLS=true on Windows)
task build DEVTOOLS=false        # production build without DevTools
task run                         # run the built executable
task package                     # package installer (FORMAT=nsis by default)
```

If you only need to verify the Go side after building the frontend:

```bash
go build .
```

## Architecture

### Services

`main.go` registers the Wails services:

| Service | Responsibility |
| --- | --- |
| `AppService` | App/version info, update checks, auto-start, general settings |
| `ChatService` | ACP sessions, agent/model/effort catalogs, chat history, Intelligent UI |
| `CrewService` | Task graph scheduling, worktrees, verification, merge/accept/discard, HTTP gateway |
| `WorkspaceService` | Shared working directory for Chat and Crew, recent workspaces, folder picker |
| `TerminalService` | PTY sessions for canvas terminals |
| `WebPreviewService` | Page metadata, local HTTP/MITM web proxy, cookies, Chrome profile import |

Frontend calls Go through generated bindings in `frontend/bindings/anser/`; Go pushes streaming updates through Wails events (`anser:chat:*`, `anser:crew:update`, and related events). Do not edit generated binding files by hand.

### Project Layout

```text
main.go                     Window, services, embedded frontend, DevTools hotkeys
appservice.go / appupdate.go / autostart_*   App metadata, updates, startup
chatservice.go / acpsession.go / acpclient.go      ACP chat runtime
agentregistry.go / agentmodels.go / agentversion.go  Agent discovery and model catalogs
chat*.go / chathistory*.go  Conversations, history readers, questions, diffs
crew*.go                    Crew DAG runtime, worktrees, verification, gateway, settings
workspace.go                Shared workspace service
terminalservice.go / terminal_agent*.go    Canvas PTY terminals
webproxy.go / webmitm.go / webcookies.go / webpreview.go / webdevtools.go  Web nodes and proxy
frontend/src/
  App.tsx / main.tsx        App entry and root shell
  canvas/                   Infinite canvas, web/terminal/text/media nodes, markdown editor
  chat/                     Build workspace, ACP runtime, model picker, chat history
  crew/                     Crew workspace and Crew UI components
  settings/                 Settings page, appearance, navigation metadata
  shell/                    Sidebar, title bar, navigation, brand, view transitions
  shared/                   UI copy, motion, presence, workspace events, focus memory
  components/               Arc, assistant-ui, and shared UI primitives
  intelligent-ui/           Safe Intelligent UI schema and renderer
  styles/                   Canvas, shared UI, chat, and crew stylesheets
frontend/bindings/anser/    Generated Wails TypeScript bindings
frontend/public/style.css   Shell, settings, navigation, dialogs, themes
build/                      Wails platform build configs, icons, packaging tasks
docs/                       Runtime and design documentation
```

## Canvas

- **Web nodes** stay iframe-based and load through the local Go proxy. On Windows, the default path uses a real-origin MITM proxy so pages see their real origin and cookies work. DevTools is the official Edge/Chromium frontend attached to the selected page and closes with the node.
- **Hibernation** keeps the most recently used web nodes live and freezes idle ones without unloading iframes or reloading. Interacting with a frozen page resumes it immediately.
- **Terminal nodes** stream a real PTY and use xterm.js. URLs in output are clickable and create web nodes in the current canvas/workspace.
- **Text nodes** support rich formatting (`bold`, italic, strikethrough, underline, highlight, color) with Markdown serialization. Formatting preserves the original text selection.
- **Media nodes** store large images/videos in IndexedDB so they survive restarts and keep high-resolution assets sharp on high-DPI displays.
- Canvas settings live in `frontend/src/canvas/canvas-settings.ts` and synchronize through localStorage keys and custom events.

## Agents and Crew

- ACP chat supports OpenCode, Claude Code, and Codex. Model and effort options come from ACP `session/new` config options and are cached by agent.
- Session history is loaded from OpenCode SQLite, Claude JSONL, or ACP `session/load` as available.
- Crew tasks run in isolated worktrees and hand off only artifact files, not full transcripts. See [docs/crew-runtime.md](docs/crew-runtime.md) for the design decisions and invariants.

## Development

### Checks

Run before opening a PR:

```bash
pnpm --dir frontend exec tsc --noEmit
pnpm --dir frontend build
go build .
go vet .
go test -run '^$' .     # compile tests without running them
go test .               # run the Go test suite
```

CI runs the first five checks on pull requests and pushes to `main`.

### DevTools

DevTools availability is decided at compile time by build tags, not a runtime switch. Windows builds default to `DEVTOOLS=true`; production installers should use `task build DEVTOOLS=false`. `F12` and `Ctrl+Shift+I` are bound in `main.go`. For CDP diagnostics, set `WAILS_DEBUG_PORT=9333` and launch the app.

### Local Data

Application data is stored under `os.UserConfigDir()/Anser` (on Windows: `%AppData%\Anser`). This includes window state, workspaces, chat sessions/selection, general settings, and the agent model cache. Crew run artifacts live in the target project under `.anser/runs/<run-id>/`.

### Known Limitations

- Crew runs are in-memory; run state is lost after restarting Anser.
- No built-in role templates for common task graphs yet.
- Crew node retries and interactive conflict iteration are manual.
- Build embeds detection for three agents; additional agents can be added through the agent registry.
- Crew and Build frontend pages are currently kept local-only and excluded from the public repository.
- No automated frontend test suite yet.

## Security

Do not report exploitable vulnerabilities through public issues, pull requests, or discussions. Report them privately through [Security → Report a vulnerability](https://github.com/chaobo8484/anser/security/advisories/new). See [.github/SECURITY.md](.github/SECURITY.md) for scope and reporting requirements.

## Contributing

See [.github/CONTRIBUTING.md](.github/CONTRIBUTING.md) for setup, branch naming, commit rules, and checks. PR creation is currently limited to repository collaborators; community members are welcome to open issues. All commit messages and PR titles must be written in English.

## Documentation

| Path | Contents |
| --- | --- |
| [docs/crew-runtime.md](docs/crew-runtime.md) | Crew design decisions, trade-offs, and implementation notes |
| [docs/m2-design.md](docs/m2-design.md) | Early DAG executor research and design notes |
| [.github/CONTRIBUTING.md](.github/CONTRIBUTING.md) | Contribution workflow and local checks |
| [.github/SECURITY.md](.github/SECURITY.md) | Vulnerability reporting policy and threat model |
