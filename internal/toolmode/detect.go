package toolmode

import (
	"os"
	"strings"
)

// ModeEnvVar 可覆盖安装检测结果，主要用于测试与临时切换：
// none / ccswitch / magpie / conflict（或 both）。为空时读取真实安装登记。
const ModeEnvVar = "AI_BACKPACK_TOOL_MODE"

// Detect 返回当前机器的安装检测结果。
func Detect() Status {
	if status, ok := detectFromModeEnv(); ok {
		return status
	}
	return detectInstalled()
}

// DetectMode 检测当前技能管理模式；两者同时安装时返回 ModeConflict 与 ErrConflict。
func DetectMode() (Mode, error) {
	status := Detect()
	if status.Conflict() {
		return ModeConflict, ErrConflict
	}
	return status.Mode(), nil
}

// detectFromModeEnv 解析环境变量覆盖值；未设置或值未知时返回 false。
func detectFromModeEnv() (Status, bool) {
	raw := strings.ToLower(strings.TrimSpace(os.Getenv(ModeEnvVar)))
	switch raw {
	case "":
		return Status{}, false
	case string(ModeNone):
		return Status{}, true
	case string(ModeCCSwitch):
		return Status{CCSwitch: true}, true
	case string(ModeMagpie):
		return Status{Magpie: true}, true
	case string(ModeConflict), "both":
		return Status{CCSwitch: true, Magpie: true}, true
	default:
		return Status{}, false
	}
}
