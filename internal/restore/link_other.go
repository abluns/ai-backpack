//go:build !windows

package restore

import "os"

// makeLink 创建一条链接。非 Windows 平台目录与文件都用符号链接。
func makeLink(link, target string, dir bool) error {
	return os.Symlink(target, link)
}
