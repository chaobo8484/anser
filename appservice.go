package main

import (
	"runtime"
	"runtime/debug"
	"strings"
)

// appVersion 与 build/config.yml 里的 info.version 保持一致。
// 需要时可用 -ldflags "-X main.appVersion=x.y.z" 在构建时覆盖。
var appVersion = "0.1.0"

// AppService 暴露给前端调用的 Go 方法。
// 前端通过 bindings 生成的 TypeScript 代理调用，无需手写 IPC 通道。
type AppService struct{}

// AppInfo 是前端渲染的运行环境信息。
type AppInfo struct {
	AppVersion string `json:"appVersion"`
	Wails      string `json:"wails"`
	GoVersion  string `json:"goVersion"`
	Platform   string `json:"platform"`
}

// GetInfo 返回当前运行环境信息。
func (a *AppService) GetInfo() AppInfo {
	return AppInfo{
		AppVersion: appVersion,
		Wails:      wailsVersion(),
		GoVersion:  runtime.Version(),
		Platform:   runtime.GOOS + " " + runtime.GOARCH,
	}
}

// wailsVersion 从构建信息里读取实际编译进来的 Wails 版本。
func wailsVersion() string {
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return "unknown"
	}
	for _, dep := range info.Deps {
		if strings.HasPrefix(dep.Path, "github.com/wailsapp/wails/v3") {
			return dep.Version
		}
	}
	return "unknown"
}

// Ping 用于验证前端 → Go 的调用链路是否畅通。
func (a *AppService) Ping(message string) string {
	return "pong ← " + message
}
