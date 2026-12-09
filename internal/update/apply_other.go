//go:build !windows

package update

import "errors"

// LaunchApply 在非 Windows 平台上不提供自动覆盖安装。
func LaunchApply(newExe, target, tag, releasedAt string) error {
	return errors.New("自动更新仅支持 Windows")
}

// RunApplyHelper 在非 Windows 平台上没有可执行的逻辑。
func RunApplyHelper(args []string) int { return 1 }
