package main

import (
	"sync"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"
)

// 把保存的窗口状态接到 Wails 窗口上。
//
// 关键点：不能在 WindowClosing 里读窗口。
// Wails 对关闭事件的处理是「先 emit 事件，再在另一个 goroutine 里销毁窗口」，
// 而我们的监听器也在独立 goroutine 里跑 —— 等它醒来调 Size()，
// 窗口已经 markAsDestroyed，Size() 直接返回 (0,0)，存下去就是一堆零。
//
// 所以改成「活着的时候一直记，关闭时不读窗口只落盘」：
// 拖动 / 调整大小结束就更新内存里的值，关闭时把最后那份写文件。
// 这样关闭回调不需要碰窗口，也就不存在和销毁流程抢时序的问题。

// minimizedSentinel 是 Windows 表示「窗口已最小化」的哨兵坐标。
//
// 最小化时系统把窗口挪到 (-32000, -32000)（物理像素），这不是用户选的位置。
// 它比任何真实的多屏坐标都小，所以用「小于这个值就当无效」做判定，
// 不需要精确等于 —— 不同 DPI 下 Wails 报回来的是 -32000 除以缩放，
// 比如 150% 时是 -21333，仍远小于这个阈值。
const minimizedSentinel = -20000

// windowKeeper 持有窗口的最新状态。
type windowKeeper struct {
	store *windowStore
	// state 是内存中的最新值，事件回调里更新。
	mu    sync.Mutex
	state windowState
	// app 用来查询屏幕，做位置越界校验。
	app *application.App
	// savedAt 用于节流：拖动过程中 DidResize 每秒触发几十次，
	// 每次都写盘既慢又伤盘。拖动结束后 250ms 内没有新事件才落盘。
	saveTimer *time.Timer
}

// initialOptions 用保存的状态填充窗口选项。
// 没存过、或存的位置已经不在任何屏幕内，就退回默认尺寸并居中。
func (k *windowKeeper) initialOptions() (width, height int, pos application.WindowStartPosition, x, y int, startState application.WindowState) {
	st := k.store.load()
	if st == nil {
		return defaultWindowWidth, defaultWindowHeight, application.WindowCentered, 0, 0, application.WindowStateNormal
	}

	k.state = *st
	width, height = st.Width, st.Height
	// 尺寸不合理时只退回那一维，不要因为一个坏字段把整个窗口重置。
	if width < 400 {
		width = defaultWindowWidth
	}
	if height < 300 {
		height = defaultWindowHeight
	}

	// 最大化交给 StartState：在创建时就带上，窗口第一帧就是最大化的，
	// 不会先闪一下小窗口再撑开。
	if st.Maximised {
		return width, height, application.WindowCentered, 0, 0, application.WindowStateMaximised
	}

	// 位置只在「存过、且标题栏仍落在某块屏幕的工作区内」时才采用。
	// 拔掉副屏后再打开应用，窗口会跑到屏幕外看不见 —— 这是最典型的坑。
	// 这里同时挡掉历史遗留的坏值：早期版本会把最小化哨兵坐标
	// (-32000 物理像素) 存成真实位置，读到时必须当作没存过。
	if st.HasPos && st.X > minimizedSentinel && st.Y > minimizedSentinel && k.positionVisible(st.X, st.Y) {
		return width, height, application.WindowXY, st.X, st.Y, application.WindowStateNormal
	}
	return width, height, application.WindowCentered, 0, 0, application.WindowStateNormal
}

// positionVisible 判断标题栏左端是否还落在某块屏幕的工作区内。
//
// 只校验标题栏那一小条，而不是整个窗口：用户把窗口拖到只露一半是常见操作，
// 整窗校验会把它强行拉回来。只要标题栏还能点到，窗口就能被拖动，就算可见。
func (k *windowKeeper) positionVisible(x, y int) bool {
	if k.app == nil {
		return true
	}
	screens := k.app.Screen.GetAll()
	if len(screens) == 0 {
		// 拿不到屏幕信息（很早期的启动阶段），保守地认为可以恢复。
		return true
	}
	// 探测点取标题栏靠左的位置，避开右侧的窗口按钮区。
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

// attach 挂上事件监听。窗口活着时记录，关闭时落盘。
func (k *windowKeeper) attach(win *application.WebviewWindow) {
	// 拖动结束 / 调整大小：窗口这时一定还活着，可以安全读尺寸。
	// DidResize 在拖动过程中持续触发，但节流后只在停下来时写一次盘。
	for _, ev := range []events.WindowEventType{
		events.Common.WindowDidResize,
		events.Common.WindowDidMove,
	} {
		win.OnWindowEvent(ev, func(*application.WindowEvent) {
			k.capture(win)
		})
	}

	// 最大化状态变化：只记标志位。
	win.OnWindowEvent(events.Common.WindowMaximise, func(*application.WindowEvent) {
		k.setMaximised(true)
	})
	win.OnWindowEvent(events.Common.WindowUnMaximise, func(*application.WindowEvent) {
		k.setMaximised(false)
		// 还原后尺寸回到普通状态，补记一次
		k.capture(win)
	})

	// 关闭：只落盘，不碰窗口。
	win.OnWindowEvent(events.Common.WindowClosing, func(*application.WindowEvent) {
		k.flush()
	})
}

// capture 读当前尺寸与位置写进内存，并安排一次延迟落盘。
func (k *windowKeeper) capture(win *application.WebviewWindow) {
	// 最大化 / 全屏时读到的是铺满屏幕的尺寸，存下来会污染「普通窗口」的尺寸，
	// 下次还原就变成一个恰好铺满屏幕的普通窗口。
	//
	// 最小化更要单独排除：Windows 在最小化时会把窗口挪到 (-32000, -32000)，
	// 那是「已最小化」的哨兵坐标，不是真实位置。一旦存进去，下次启动
	// 就会按它恢复 —— 窗口落在屏幕外，任务栏有图标但点不出来。
	// 这个坑真的踩过：一次最小化后关闭，配置里留下了 x/y = -21333。
	if win.IsMinimised() || win.IsMaximised() || win.IsFullscreen() {
		return
	}
	w, h := win.Size()
	if w <= 0 || h <= 0 {
		return
	}
	x, y := win.Position()
	// 双保险：即使 IsMinimised() 在某些时序下读不到，坐标本身也能认出来。
	// 最小化哨兵是 -32000 物理像素，按 150% 缩放是 -21333。
	if x <= minimizedSentinel || y <= minimizedSentinel {
		return
	}

	k.mu.Lock()
	k.state.Width, k.state.Height = w, h
	// (0,0) 通常是「还没定位」的占位值，别把它当成真实位置存下来。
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

// scheduleSave 把落盘推迟到「安静下来」之后。
// 拖动过程中每秒几十次事件，每次都写文件是浪费；
// 停下来 250ms 后再写一次就够，关闭时还会再兜底 flush 一次。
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

// flush 立刻落盘，用于关闭前。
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
