// Package config 管理工具的本地配置：远端连接信息、加密密钥、界面偏好与同步时间。
// 配置文件保存在 %APPDATA%\ai-backpack\config.json（无 APPDATA 时退回主目录），
// 不进入快照。
package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// 密码环境变量覆盖名。设置后优先于配置文件中的 Password。
const PasswordEnv = "AI_BACKUP_WEBDAV_PASSWORD"

// ErrNotFound 表示配置文件尚不存在。
var ErrNotFound = errors.New("config file not found")

// Remote 描述一份 WebDAV 远端连接配置。本工具只维护一份。
type Remote struct {
	Provider    string `json:"provider"`
	URL         string `json:"url"`
	Username    string `json:"username"`
	Password    string `json:"password"`
	RootDir     string `json:"rootDir"`
	InsecureTLS bool   `json:"insecureTLS,omitempty"` // 跳过 HTTPS 证书校验，用于自签名证书的 NAS/自建 WebDAV
	// UploadDisabled 关闭云端上传。缺省 false，保证旧配置升级后仍沿用“配置即上传”的行为。
	// 本地备份不受该开关影响。
	UploadDisabled bool `json:"uploadDisabled,omitempty"`
}

// Config 是持久化的完整配置。
type Config struct {
	Remote        Remote `json:"remote"`
	EncryptionKey string `json:"encryptionKey"`
	Theme         string `json:"theme"`
	// LocalDir 是本地快照目录；空值使用数据目录下的 snapshots。
	LocalDir    string `json:"localDir,omitempty"`
	LastBackup  string `json:"lastBackup"`
	LastRestore string `json:"lastRestore"`
	// LastUpload 是最近一次成功上传云端的时间；本地备份成功不更新它。
	LastUpload string `json:"lastUpload,omitempty"`
	// Sources 是备份子项选择（part ID -> 是否纳入）。nil 或缺 key 视为纳入，
	// 只有显式 false 才排除；与 backup 包的 selected 语义一致。
	Sources map[string]bool `json:"sources,omitempty"`
	// AutoBackup 开启后，软件运行期间按 AutoBackupHours 间隔自动备份。
	AutoBackup      bool `json:"autoBackup,omitempty"`
	AutoBackupHours int  `json:"autoBackupHours,omitempty"` // 0 视为 24
	// KeepSnapshots 是快照保留份数（本地与云端共用，可选 1/3/5/10，默认 3）。
	// 备份成功后，本地与云端各保留这么多份，超出部分从最旧的删起。
	KeepSnapshots int `json:"keepSnapshots,omitempty"`
	// LastFingerprint 是最近一次本地快照的内容指纹，LastBackupName 是它的文件名。
	// 内容没变化时据此跳过重复写入；云端是否已有该快照由列表差异判断。
	LastFingerprint string `json:"lastFingerprint,omitempty"`
	LastBackupName  string `json:"lastBackupName,omitempty"`
	// UpdateSource 是检查更新使用的来源（github / gitcode），空值视为 github。
	UpdateSource string `json:"updateSource,omitempty"`
	// CloseToTray 开启后，点窗口关闭按钮只隐藏到通知栏托盘，不退出；
	// 退出走托盘菜单的「退出程序」。空值视为直接退出。
	CloseToTray bool `json:"closeToTray,omitempty"`
}

// HomeDir 返回当前用户的主目录。
func HomeDir() (string, error) {
	return os.UserHomeDir()
}

// DataDir 返回工具数据目录 %APPDATA%\ai-backpack（无 APPDATA 时退回主目录），
// 不存在则创建。
func DataDir() (string, error) {
	base := os.Getenv("APPDATA")
	if base == "" {
		home, err := HomeDir()
		if err != nil {
			return "", err
		}
		base = home
	}
	dir := filepath.Join(base, AppName)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	return dir, nil
}

// SnapshotsDir 返回默认本地快照目录 %APPDATA%\ai-backpack\snapshots。
func SnapshotsDir() (string, error) {
	return SnapshotsDirFor("")
}

