// Package config 管理工具的本地配置：远端连接信息、加密密钥、界面偏好与同步时间。
// 配置文件保存在 %APPDATA%\ai-config-backup\config.json（无 APPDATA 时退回主目录），
// 不进入快照。
package config

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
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
}

// Config 是持久化的完整配置。
type Config struct {
	Remote        Remote `json:"remote"`
	EncryptionKey string `json:"encryptionKey"`
	Theme         string `json:"theme"`
	LastBackup    string `json:"lastBackup"`
	LastRestore   string `json:"lastRestore"`

	// Sources 是备份子项选择（part ID -> 是否纳入）。nil 或缺 key 视为纳入，
	// 只有显式 false 才排除；与 backup 包的 selected 语义一致。
	Sources map[string]bool `json:"sources,omitempty"`

	// AutoBackup 开启后，软件运行期间按 AutoBackupHours 间隔自动备份。
	AutoBackup      bool `json:"autoBackup,omitempty"`
	AutoBackupHours int  `json:"autoBackupHours,omitempty"` // 0 视为 24

	// KeepSnapshots 是快照保留份数（本地与云端共用，可选 1/3/5/10，默认 3）。
	// 备份成功后，本地与云端各保留这么多份，超出部分从最旧的删起。
	KeepSnapshots int `json:"keepSnapshots,omitempty"`

	// LastFingerprint 是最近一次成功上传的快照内容指纹，LastBackupName 是它的文件名。
	// 内容没变化时据此跳过打包上传，避免每天堆一份一模一样的快照。
	LastFingerprint string `json:"lastFingerprint,omitempty"`
	LastBackupName  string `json:"lastBackupName,omitempty"`

	// InstalledRelease 记录最近一次成功安装的发行版 tag，InstalledReleaseAt 记录其发布时间。
	// 同版本号重新发布时，用它判断是否已经安装过，避免反复提示同一个更新。
	InstalledRelease   string `json:"installedRelease,omitempty"`
	InstalledReleaseAt string `json:"installedReleaseAt,omitempty"`
}

// AppName 是工具名，同时用作数据目录名与云端快照目录的默认值。
const AppName = "ai-config-backup"

// TimeLayout 是配置里记录备份/恢复时间的格式，界面解析与写回都用它。
const TimeLayout = "2006-01-02 15:04:05"

// HomeDir 返回当前用户的主目录。
func HomeDir() (string, error) {
	return os.UserHomeDir()
}

// DataDir 返回工具数据目录 %APPDATA%\ai-config-backup（无 APPDATA 时退回主目录），
// 不存在则创建。旧版主目录数据由 MigrateFromHome 在应用启动时迁移。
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

// MigrateFromHome 把旧版主目录数据（~/.ai-config-backup）复制到当前数据目录：
// 只迁 config.json 与 snapshots/ 下的文件；旧目录保留不动，作为兜底。
// 当前目录已有 config.json 视为已迁移，跳过。应用启动时调用一次。
func MigrateFromHome() {
	dir, err := DataDir()
	if err != nil {
		return
	}
	home, err := HomeDir()
	if err != nil {
		return
	}
	old := filepath.Join(home, ".ai-config-backup")
	oldCfg := filepath.Join(old, "config.json")
	if _, err := os.Stat(oldCfg); err != nil {
		return // 旧目录不存在或没有配置，无需迁移
	}
	newCfg := filepath.Join(dir, "config.json")
	if _, err := os.Stat(newCfg); err == nil {
		return // 已迁移过
	}
	data, err := os.ReadFile(oldCfg)
	if err != nil {
		return
	}
	if err := os.WriteFile(newCfg, data, 0o600); err != nil {
		return
	}
	entries, err := os.ReadDir(filepath.Join(old, "snapshots"))
	if err != nil {
		return
	}
	newSnap := filepath.Join(dir, "snapshots")
	if err := os.MkdirAll(newSnap, 0o700); err != nil {
		return
	}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		b, err := os.ReadFile(filepath.Join(old, "snapshots", e.Name()))
		if err != nil {
			continue
		}
		_ = os.WriteFile(filepath.Join(newSnap, e.Name()), b, 0o600)
	}
}

// SnapshotsDir 返回本地快照目录 ~/.ai-config-backup/snapshots。
func SnapshotsDir() (string, error) {
	dir, err := DataDir()
	if err != nil {
		return "", err
	}
	snap := filepath.Join(dir, "snapshots")
	if err := os.MkdirAll(snap, 0o700); err != nil {
		return "", err
	}
	return snap, nil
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
// 保留份数与自动备份间隔都会归一到可选值，旧配置的任意值不会让下拉框显示空白。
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
