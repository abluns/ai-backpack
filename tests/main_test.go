package tests

import (
	"os"
	"testing"

	"github.com/abluns/ai-backpack/internal/toolmode"
)

// TestMain 默认把安装检测固定为通用模式，避免测试结果受本机安装状态影响。
// 需要验证特定模式的测试用 t.Setenv(toolmode.ModeEnvVar, ...) 自行覆盖。
func TestMain(m *testing.M) {
	if os.Getenv(toolmode.ModeEnvVar) == "" {
		_ = os.Setenv(toolmode.ModeEnvVar, string(toolmode.ModeNone))
	}
	os.Exit(m.Run())
}
