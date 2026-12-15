package main

import "github.com/wailsapp/wails/v3/pkg/application"

// appRef 是全局的应用句柄，供后台 goroutine 发事件用。
//
// 为什么需要它：ChatService.Send 里的流式循环跑在独立 goroutine 中，
// 那里拿不到 *application.App（服务实例是 main() 里 new 出来交给 Wails 的）。
// 在 main() 里把 app 存进来，是 Wails v3 里后台推事件的常规做法。
var appRef *application.App

// gateway 是全局的 HTTP 网关句柄。
//
// 存在这里是为了让 main() 能在退出时关掉它，以及让前端能查到
// 地址（通过 CrewService 的方法）。为 nil 表示没启动。
var gateway *Gateway

// emitChatEvent 向前端广播一个事件。
// 事件名与前端 chat-runtime.ts 里的常量一一对应。
func emitChatEvent(name string, data any) {
	if appRef == nil {
		return
	}
	// Emit 返回的是「是否被 hook 取消」，这里不关心。
	appRef.Event.Emit(name, data)
}
