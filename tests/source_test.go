package tests

import (
	"os"
	"path/filepath"
	"testing"
)

// readRepoSrc 读取仓库源文件；name 相对仓库根目录，tests/ 在上层执行测试。
func readRepoSrc(t *testing.T, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}
