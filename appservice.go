package main

import (
	"runtime"
	"runtime/debug"
	"strings"
)

// appVersion stays in sync with info.version in build/config.yml.
// It can be overridden at build time with -ldflags "-X main.appVersion=x.y.z" if needed.
var appVersion = "0.1.0"

// AppService exposes Go methods for the frontend to call.
// The frontend calls them through TypeScript proxies generated from bindings; no hand-written IPC channel needed.
type AppService struct{}

// AppInfo is runtime environment info rendered by the frontend.
type AppInfo struct {
	AppVersion string `json:"appVersion"`
	Wails      string `json:"wails"`
	GoVersion  string `json:"goVersion"`
	Platform   string `json:"platform"`
}

// GetInfo returns current runtime environment info.
func (a *AppService) GetInfo() AppInfo {
	return AppInfo{
		AppVersion: appVersion,
		Wails:      wailsVersion(),
		GoVersion:  runtime.Version(),
		Platform:   runtime.GOOS + " " + runtime.GOARCH,
	}
}

// wailsVersion reads the actual compiled Wails version from build info.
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

// Ping verifies that the frontend -> Go call path works.
func (a *AppService) Ping(message string) string {
	return "pong ← " + message
}

// LaunchAtLogin reports whether the app is registered to launch automatically at login.
func (a *AppService) LaunchAtLogin() (bool, error) {
	return getLaunchAtLogin()
}

// SetLaunchAtLogin enables or disables launching automatically at login.
func (a *AppService) SetLaunchAtLogin(enabled bool) error {
	return setLaunchAtLogin(enabled)
}

// OpenAppDevTools opens the native Wails DevTools window for the main app
// window, matching Wails' default behavior.
func (a *AppService) OpenAppDevTools() {
	if win := mainWin.Load(); win != nil {
		win.OpenDevTools()
	}
}
