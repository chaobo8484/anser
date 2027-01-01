package main

import (
	"sync"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"
)

// Wires the saved window state into the Wails window.
//
// Key point: the window must not be read inside WindowClosing.
// Wails handles close events by emitting the event first and then destroying the window in another goroutine,
// while our listener also runs in its own goroutine -- by the time it wakes up and calls Size(),
// the window is already markAsDestroyed and Size() returns (0,0), saving a bunch of zeros.
//
// So instead we keep recording while the window is alive, and on close only persist without reading the window:
// update in-memory values when drag / resize ends, and write the last set to disk on close.
// This way the close callback never touches the window and cannot race with destruction.

// minimizedSentinel is the sentinel coordinate Windows uses to mean "the window is minimized".
//
// When minimized the system moves the window to (-32000, -32000) (physical pixels), which is not a user-chosen position.
// It is smaller than any real multi-monitor coordinate, so we treat "less than this value" as invalid,
// without needing exact equality -- depending on DPI Wails reports -32000 divided by the scale,
// e.g. -21333 at 150%, still far below this threshold.
const minimizedSentinel = -20000

// windowKeeper holds the latest window state.
type windowKeeper struct {
	store *windowStore
	// state is the latest in-memory value, updated by event callbacks.
	mu    sync.Mutex
	state windowState
	// app is used to query screens for position bounds checks.
	app *application.App
	// savedAt is used for throttling: DidResize fires dozens of times per second while dragging,
	// and writing to disk every time is slow and wears the disk. Save only when no new events arrive for 250ms after dragging stops.
	saveTimer *time.Timer
}

// initialOptions fills window options from saved state.
// If nothing was saved, or the saved position is no longer on any screen, fall back to the default size and center.
func (k *windowKeeper) initialOptions() (width, height int, pos application.WindowStartPosition, x, y int, startState application.WindowState) {
	st := k.store.load()
	if st == nil {
		return defaultWindowWidth, defaultWindowHeight, application.WindowCentered, 0, 0, application.WindowStateNormal
	}

	k.state = *st
	width, height = st.Width, st.Height
	// Clamp unreasonable or sub-minimum sizes to a safe lower bound so old config
	// cannot restore a tiny window in the first render.
	if width < minWindowWidth {
		width = minWindowWidth
	}
	if height < minWindowHeight {
		height = minWindowHeight
	}

	// Maximized state goes through StartState: applied at creation so the very first frame is maximized,
	// without flashing a small window first and then expanding.
	if st.Maximised {
		return width, height, application.WindowCentered, 0, 0, application.WindowStateMaximised
	}

	// Only use the position if it was saved AND the title bar still falls inside some screen's work area.
	// After unplugging a secondary monitor and reopening the app, the window can end up off-screen -- the classic pitfall.
	// Also reject legacy bad values here: early versions saved the minimized sentinel coordinate
	// (-32000 physical pixels) as a real position, which must be treated as unsaved when read.
	if st.HasPos && st.X > minimizedSentinel && st.Y > minimizedSentinel && k.positionVisible(st.X, st.Y) {
		return width, height, application.WindowXY, st.X, st.Y, application.WindowStateNormal
	}
	return width, height, application.WindowCentered, 0, 0, application.WindowStateNormal
}

// positionVisible checks whether the left end of the title bar still falls inside some screen's work area.
//
// It only checks that small strip of the title bar, not the whole window: dragging a window until it is half off-screen is common,
// and a whole-window check would force it back. As long as the title bar is clickable, the window can be dragged and counts as visible.
func (k *windowKeeper) positionVisible(x, y int) bool {
	if k.app == nil {
		return true
	}
	screens := k.app.Screen.GetAll()
	if len(screens) == 0 {
		// Cannot get screen info (very early startup stage); conservatively assume it can be restored.
		return true
	}
	// Probe a point near the left of the title bar, avoiding the window buttons on the right.
	probeX := x + 120
	probeY := y + 12
	for _, s := range screens {
		wa := s.WorkArea
		if probeX >= wa.X && probeX <= wa.X+wa.Width &&
			probeY >= wa.Y && probeY <= wa.Y+wa.Height {
			return true
		}
	}
	return false
}

