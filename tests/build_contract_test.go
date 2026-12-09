package tests

import (
	"os"
	"path/filepath"
	"regexp"
	"testing"

	"github.com/abluns/ai-backpack/internal/config"
)

// build.py 靠正则从 consts.go 解析产品三件套，并用 -ldflags -X 注入版本号。
// 本测试锁住该契约：若改动 AppVersion/AppName/DisplayName 的声明形式，
// 必须同步 build.py 的正则，否则构建脚本会 fail-fast 中断。
func TestBuildScriptContract(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "internal", "config", "consts.go"))
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)

	cases := []struct {
		name    string
		pattern string
		want    string
	}{
		{"AppVersion", `var\s+AppVersion\s*=\s*"([^"]*)"`, config.AppVersion},
		{"AppName", `(?m)^\s*AppName\s*=\s*"([^"]*)"`, config.AppName},
		{"DisplayName", `(?m)^\s*DisplayName\s*=\s*"([^"]*)"`, config.DisplayName},
	}
	for _, c := range cases {
		m := regexp.MustCompile(c.pattern).FindStringSubmatch(text)
		if m == nil {
			t.Errorf("consts.go 匹配不到 %s，build.py 的正则会失效", c.name)
			continue
		}
		if m[1] != c.want {
			t.Errorf("%s 源码值 %q 与运行时值 %q 不一致", c.name, m[1], c.want)
		}
	}
}
