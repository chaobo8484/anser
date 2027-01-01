//go:build windows

package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

const (
	launchAtLoginRunKey    = `Software\Microsoft\Windows\CurrentVersion\Run`
	launchAtLoginValueName = "Anser"
)

/* Windows "launch at login" actually means launching after the current user signs in:
 * write to HKCU\Software\Microsoft\Windows\CurrentVersion\Run.
 *
 * Why HKCU instead of HKLM / scheduled tasks:
 *   - HKCU requires no admin privileges, so one click in settings takes effect;
 *   - scheduled tasks / services suit boot-before-login scenarios, but Anser is a
 *     GUI desktop app that users only see after signing in, which matches the Run key;
 *   - uninstalling/disabling for the current user only affects that user.
 *
 * The value must quote the exe path: when the install path contains spaces
 * (Program Files, etc.), Windows would otherwise truncate the command at the first space. */
func launchAtLoginCommand() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	abs, err := filepath.Abs(exe)
	if err != nil {
		return "", err
	}
	return `"` + abs + `"`, nil
}

func normalizeLaunchCommand(cmd string) string {
	return strings.ToLower(strings.Trim(strings.TrimSpace(cmd), `"`))
}

func getLaunchAtLogin() (bool, error) {
	key, err := registry.OpenKey(registry.CURRENT_USER, launchAtLoginRunKey, registry.QUERY_VALUE)
	if err != nil {
		if errors.Is(err, windows.ERROR_FILE_NOT_FOUND) {
			return false, nil
		}
		return false, err
	}
	defer key.Close()

	value, _, err := key.GetStringValue(launchAtLoginValueName)
	if err != nil {
		if errors.Is(err, windows.ERROR_FILE_NOT_FOUND) {
			return false, nil
		}
		return false, err
	}
	expected, err := launchAtLoginCommand()
	if err != nil {
		return false, nil
	}
	// If the app has been moved, the old registry entry still points to a nonexistent path
	// and must not count as enabled; the UI then shows disabled, and re-enabling overwrites
	// it with the current path.
	return normalizeLaunchCommand(value) == normalizeLaunchCommand(expected), nil
}

func setLaunchAtLogin(enabled bool) error {
	if enabled {
		command, err := launchAtLoginCommand()
		if err != nil {
			return err
		}
		key, _, err := registry.CreateKey(registry.CURRENT_USER, launchAtLoginRunKey, registry.SET_VALUE)
		if err != nil {
			return err
		}
		defer key.Close()
		return key.SetStringValue(launchAtLoginValueName, command)
	}

	key, err := registry.OpenKey(registry.CURRENT_USER, launchAtLoginRunKey, registry.SET_VALUE)
	if err != nil {
		if errors.Is(err, windows.ERROR_FILE_NOT_FOUND) {
			return nil
		}
		return err
	}
	defer key.Close()
	if err := key.DeleteValue(launchAtLoginValueName); err != nil &&
		!errors.Is(err, windows.ERROR_FILE_NOT_FOUND) {
		return err
	}
	return nil
}
