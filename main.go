package main

import (
	"embed"
	"log"
	"os"

	"github.com/wailsapp/wails/v3/pkg/application"
)

// frontend/dist 下的构建产物会被嵌入到二进制里。
//go:embed all:frontend/dist
var assets embed.FS

func main() {
	// 窗口状态要在创建窗口之前读到，那时前端还没跑起来，
	// 所以不能放在 localStorage 或前端服务里。
	keeper := &windowKeeper{store: newWindowStore()}

	// crew 服务要在这里持有实例引用：网关和它共用同一个实例，
	// 否则通过 HTTP 发起的运行不会出现在界面的项目列表里。
	crew := NewCrewService()

	app := application.New(application.Options{
		Name:        "Anser",
		Description: "Anser desktop app",
		Services: []application.Service{
			application.NewService(&AppService{}),
			application.NewService(crew),
			application.NewService(NewChatService()),
		},
		Assets: application.AssetOptions{
			Handler: application.AssetFileServerFS(assets),
		},
		Mac: application.MacOptions{
			ApplicationShouldTerminateAfterLastWindowClosed: true,
		},
		Windows: application.WindowsOptions{
			// 设 WAILS_DEBUG_PORT 环境变量即可开放 CDP 调试端口，
			// 之后用浏览器打开 http://127.0.0.1:<端口> 或 chrome://inspect 接入。
			// 默认不开启，避免生产环境留下开放端口。
			AdditionalBrowserArgs: debugArgs(),
		},
	})

	// 屏幕信息在 app 建好之后才有，越界校验要用到它。
	keeper.app = app
	// 后台 goroutine 发事件需要全局句柄。
	appRef = app

	// 启动 HTTP 网关。
	//
	// 端口用 0（随机）：固定端口会和用户机器上别的服务撞，
	// 而撞了之后的报错对用户毫无意义。实际地址通过日志和
	// 前端可读的服务暴露出去。
	//
	// 启动失败不阻塞应用：网关是「让外部能触发」的附加能力，
	// 界面本身不依赖它。失败时打日志，用户仍能用界面。
	gateway = NewGateway(crew, "127.0.0.1:0")
	if addr, err := gateway.Start(); err != nil {
		log.Printf("HTTP 网关未启动: %v", err)
		gateway = nil
	} else {
		log.Printf("HTTP 网关已启动: %s", addr)
	}

	// 恢复上次关闭时的尺寸与位置；没有记录时用默认尺寸居中。
	width, height, startPos, posX, posY, startState := keeper.initialOptions()

	win := app.Window.NewWithOptions(application.WebviewWindowOptions{
		Title:            "Anser",
		Width:            width,
		Height:           height,
		InitialPosition:  startPos,
		X:                posX,
		Y:                posY,
		MinWidth:         720,
		MinHeight:        480,
		StartState:       startState,
		BackgroundColour: application.NewRGB(255, 255, 255),
		URL:              "/",
		// 无边框：系统标题栏（图标 + 文字 + 三个按钮）整体移除，
		// 改由前端自绘右上角的窗口控制按钮。
		Frameless: true,
		Windows: application.WindowsWindow{
			Theme: application.Light,
			// 保留系统绘制的圆角与阴影，无边框窗口才不会变成一块生硬的矩形。
			DisableFramelessWindowDecorations: false,
			// 让 CSS 的 app-region: drag 生效，前端自绘的标题栏才能拖动窗口。
			NonClientRegionSupport: true,
		},
		// DevTools 能否使用由构建标签在编译期决定：
		// 必须用 DEVTOOLS=true 构建（见 build/windows/Taskfile.yml）。
		// 不带该标签时，Wails 会编译进 webview_window_windows_production.go，
		// 其中 enableDevTools 硬编码返回 false，此字段与下面的快捷键都不生效。
		DevToolsEnabled: true,
	})

	// 挂上尺寸/位置跟踪与关闭时落盘。
	keeper.attach(win)

	// Wails v3 没有内置 DevTools 快捷键，需要显式绑定。
	for _, accel := range []string{"F12", "Ctrl+Shift+I"} {
		app.KeyBinding.Add(accel, func(w application.Window) {
			w.OpenDevTools()
		})
	}

	// 退出前关掉网关，避免端口残留到进程真正结束之后。
	defer func() {
		if gateway != nil {
			_ = gateway.Stop()
		}
	}()

	if err := app.Run(); err != nil {
		log.Fatal(err)
	}
}

// debugArgs 在设置了 WAILS_DEBUG_PORT 时返回 CDP 端口参数。
// 这是不依赖 DevTools 窗口也能调试的兜底方案：某些环境下
// WebView2 无法弹出独立调试窗口，但 CDP 端口始终可用。
func debugArgs() []string {
	port := os.Getenv("WAILS_DEBUG_PORT")
	if port == "" {
		return nil
	}
	return []string{"--remote-debugging-port=" + port}
}
