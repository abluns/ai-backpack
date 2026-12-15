package tests

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/abluns/ai-backpack/internal/toolmode"
)

// TestMatchInstallRecords 验证卸载项按安装键、名称与可执行文件名识别工具。
func TestMatchInstallRecords(t *testing.T) {
	magpieCases := []struct {
		name   string
		record toolmode.InstallRecord
		want   bool
	}{
		{"安装键", toolmode.InstallRecord{Key: toolmode.MagpieUninstallKey}, true},
		{"显示名与发布者", toolmode.InstallRecord{DisplayName: "Magpie", Publisher: "yetone"}, true},
		{"显示图标指向非系统盘 exe", toolmode.InstallRecord{DisplayIcon: `D:\Program Files\magpie\magpie.exe,0`}, true},
		{"卸载命令指向 exe", toolmode.InstallRecord{UninstallString: `"D:\Program Files\magpie\magpie.exe" uninstall --window`}, true},
		{"同名不同发布者", toolmode.InstallRecord{DisplayName: "Magpie", Publisher: "other"}, false},
		{"无关记录", toolmode.InstallRecord{DisplayName: "Other Tool"}, false},
	}
	for _, tt := range magpieCases {
		if got := toolmode.MatchMagpieRecord(tt.record); got != tt.want {
			t.Errorf("magpie %s: 得到 %v，期望 %v", tt.name, got, tt.want)
		}
	}

	ccCases := []struct {
		name   string
		record toolmode.InstallRecord
		want   bool
	}{
		{"安装键", toolmode.InstallRecord{Key: toolmode.CCSwitchUninstallKey}, true},
		{"显示名", toolmode.InstallRecord{DisplayName: "CC Switch"}, true},
		{"显示图标指向 exe", toolmode.InstallRecord{DisplayIcon: `C:\Program Files\CC Switch\cc-switch.exe`}, true},
		{"卸载命令指向 exe", toolmode.InstallRecord{UninstallString: `"C:\Program Files\CC Switch\cc-switch.exe" /uninstall`}, true},
		{"无关记录", toolmode.InstallRecord{DisplayName: "CC Switch Helper"}, false},
	}
	for _, tt := range ccCases {
		if got := toolmode.MatchCCSwitchRecord(tt.record); got != tt.want {
			t.Errorf("ccswitch %s: 得到 %v，期望 %v", tt.name, got, tt.want)
		}
	}
}

// TestMentionsExeCaseInsensitive 确认卸载项里的命令与路径按独立文件名、不区分大小写匹配。
func TestMentionsExeCaseInsensitive(t *testing.T) {
	cases := []struct {
		name   string
		record toolmode.InstallRecord
		want   bool
	}{
		{"大写可执行文件名", toolmode.InstallRecord{UninstallString: `"D:\Program Files\Magpie\MAGPIE.EXE" --uninstall`}, true},
		{"显示图标后缀", toolmode.InstallRecord{DisplayIcon: `D:\Program Files\magpie\magpie.exe,0`}, true},
		{"相似文件名", toolmode.InstallRecord{UninstallString: `C:\Program Files\Other\notmagpie.exe`}, false},
		{"备份后缀", toolmode.InstallRecord{UninstallString: `C:\Program Files\Other\magpie.exe.bak`}, false},
	}
	for _, tt := range cases {
		if got := toolmode.MatchMagpieRecord(tt.record); got != tt.want {
			t.Errorf("%s: 得到 %v，期望 %v", tt.name, got, tt.want)
		}
	}
}

// TestDetectInstallDirsFindsSecondaryDrive 确认非系统盘的 Program Files 安装目录也能被扫描到。
func TestDetectInstallDirsFindsSecondaryDrive(t *testing.T) {
	base := t.TempDir()
	magpieDir := filepath.Join(base, "Program Files", "magpie")
	ccDir := filepath.Join(base, "Program Files (x86)", "CC Switch")
	for _, dir := range []string{magpieDir, ccDir} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, exe := range []string{
		filepath.Join(magpieDir, "magpie.exe"),
		filepath.Join(ccDir, "cc-switch.exe"),
	} {
		if err := os.WriteFile(exe, []byte("stub"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	status := toolmode.DetectInstallDirs(
		filepath.Join(base, "Program Files"),
		filepath.Join(base, "Program Files (x86)"),
	)
	if !status.Magpie {
		t.Fatal("未识别到非系统盘 Program Files 下的 Magpie")
	}
	if !status.CCSwitch {
		t.Fatal("未识别到非系统盘 Program Files (x86) 下的 CC Switch")
	}
}
