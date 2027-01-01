//go:build !windows && !darwin && !linux

package main

import "errors"

// Fallback for platforms without a launch-at-login implementation yet.
func getLaunchAtLogin() (bool, error) {
	return false, nil
}

func setLaunchAtLogin(enabled bool) error {
	if !enabled {
		return nil
	}
	return errors.New("当前平台暂不支持开机时启动")
}
