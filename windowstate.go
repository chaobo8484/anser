package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
)

// 窗口大小与位置的持久化。
//
// 目标：下次打开时回到上次关闭时的尺寸和比例。
//
// 存什么：宽、高、x、y，以及「关闭时是否最大化」。
// 不存什么：最大化的具体尺寸。最大化时 Bounds() 返回的是铺满屏幕后的尺寸，
// 存下来再恢复，窗口会变成一个「恰好铺满」的普通窗口 —— 拖动标题栏
// 反而会把它弹回小尺寸，不是用户预期的那种最大化。
// 所以最大化只存一个布尔值，下次启动时重新走一遍 Maximise()。
//
// 为什么存在用户配置目录而不是仓库或 localStorage：
//   - localStorage 属于 WebView 的数据目录，清缓存会连窗口尺寸一起丢；
//   - 窗口尺寸要在创建窗口之前就读到，那时前端还没跑起来。
//
// 文件损坏、字段缺失、屏幕变少导致位置越界，都退回默认值，
// 绝不让一个坏掉的 JSON 阻止应用启动。

const (
	// windowStateFile 是配置目录下的文件名。
	windowStateFile = "window.json"

	// 首次启动的默认尺寸。
	// 这两个数取自一次实际使用中的窗口（1263×781 DIP），
	// 比 Wails 模板里的 1024×768 更宽一些 —— 三列 crew 卡片并排
	// 需要的宽度就是这么多，再窄就要横向滚动了。
	defaultWindowWidth  = 1263
	defaultWindowHeight = 781
)

// windowState 是要落盘的内容。
// 字段名用小写，因为它是私有格式，不对外暴露。
type windowState struct {
	Width     int  `json:"width"`
	Height    int  `json:"height"`
	X         int  `json:"x"`
	Y         int  `json:"y"`
	HasPos    bool `json:"hasPos"`
	Maximised bool `json:"maximised"`
}

// windowStore 负责读写 window.json。
// 用互斥锁是因为窗口事件在多个 goroutine 里回调，
// 而 Windows 上拖动结束和关闭可能几乎同时发生。
type windowStore struct {
	mu   sync.Mutex
	path string
}

func newWindowStore() *windowStore {
	return &windowStore{path: filepath.Join(configDir(), windowStateFile)}
}

// load 读取上次保存的状态。任何错误都返回 nil，调用方用默认值。
func (s *windowStore) load() *windowState {
	s.mu.Lock()
	defer s.mu.Unlock()

	data, err := os.ReadFile(s.path)
	if err != nil {
		return nil
	}
	var st windowState
	if err := json.Unmarshal(data, &st); err != nil {
		return nil
	}
	// 尺寸明显不合理（文件被改坏、或者旧版本写了个 0），当没存过。
	if st.Width <= 0 || st.Height <= 0 {
		return nil
	}
	return &st
}

// save 原子地写入：先写临时文件再重命名。
// 直接覆盖的话，写到一半崩溃会留下一个截断的 JSON，
// 下次启动就读不出来了。
func (s *windowStore) save(st windowState) {
	s.mu.Lock()
	defer s.mu.Unlock()

	dir := filepath.Dir(s.path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return
	}
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return
	}
	// Windows 上 Rename 不能覆盖已存在的文件，先删掉旧的。
	// 中间的窗口期很短，且最坏情况只是丢一次窗口尺寸，可以接受。
	_ = os.Remove(s.path)
	if err := os.Rename(tmp, s.path); err != nil {
		_ = os.Remove(tmp)
	}
}

// configDir 返回存放配置的目录。
// 优先用系统标准位置（Windows: %AppData%\Anser），
// 取不到就退回当前目录，保证功能不至于完全失效。
func configDir() string {
	base, err := os.UserConfigDir()
	if err != nil || base == "" {
		return "."
	}
	return filepath.Join(base, "Anser")
}
