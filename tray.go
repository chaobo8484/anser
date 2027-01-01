package main

import (
	_ "embed"
	"sync/atomic"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"
)

// The tray icon uses the app icon directly: Windows downsizes the PNG to a small icon.
//
//go:embed build/appicon.png
var trayIcon []byte

/* Background persistence.
 *
 * When the user clicks the title-bar close button, do not destroy the window — just hide it:
 * crew runs, ACP sessions and the HTTP gateway all stay alive. The real exit goes through the
 * tray menu's exit item.
 *
 * Why WindowClosing must be intercepted instead of letting the window really close:
 * Wails' Close() marks the window as destroyed and removes it from WindowManager, after which
 * Show() has nothing to show — recovering would require restarting the process, making
 * background persistence pointless. Once Cancel() runs in the hook, Wails' built-in destroy
 * listener never executes. */
type backgroundMode struct {
	app    *application.App
	win    *application.WebviewWindow
	keeper *windowKeeper
	tray   *application.SystemTray
	// quitting distinguishes "user closes the window" from "user really wants to exit": only the
	// latter may destroy the window.
	quitting atomic.Bool
}

// setupBackgroundMode installs close interception and the tray.
func setupBackgroundMode(app *application.App, win *application.WebviewWindow, keeper *windowKeeper) *backgroundMode {
	b := &backgroundMode{app: app, win: win, keeper: keeper}

	win.RegisterHook(events.Common.WindowClosing, func(event *application.WindowEvent) {
		if b.quitting.Load() {
			return
		}
		event.Cancel()
		/* When the hook is cancelled, later listeners do not run, so keeper's own
		 * WindowClosing persistence also does not execute; write the window size manually here. */
		keeper.flush()
		win.Hide()
	})

	menu := app.NewMenu()
	menu.Add("显示主窗口").OnClick(func(*application.Context) {
		b.show()
	})
	menu.AddSeparator()
	menu.Add("退出 Anser").OnClick(func(*application.Context) {
		b.quit()
	})

	b.tray = app.SystemTray.New()
	b.tray.SetIcon(trayIcon)
	b.tray.SetTooltip("Anser")
	b.tray.SetMenu(menu)
	// Left-clicking the tray returns to the window; right-click opens the menu via Wails' default behavior.
	b.tray.OnClick(func() {
		b.show()
	})

	return b
}

// show brings the hidden (or minimized) main window back to the foreground.
func (b *backgroundMode) show() {
	b.win.Show()
	b.win.UnMinimise()
	b.win.Focus()
}

// quit is the real exit: allow close interception first, then destroy the tray, and finally let Wails end the process.
func (b *backgroundMode) quit() {
	b.quitting.Store(true)
	b.keeper.flush()
	if b.tray != nil {
		b.tray.Destroy()
		b.tray = nil
	}
	b.app.Quit()
}
