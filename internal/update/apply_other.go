//go:build !windows

package update

import "errors"

// ApplyFlag 是更新辅助进程的命令行开关。
const ApplyFlag = "--apply-update"

// LaunchApply 在非 Windows 平台上不提供自动覆盖安装。
func LaunchApply(newExe, target, tag, releasedAt string) error {
	return errors.New("自动更新仅支持 Windows")
}

// RunApplyHelper 在非 Windows 平台上没有可执行的逻辑。
func RunApplyHelper(args []string) int { return 1 }
