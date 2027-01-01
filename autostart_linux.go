//go:build linux

package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

func linuxAutostartPath() (string, error) {
	base := strings.TrimSpace(os.Getenv("XDG_CONFIG_HOME"))
	if base == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		base = filepath.Join(home, ".config")
	}
	return filepath.Join(base, "autostart", "anser.desktop"), nil
}

func desktopExecArg(path string) string {
	escaped := strings.NewReplacer(
		`\`, `\\`,
		`"`, `\"`,
		"`", "\\`",
		`$`, `\$`,
		"%", "%%",
	).Replace(path)
	return `"` + escaped + `"`
}

func getLaunchAtLogin() (bool, error) {
	path, err := linuxAutostartPath()
	if err != nil {
		return false, err
	}
	if _, err := os.Stat(path); err == nil {
		return true, nil
	} else if !os.IsNotExist(err) {
		return false, err
	}
	return false, nil
}

func setLaunchAtLogin(enabled bool) error {
	path, err := linuxAutostartPath()
	if err != nil {
		return err
	}
	if !enabled {
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return err
		}
		return nil
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	entry := fmt.Sprintf(`[Desktop Entry]
Type=Application
Version=1.0
Name=Anser
Comment=Anser desktop app
Exec=%s
Terminal=false
X-GNOME-Autostart-enabled=true
`, desktopExecArg(exe))
	return os.WriteFile(path, []byte(entry), 0o644)
}