// SnapshotsDirFor 返回配置指定的快照目录。dir 为空时用默认目录；
// 非空时按原样使用，不存在则创建。调用方应先通过 ValidateLocalDir 校验。
func SnapshotsDirFor(dir string) (string, error) {
	if strings.TrimSpace(dir) == "" {
		dataDir, err := DataDir()
		if err != nil {
			return "", err
		}
		dir = filepath.Join(dataDir, "snapshots")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	return dir, nil
}

// windowsReservedNames 是 Windows 不允许作为文件/目录名的设备名。
// 带扩展名的写法（如 CON.txt）在 Win32 下同样被拒绝，按主名判断。
var windowsReservedNames = map[string]bool{
	"CON": true, "PRN": true, "AUX": true, "NUL": true,
	"COM1": true, "COM2": true, "COM3": true, "COM4": true, "COM5": true,
	"COM6": true, "COM7": true, "COM8": true, "COM9": true,
	"LPT1": true, "LPT2": true, "LPT3": true, "LPT4": true, "LPT5": true,
	"LPT6": true, "LPT7": true, "LPT8": true, "LPT9": true,
}

// ValidateLocalDir 校验自定义本地快照目录。空值表示使用默认目录，视为合法。
// 目录须为绝对路径，且按 Windows 规则只允许 ASCII 可打印字符：
//   - 路径段内不得含 < > : " | ? * 与控制字符；
//   - 段末不得是空格或点；
//   - 不得使用 CON、NUL、COM1 等保留设备名。
//
// 盘符与路径分隔符是结构的一部分，不参与段内非法字符判断。
func ValidateLocalDir(dir string) error {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return nil
	}
	if !filepath.IsAbs(dir) {
		return errors.New("快照目录须为绝对路径")
	}
	for _, r := range dir {
		if r < 0x20 || r > 0x7e {
			return fmt.Errorf("快照目录只允许 ASCII 字符（含空格与符号），不支持中文或特殊字符：%q", dir)
		}
	}
	volume := filepath.VolumeName(dir)
	if volume == "" {
		return errors.New("快照目录缺少盘符")
	}
	isDrive := strings.HasSuffix(volume, ":")
	for i, seg := range strings.FieldsFunc(dir, func(r rune) bool {
		return r == '\\' || r == '/'
	}) {
		// 盘符（C:）是路径结构的一部分，不按普通段校验。
		if i == 0 && isDrive && seg == volume {
			continue
		}
		if strings.ContainsAny(seg, `<>:"|?*`) {
			return fmt.Errorf("快照目录的路径段 %q 包含 Windows 不允许的字符（< > : \" | ? *）", seg)
		}
		if strings.HasSuffix(seg, " ") || strings.HasSuffix(seg, ".") {
			return fmt.Errorf("快照目录的路径段 %q 不能以空格或点结尾", seg)
		}
		base := seg
		if i := strings.IndexByte(base, '.'); i >= 0 {
			base = base[:i]
		}
		if windowsReservedNames[strings.ToUpper(base)] {
			return fmt.Errorf("快照目录的路径段 %q 是 Windows 保留名称，请换一个目录", seg)
		}
	}
	return nil
}

func configPath() (string, error) {
	dir, err := DataDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "config.json"), nil
}

// Load 读取配置。文件不存在时返回 ErrNotFound。
func Load() (*Config, error) {
	path, err := configPath()
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	cfg := &Config{}
	if err := json.Unmarshal(data, cfg); err != nil {
		return nil, err
	}
	return cfg, nil
}

// LoadOrCreate 读取配置，不存在时返回一份带默认值的配置。
// 保留份数与自动备份间隔都会归一到可选值，任意值不会让下拉框显示空白。
func LoadOrCreate() (*Config, error) {
	cfg, err := Load()
	if err == nil {
		cfg.KeepSnapshots = NormalizeKeep(cfg.KeepSnapshots)
		cfg.AutoBackupHours = NormalizeAutoBackupHours(cfg.AutoBackupHours)
		return cfg, nil
	}
	if !errors.Is(err, ErrNotFound) {
		return nil, err
	}
	return &Config{
		Theme:           "light",
		KeepSnapshots:   DefaultKeepSnapshots,
		AutoBackupHours: DefaultAutoBackupHours,
	}, nil
}

// Save 写入配置，权限设为仅当前用户可读写。
func Save(cfg *Config) error {
	path, err := configPath()
	if err != nil {
		return err
	}
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(data, '\n'), 0o600)
}

// EffectivePassword 返回实际使用的 WebDAV 密码：环境变量优先。
func EffectivePassword(cfg *Config) string {
	if v := os.Getenv(PasswordEnv); v != "" {
		return v
	}
	return cfg.Remote.Password
}

// Clear 删除配置文件。
func Clear() error {
	path, err := configPath()
	if err != nil {
		return err
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}