// attach hooks up event listeners. Records while the window is alive, persists on close.
func (k *windowKeeper) attach(win *application.WebviewWindow) {
	// Drag end / resize: the window is guaranteed alive here, so its size can be read safely.
	// DidResize fires continuously during dragging, but after throttling disk is written only once when it stops.
	for _, ev := range []events.WindowEventType{
		events.Common.WindowDidResize,
		events.Common.WindowDidMove,
	} {
		win.OnWindowEvent(ev, func(*application.WindowEvent) {
			k.capture(win)
		})
	}

	// Maximized state change: only record the flag.
	win.OnWindowEvent(events.Common.WindowMaximise, func(*application.WindowEvent) {
		k.setMaximised(true)
	})
	win.OnWindowEvent(events.Common.WindowUnMaximise, func(*application.WindowEvent) {
		k.setMaximised(false)
		// After restore the size returns to normal state; capture once more.
		k.capture(win)
	})

	// Closing: persist only, do not touch the window.
	win.OnWindowEvent(events.Common.WindowClosing, func(*application.WindowEvent) {
		k.flush()
	})
}

// capture reads the current size and position into memory and schedules a delayed save.
func (k *windowKeeper) capture(win *application.WebviewWindow) {
	// When maximized / fullscreen the size read is the full screen size; saving it would pollute the "normal window" size,
	// and on next restore it becomes a normal window that happens to fill the screen.
	//
	// Minimized must be excluded separately: when minimized Windows moves the window to (-32000, -32000),
	// which is a sentinel coordinate for "minimized", not a real position. Once saved, the next launch
	// restores to it -- the window is off-screen, with a taskbar icon but unclickable.
	// This actually happened: after minimizing and closing once, x/y = -21333 was left in config.
	if win.IsMinimised() || win.IsMaximised() || win.IsFullscreen() {
		return
	}
	w, h := win.Size()
	if w <= 0 || h <= 0 {
		return
	}
	x, y := win.Position()
	// Belt and suspenders: even if IsMinimised() fails to report in some timing, the coordinates themselves give it away.
	// The minimized sentinel is -32000 physical pixels, or -21333 at 150% scaling.
	if x <= minimizedSentinel || y <= minimizedSentinel {
		return
	}

	k.mu.Lock()
	k.state.Width, k.state.Height = w, h
	// (0,0) is usually a placeholder for "not positioned yet"; don't save it as a real position.
	if x != 0 || y != 0 {
		k.state.X, k.state.Y, k.state.HasPos = x, y, true
	}
	k.state.Maximised = false
	k.mu.Unlock()

	k.scheduleSave()
}

func (k *windowKeeper) setMaximised(v bool) {
	k.mu.Lock()
	k.state.Maximised = v
	k.mu.Unlock()
	k.scheduleSave()
}

// scheduleSave defers persisting until things "quiet down".
// Dragging emits dozens of events per second; writing the file every time is wasteful.
// Writing once after 250ms of quiet is enough, and flush still makes a final pass on close.
func (k *windowKeeper) scheduleSave() {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.saveTimer != nil {
		k.saveTimer.Stop()
	}
	k.saveTimer = time.AfterFunc(250*time.Millisecond, func() {
		k.mu.Lock()
		st := k.state
		k.mu.Unlock()
		k.store.save(st)
	})
}

// flush persists immediately, used before closing.
func (k *windowKeeper) flush() {
	k.mu.Lock()
	if k.saveTimer != nil {
		k.saveTimer.Stop()
		k.saveTimer = nil
	}
	st := k.state
	k.mu.Unlock()
	k.store.save(st)
}
