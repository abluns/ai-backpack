//go:build windows

package update

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"github.com/abluns/ai-config-backup/internal/config"
)

// ApplyFlag 是更新辅助进程的命令行开关。
const ApplyFlag = "--apply-update"

var (
	kernel32      = syscall.NewLazyDLL("kernel32.dll")
	user32        = syscall.NewLazyDLL("user32.dll")
	procOpenProc  = kernel32.NewProc("OpenProcess")
	procWaitFor   = kernel32.NewProc("WaitForSingleObject")
	procCloseProc = kernel32.NewProc("CloseHandle")
	procMessage   = user32.NewProc("MessageBoxW")
)

// LaunchApply 复制一份当前程序作为更新辅助进程，等主程序退出后覆盖 target 并重启。
// tag 与 releasedAt 会在覆盖成功后写入本机配置，避免同版本重复提示更新。
func LaunchApply(newExe, target, tag, releasedAt string) error {
	self, err := os.Executable()
	if err != nil {
		return fmt.Errorf("获取当前程序路径失败：%w", err)
	}
	dir := filepath.Dir(newExe)
	helper := filepath.Join(dir, fmt.Sprintf("ai-config-backup-updater-%d.exe", os.Getpid()))
	if err := copyFile(self, helper); err != nil {
		return fmt.Errorf("准备更新程序失败：%w", err)
	}
	cmd := exec.Command(helper, ApplyFlag, newExe, target, strconv.Itoa(os.Getpid()), tag, releasedAt)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("启动更新程序失败：%w", err)
	}
	_ = cmd.Process.Release()
	return nil
}

// RunApplyHelper 处理 ApplyFlag 启动的辅助进程。args 不含程序名。
func RunApplyHelper(args []string) int {
	if len(args) != 6 {
		return 2
	}
	// 辅助进程会写配置，先把旧版主目录配置迁移到 %APPDATA%，避免写入默认配置。
	config.MigrateFromHome()
	newExe, target := args[1], args[2]
	pid, err := strconv.Atoi(args[3])
	if err != nil {
		return 2
	}
	tag, releasedAt := args[4], args[5]

	waitForProcess(pid)

	var replaceErr error
	for i := 0; i < 120; i++ {
		replaceErr = ReplaceFile(newExe, target)
		if replaceErr == nil {
			break
		}
		time.Sleep(250 * time.Millisecond)
	}
	if replaceErr != nil {
		showMessage("更新安装失败",
			fmt.Sprintf("无法覆盖当前程序：\n%s\n\n错误：%v\n\n新版已保存在：\n%s\n\n请关闭占用该文件的程序后手动替换。",
				target, replaceErr, newExe))
		return 1
	}

	if tag != "" {
		if cfg, err := config.LoadOrCreate(); err == nil {
			cfg.InstalledRelease = tag
			cfg.InstalledReleaseAt = releasedAt
			_ = config.Save(cfg)
		}
	}

	if err := exec.Command(target).Start(); err != nil {
		showMessage("更新已安装，但启动失败",
			fmt.Sprintf("请手动运行：\n%s\n\n错误：%v", target, err))
	}

	if self, err := os.Executable(); err == nil {
		scheduleCleanup(self, filepath.Dir(newExe))
	}
	return 0
}

// waitForProcess 等到指定进程退出。拿不到句柄时退化为等待一秒。
func waitForProcess(pid int) {
	const (
		synchronize = 0x00100000
		infinite    = 0xFFFFFFFF
	)
	h, _, _ := procOpenProc.Call(synchronize, 0, uintptr(uint32(pid)))
	if h == 0 {
		time.Sleep(time.Second)
		return
	}
	defer procCloseProc.Call(h)
	procWaitFor.Call(h, infinite)
}

// ReplaceFile 先复制到同目录临时文件，再原子替换目标，避免写一半损坏原程序。
func ReplaceFile(src, dst string) error {
	tmp := dst + ".new"
	if err := copyFile(src, tmp); err != nil {
		return err
	}
	if err := os.Rename(tmp, dst); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()

	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	if err := out.Sync(); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}

// scheduleCleanup 在辅助进程退出后删除临时目录，避免每次更新残留安装包。
func scheduleCleanup(helper, dir string) {
	tmp := filepath.Clean(os.TempDir())
	clean := filepath.Clean(dir)
	if clean == tmp || !strings.HasPrefix(clean, tmp+string(os.PathSeparator)) {
		return
	}
	script := fmt.Sprintf(`timeout /t 2 /nobreak >NUL & del /F /Q "%s" >NUL 2>NUL & rmdir /S /Q "%s" >NUL 2>NUL`,
		helper, clean)
	cmd := exec.Command("cmd.exe", "/C", script)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
	_ = cmd.Start()
}

func showMessage(title, text string) {
	t, _ := syscall.UTF16PtrFromString(title)
	m, _ := syscall.UTF16PtrFromString(text)
	const mbIconError = 0x00000010
	const mbSetForeground = 0x00010000
	procMessage.Call(0, uintptr(unsafe.Pointer(m)), uintptr(unsafe.Pointer(t)), mbIconError|mbSetForeground)
}
