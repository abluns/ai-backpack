//go:build windows

// Package autostart 管理开机自启。Windows 下写入当前用户的注册表 Run 键，
// 不需要管理员权限，删除条目即关闭；条目在任务管理器「启动」页可见。
package autostart

import (
	"os"

	"golang.org/x/sys/windows/registry"

	"github.com/abluns/ai-backpack/internal/config"
)

// runKeyPath 是当前用户的登录自启项。
const runKeyPath = `Software\Microsoft\Windows\CurrentVersion\Run`

// valueName 是注册表值名，用产品名，与数据目录、快照前缀同源。
const valueName = config.AppName

// Enabled 报告当前用户是否已开启开机自启（Run 键里存在本程序的条目）。
func Enabled() bool {
	k, err := registry.OpenKey(registry.CURRENT_USER, runKeyPath, registry.QUERY_VALUE)
	if err != nil {
		return false
	}
	defer k.Close()
	_, _, err = k.GetStringValue(valueName)
	return err == nil
}

// Enable 开启开机自启：把带引号的当前 exe 完整路径写入 Run 键。
func Enable() error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	k, err := registry.OpenKey(registry.CURRENT_USER, runKeyPath, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer k.Close()
	return k.SetStringValue(valueName, `"`+exe+`"`)
}

// Disable 关闭开机自启：删除 Run 键里的条目；条目不存在视为已关闭。
func Disable() error {
	k, err := registry.OpenKey(registry.CURRENT_USER, runKeyPath, registry.SET_VALUE|registry.QUERY_VALUE)
	if err != nil {
		return err
	}
	defer k.Close()
	if _, _, err := k.GetStringValue(valueName); err != nil {
		return nil
	}
	return k.DeleteValue(valueName)
}
