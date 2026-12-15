package toolmode

import (
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

const (
	// CCSwitchUninstallKey 是 CC Switch 在 Windows 卸载项登记里的安装键。
	CCSwitchUninstallKey = "{1D193BD2-67DA-4DA8-AF2E-021B70805DDC}"
	// MagpieUninstallKey 是 Magpie 在 Windows 卸载项登记里的安装键。
	MagpieUninstallKey = "ai.usemagpie.magpie"

	ccSwitchExeName = "cc-switch.exe"
	magpieExeName   = "magpie.exe"
)

// detectInstalled 通过 Windows 卸载项、App Paths 与安装目录检测安装状态。
func detectInstalled() Status {
	var status Status
	scanUninstallRegistry(&status)
	if !status.CCSwitch || !status.Magpie {
		scanAppPaths(&status)
	}
	if !status.CCSwitch || !status.Magpie {
		scanInstallDirs(&status, installDirRoots())
	}
	return status
}

// DetectInstallDirs 只按目录扫描给定的安装根目录，不读注册表：
// 在每个根目录下按候选安装目录名查找 cc-switch.exe / magpie.exe。
// 供自定义安装位置与集中测试使用。
func DetectInstallDirs(roots ...string) Status {
	var status Status
	scanInstallDirs(&status, roots)
	return status
}

// registryRoot 描述一个待扫描的注册表位置。
type registryRoot struct {
	key  registry.Key
	path string
}

// uninstallRegistryRoots 是存放卸载项的注册表位置（机器级与当前用户、64 位与 32 位视图）。
var uninstallRegistryRoots = []registryRoot{
	{registry.LOCAL_MACHINE, `SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall`},
	{registry.LOCAL_MACHINE, `SOFTWARE\WOW6432Node\Microsoft\Windows\CurrentVersion\Uninstall`},
	{registry.CURRENT_USER, `SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall`},
	{registry.CURRENT_USER, `SOFTWARE\WOW6432Node\Microsoft\Windows\CurrentVersion\Uninstall`},
}

// appPathRegistryRoots 是存放 App Paths 的注册表位置。
var appPathRegistryRoots = []registryRoot{
	{registry.LOCAL_MACHINE, `SOFTWARE\Microsoft\Windows\CurrentVersion\App Paths`},
	{registry.LOCAL_MACHINE, `SOFTWARE\WOW6432Node\Microsoft\Windows\CurrentVersion\App Paths`},
	{registry.CURRENT_USER, `SOFTWARE\Microsoft\Windows\CurrentVersion\App Paths`},
	{registry.CURRENT_USER, `SOFTWARE\WOW6432Node\Microsoft\Windows\CurrentVersion\App Paths`},
}

// scanUninstallRegistry 遍历当前用户与机器的卸载项，按安装键、显示名、发布者与可执行文件名识别工具。
func scanUninstallRegistry(status *Status) {
	for _, root := range uninstallRegistryRoots {
		if status.Conflict() {
			return
		}
		scanUninstallRoot(root, status)
	}
}

func scanUninstallRoot(root registryRoot, status *Status) {
	key, err := registry.OpenKey(root.key, root.path, registry.ENUMERATE_SUB_KEYS|registry.QUERY_VALUE)
	if err != nil {
		return
	}
	names, err := key.ReadSubKeyNames(-1)
	_ = key.Close()
	if err != nil {
		return
	}
	for _, name := range names {
		if status.Conflict() {
			return
		}
		sub, err := registry.OpenKey(root.key, root.path+`\`+name, registry.QUERY_VALUE)
		if err != nil {
			continue
		}
		displayName, _, _ := sub.GetStringValue("DisplayName")
		publisher, _, _ := sub.GetStringValue("Publisher")
		installLocation, _, _ := sub.GetStringValue("InstallLocation")
		displayIcon, _, _ := sub.GetStringValue("DisplayIcon")
		uninstallString, _, _ := sub.GetStringValue("UninstallString")
		_ = sub.Close()
		record := InstallRecord{
			Key:             name,
			DisplayName:     displayName,
			Publisher:       publisher,
			InstallLocation: installLocation,
			DisplayIcon:     displayIcon,
			UninstallString: uninstallString,
		}
		if MatchCCSwitchRecord(record) {
			status.CCSwitch = true
		}
		if MatchMagpieRecord(record) {
			status.Magpie = true
		}
	}
}

// InstallRecord 是卸载项里用于识别工具的关键字段。
type InstallRecord struct {
	Key             string // 卸载项子键名
	DisplayName     string // 显示名称
	Publisher       string // 发布者
	InstallLocation string // 安装目录
	DisplayIcon     string // 显示图标路径
	UninstallString string // 卸载命令
}

// MatchCCSwitchRecord 判断卸载项记录是否属于 CC Switch。
func MatchCCSwitchRecord(r InstallRecord) bool {
	if strings.EqualFold(strings.TrimSpace(r.Key), CCSwitchUninstallKey) {
		return true
	}
	if strings.EqualFold(strings.TrimSpace(r.DisplayName), "CC Switch") {
		return true
	}
	return recordMentionsExe(r, ccSwitchExeName)
}

// MatchMagpieRecord 判断卸载项记录是否属于 Magpie。
func MatchMagpieRecord(r InstallRecord) bool {
	if strings.EqualFold(strings.TrimSpace(r.Key), MagpieUninstallKey) {
		return true
	}
	if strings.EqualFold(strings.TrimSpace(r.DisplayName), "Magpie") &&
		(strings.TrimSpace(r.Publisher) == "" || strings.EqualFold(strings.TrimSpace(r.Publisher), "yetone")) {
		return true
	}
	return recordMentionsExe(r, magpieExeName)
}

// recordMentionsExe 报告卸载项的图标、卸载命令或安装目录是否指向目标可执行文件。
func recordMentionsExe(r InstallRecord, exeName string) bool {
	return mentionsExe(r.DisplayIcon, exeName) ||
		mentionsExe(r.UninstallString, exeName) ||
		hasExeInDir(r.InstallLocation, exeName)
}

// mentionsExe 报告注册表路径或命令里是否出现目标可执行文件名（不区分大小写），
// 且该文件名必须是独立文件名，不能是 notmagpie.exe 或 magpie.exe.bak 的一部分。
func mentionsExe(value, exeName string) bool {
	lowerValue := strings.ToLower(value)
	target := strings.ToLower(exeName)
	for offset := 0; offset < len(lowerValue); {
		idx := strings.Index(lowerValue[offset:], target)
		if idx < 0 {
			return false
		}
		start := offset + idx
		end := start + len(target)
		if exeNameBoundary(lowerValue, start, end) {
			return true
		}
		offset = start + 1
	}
	return false
}

// exeNameBoundary 判断匹配到的可执行文件名两侧是否不是文件名字符。
func exeNameBoundary(text string, start, end int) bool {
	if start > 0 && isExeNameChar(text[start-1]) {
		return false
	}
	if end < len(text) && isExeNameChar(text[end]) {
		return false
	}
	return true
}

func isExeNameChar(b byte) bool {
	return b >= 'a' && b <= 'z' || b >= '0' && b <= '9' || b == '_' || b == '-' || b == '.'
}

// scanAppPaths 读取 App Paths 注册项，按 cc-switch.exe / magpie.exe 名称辅助识别安装。
func scanAppPaths(status *Status) {
	for _, root := range appPathRegistryRoots {
		if status.Conflict() {
			return
		}
		if !status.CCSwitch && appPathInstalled(root, ccSwitchExeName) {
			status.CCSwitch = true
		}
		if !status.Magpie && appPathInstalled(root, magpieExeName) {
			status.Magpie = true
		}
	}
}

// appPathInstalled 报告 App Paths 下指定 exe 的默认路径指向存在文件。
func appPathInstalled(root registryRoot, exeName string) bool {
	key, err := registry.OpenKey(root.key, root.path+`\`+exeName, registry.QUERY_VALUE)
	if err != nil {
		return false
	}
	defer key.Close()
	value, _, err := key.GetStringValue("")
	if err != nil {
		return false
	}
	exePath := strings.Trim(strings.TrimSpace(value), `"`)
	if exePath == "" {
		return false
	}
	info, err := os.Stat(exePath)
	return err == nil && !info.IsDir()
}

// hasExeInDir 报告安装目录中是否存在目标可执行文件。
func hasExeInDir(dir, exeName string) bool {
	dir = strings.Trim(strings.TrimSpace(dir), `"`)
	if dir == "" {
		return false
	}
	info, err := os.Stat(filepath.Join(dir, exeName))
	return err == nil && !info.IsDir()
}

// listFixedDriveProgramDirs 返回所有固定磁盘的标准 Program Files 根目录。
// 安装目录可能位于非系统盘（例如 D:\Program Files\magpie），此时环境变量
// 只指向系统盘的 Program Files，需要按固定磁盘补齐扫描根路径。
func listFixedDriveProgramDirs() []string {
	mask, err := windows.GetLogicalDrives()
	if err != nil || mask == 0 {
		return nil
	}
	var roots []string
	for i := 0; i < 26; i++ {
		if mask&(1<<uint(i)) == 0 {
			continue
		}
		driveRoot := string(rune('A'+i)) + `:\`
		ptr, err := windows.UTF16PtrFromString(driveRoot)
		if err != nil {
			continue
		}
		if windows.GetDriveType(ptr) != windows.DRIVE_FIXED {
			continue
		}
		roots = append(roots,
			filepath.Join(driveRoot, "Program Files"),
			filepath.Join(driveRoot, "Program Files (x86)"),
		)
	}
	return roots
}

// installDirRoots 汇总安装目录扫描根路径：环境变量常见目录与固定磁盘 Program Files 目录。
func installDirRoots() []string {
	var roots []string
	for _, env := range []string{"ProgramFiles", "ProgramFiles(x86)", "LOCALAPPDATA"} {
		if base := strings.TrimSpace(os.Getenv(env)); base != "" {
			roots = append(roots, base, filepath.Join(base, "Programs"))
		}
	}
	roots = append(roots, listFixedDriveProgramDirs()...)
	return uniqueStrings(roots)
}

// ccSwitchInstallDirNames 与 magpieInstallDirNames 是常见安装目录名的候选。
var (
	ccSwitchInstallDirNames = []string{"CC Switch", "cc-switch", "CC-Switch"}
	magpieInstallDirNames   = []string{"Magpie", "magpie"}
)

// hasExeInAnyDir 报告 root 下候选目录之一是否存在目标可执行文件。
func hasExeInAnyDir(root string, dirNames []string, exeName string) bool {
	for _, name := range dirNames {
		if hasExeInDir(filepath.Join(root, name), exeName) {
			return true
		}
	}
	return false
}

// scanInstallDirs 辅助检查常见安装目录中的可执行文件，覆盖卸载项与 App Paths 缺失的情况。
func scanInstallDirs(status *Status, roots []string) {
	for _, root := range roots {
		if !status.CCSwitch && hasExeInAnyDir(root, ccSwitchInstallDirNames, ccSwitchExeName) {
			status.CCSwitch = true
		}
		if !status.Magpie && hasExeInAnyDir(root, magpieInstallDirNames, magpieExeName) {
			status.Magpie = true
		}
		if status.Conflict() {
			return
		}
	}
}

// uniqueStrings 去掉空串与重复项。
func uniqueStrings(in []string) []string {
	seen := make(map[string]bool, len(in))
	out := make([]string, 0, len(in))
	for _, s := range in {
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	return out
}
