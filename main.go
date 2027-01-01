package main

import (
	"embed"
	"log"
	"sync/atomic"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"
)

// Build artifacts under frontend/dist are embedded into the binary.
//
//go:embed all:frontend/dist
var assets embed.FS

// mainWin is the primary app window, used by services such as opening the
// native Wails DevTools window.
var mainWin atomic.Pointer[application.WebviewWindow]

func main() {
	// Window state must be read before creating the window, while the frontend
	// is not running yet, so it cannot live in localStorage or a frontend service.
	keeper := &windowKeeper{store: newWindowStore()}

	// The crew service must hold the instance reference here: the gateway shares
	// the same instance, otherwise runs started over HTTP would not appear in the UI's project list.
	crew := NewCrewService()

	// The chat service holds the long-lived ACP session (an opencode subprocess).
	// Keep a reference: close it explicitly on exit, otherwise orphan processes remain.
	chat := NewChatService()

	/* Workspace: which directory agents work in.
	 *
	 * Must be created after both chat and crew — its constructor aligns the two
	 * services to the same directory. Previously chat and crew each managed their
	 * own workdir, so changing it in settings affected crew while chat stayed in the install directory. */
	workspace := NewWorkspaceService(chat, crew)

	// Built-in canvas terminals: real PTY sessions streamed to xterm.js.
	terminals := NewTerminalService()

	// Single-instance lock: after closing the window, Anser stays in the tray, so launching
	// again from the desktop/Start menu must not start a second process competing for the same
	// WebView2 user data directory (otherwise WebView2 controller creation fails and the app
	// crashes on launch); instead bring the existing window to the front.
	app := application.New(application.Options{
		Name:        "Anser",
		Description: "Anser desktop app",
		SingleInstance: &application.SingleInstanceOptions{
			UniqueID: "com.anser.app",
			OnSecondInstanceLaunch: func(_ application.SecondInstanceData) {
				if w := mainWin.Load(); w != nil {
					w.Show()
					w.UnMinimise()
					w.Focus()
				}
			},
		},
		Services: []application.Service{
			application.NewService(&AppService{}),
			application.NewService(crew),
			application.NewService(chat),
			application.NewService(workspace),
			application.NewService(terminals),
			application.NewService(&WebPreviewService{}),
		},
		Assets: application.AssetOptions{
			Handler: application.AssetFileServerFS(assets),
		},
		Mac: application.MacOptions{
			// Closing the window does not quit: the main window hides to the tray, and Crew / ACP sessions keep running.
			// Actual quit goes through "Quit Anser" in the tray menu (see tray.go).
			ApplicationShouldTerminateAfterLastWindowClosed: false,
		},
		Windows: application.WindowsOptions{
			// Same as above: do not end the process when the last window is hidden.
			DisableQuitOnLastWindowClosed: true,
			// Setting WAILS_DEBUG_PORT opens a CDP debug port; then connect via
			// http://127.0.0.1:<port> in a browser or chrome://inspect.
			// Off by default to avoid leaving an open port in production.
			AdditionalBrowserArgs: debugArgs(),
		},
		Linux: application.LinuxOptions{
			DisableQuitOnLastWindowClosed: true,
		},
	})

	// Screen info is only available after the app is created; bounds checks need it.
	keeper.app = app
	// Background goroutines need a global handle to emit events.
	appRef = app

	/* Load the persisted agent model catalog into memory.
	 *
	 * Must run before WarmUp: WarmUp pre-warms three agents concurrently, and restoring the cache
	 * first lets them all hit the cache without starting a process — otherwise every restart has
	 * to probe again (Codex alone takes 16 seconds). */
	restoreCatalogCache()

	/* Pre-warm the chat page's query connection and model catalog, but wait until the first
	 * window has rendered.
	 *
	 * Previously this was called right before app.Run: WarmUp would spawn opencode processes and
	 * model probes for three agents (Claude, Codex) concurrently, competing with WebView2 window
	 * initialization. Measured Crew first paint (from process start to CrewSnapshot returning)
	 * was dragged from ~2.4s to 2.8–3.5s. Moving warm-up to a background timer 4 seconds later
	 * stops it competing with first paint, and by the time the user really opens Build, warm-up
	 * is already done. */
	time.AfterFunc(4*time.Second, chat.WarmUp)

	// Restore the size and position from last close; if none, use default size and center.
	width, height, startPos, posX, posY, startState := keeper.initialOptions()

	win := app.Window.NewWithOptions(application.WebviewWindowOptions{
		Title:            "Anser",
		Width:            width,
		Height:           height,
		InitialPosition:  startPos,
		X:                posX,
		Y:                posY,
		MinWidth:         minWindowWidth,
		MinHeight:        minWindowHeight,
		StartState:       startState,
		BackgroundColour: application.NewRGB(255, 255, 255),
		URL:              "/",
		// Frameless: the system title bar (icon + text + three buttons) is removed entirely,
		// and the frontend draws its own window controls in the top-right corner.
		Frameless: true,
		Windows: application.WindowsWindow{
			Theme: application.Light,
			// Keep OS-drawn rounded corners and shadow so the frameless window is not a harsh rectangle.
			DisableFramelessWindowDecorations: false,
			// Enable CSS app-region: drag so the frontend-drawn title bar can drag the window.
			NonClientRegionSupport: true,
		},
		// DevTools availability is decided at compile time by build tags:
		// must build with DEVTOOLS=true (see build/windows/Taskfile.yml).
		// Without that tag, Wails compiles webview_window_windows_production.go,
		// where enableDevTools is hard-coded to return false, so this field and the shortcuts below have no effect.
		DevToolsEnabled: true,
	})
	mainWin.Store(win)

	// Attach size/position tracking and persist on close.
	keeper.attach(win)

	// Tray + "close window without quitting": the close button only hides the window; Crew / ACP sessions keep running.
	setupBackgroundMode(app, win, keeper)

	// Anser's own DevTools use Wails' default separate native DevTools window.
	// F12 is routed by the frontend so it only targets the attached page
	// DevTools while operating a web node and opens the app DevTools otherwise;
	// Ctrl+Shift+I always opens the native app DevTools window.
	app.KeyBinding.Add("Ctrl+Shift+I", func(w application.Window) {
		w.OpenDevTools()
	})

	// Close ACP sessions and terminals before exit so subprocesses do not outlive the app.
	defer func() {
		// Close ACP sessions. Otherwise opencode subprocesses outlive the main window,
		// leaving a pile of leftovers in Task Manager.
		chat.Close()
		terminals.CloseAll()
		flushWebCookies()
	}()

	if err := app.Run(); err != nil {
		log.Fatal(err)
	}
}

// debugArgs configures the WebView2 browser for the in-canvas DevTools panel:
// a loopback CDP port is chosen automatically (or taken from WAILS_DEBUG_PORT)
// and the local proxy origin is allowed to connect to it.
func debugArgs() []string {
	return webDevToolsBrowserArgs()
}
