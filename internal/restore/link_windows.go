//go:build windows

package restore

import (
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"

	"golang.org/x/sys/windows"
)

// makeLink 创建一条链接。目录用 junction：Windows 上创建目录符号链接需要
// 「创建符号链接」特权（管理员或开发者模式），而 junction 不需要。
// 文件链接先试符号链接，失败时退化为硬链接（同卷可用，同样无需特权）。
func makeLink(link, target string, dir bool) error {
	if !dir {
		if err := os.Symlink(target, link); err == nil {
			return nil
		}
		return os.Link(target, link)
	}
	return makeJunction(link, target)
}

// makeJunction 在 link 处创建指向 target 的目录联接（IO_REPARSE_TAG_MOUNT_POINT）。
func makeJunction(link, target string) error {
	abs, err := filepath.Abs(target)
	if err != nil {
		return err
	}
	if err := os.Mkdir(link, 0o755); err != nil {
		return err
	}
	done := false
	// 设置重解析点失败时删掉刚建的空目录，不留残骸。
	defer func() {
		if !done {
			_ = os.Remove(link)
		}
	}()

	linkp, err := windows.UTF16PtrFromString(link)
	if err != nil {
		return fmt.Errorf("转义链接路径: %w", err)
	}
	h, err := windows.CreateFile(linkp, windows.GENERIC_WRITE, 0, nil,
		windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(h)

	buf, err := junctionBuffer(abs)
	if err != nil {
		return err
	}
	var returned uint32
	if err := windows.DeviceIoControl(h, windows.FSCTL_SET_REPARSE_POINT,
		&buf[0], uint32(len(buf)), nil, 0, &returned, nil); err != nil {
		return err
	}
	done = true
	return nil
}

// junctionBuffer 构造 REPARSE_DATA_BUFFER：MountPoint 标签，替身名带 \??\ 前缀。
// 两段名称的长度都不含结尾 NUL，偏移相对路径缓冲区起点。
func junctionBuffer(target string) ([]byte, error) {
	const (
		headerLen = 8 // ReparseTag(4) + ReparseDataLength(2) + Reserved(2)
		fixedLen  = 8 // SubstituteNameOffset/Length + PrintNameOffset/Length
	)
	subst, err := windows.UTF16FromString(`\??\` + target)
	if err != nil {
		return nil, fmt.Errorf("转义链接目标: %w", err)
	}
	print, err := windows.UTF16FromString(target)
	if err != nil {
		return nil, fmt.Errorf("转义链接目标: %w", err)
	}

	dataLen := fixedLen + (len(subst)+len(print))*2
	buf := make([]byte, headerLen+dataLen)
	binary.LittleEndian.PutUint32(buf[0:], windows.IO_REPARSE_TAG_MOUNT_POINT)
	binary.LittleEndian.PutUint16(buf[4:], uint16(dataLen))
	binary.LittleEndian.PutUint16(buf[8:], 0)                         // SubstituteNameOffset
	binary.LittleEndian.PutUint16(buf[10:], uint16((len(subst)-1)*2)) // SubstituteNameLength
	binary.LittleEndian.PutUint16(buf[12:], uint16(len(subst)*2))     // PrintNameOffset
	binary.LittleEndian.PutUint16(buf[14:], uint16((len(print)-1)*2)) // PrintNameLength

	off := headerLen + fixedLen
	for _, u := range subst {
		binary.LittleEndian.PutUint16(buf[off:], u)
		off += 2
	}
	for _, u := range print {
		binary.LittleEndian.PutUint16(buf[off:], u)
		off += 2
	}
	return buf, nil
}
