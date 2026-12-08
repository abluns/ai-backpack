package appservice

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/abluns/ai-backpack/internal/backup"
	"github.com/abluns/ai-backpack/internal/ccswitch"
	"github.com/abluns/ai-backpack/internal/config"
	"github.com/abluns/ai-backpack/internal/restore"
	"github.com/abluns/ai-backpack/internal/webdav"
)

// App 是暴露给界面的服务。
type App struct{}

const (
	// defaultRemoteDir 是未配置时云端快照目录的默认值。
	defaultRemoteDir = config.AppName
)

// NewApp 创建服务实例。
func NewApp() *App { return &App{} }

// NewClient 是配置到 WebDAV 客户端的唯一转换点：按配置决定是否跳过证书校验。
func NewClient(cfg *config.Config) *webdav.Client {
	client := webdav.New(cfg.Remote.URL, cfg.Remote.Username, config.EffectivePassword(cfg))
	if cfg.Remote.InsecureTLS {
		client.SkipTLSVerify()
	}
	return client
}

// GetConfig 读取当前配置。
func (a *App) GetConfig() (*config.Config, error) {
	return config.LoadOrCreate()
}

// SourceSelectionInfo 是界面渲染备份内容多选框所需的数据。
type SourceSelectionInfo struct {
	ID    string              `json:"id"`
	Title string              `json:"title"`
	Desc  string              `json:"desc"`
	Found bool                `json:"found"`
	Parts []PartSelectionInfo `json:"parts"`
}

// PartSelectionInfo 是来源下的一个可勾选子项。
type PartSelectionInfo struct {
	ID      string `json:"id"`
	Title   string `json:"title"`
	Found   bool   `json:"found"`
	Checked bool   `json:"checked"`
}

// DiscoverSources 检测本机可备份的来源与子项，并结合当前配置的选中状态返回。
func (a *App) DiscoverSources() ([]SourceSelectionInfo, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	cfg, err := config.LoadOrCreate()
	if err != nil {
		return nil, err
	}
	infos := backup.DiscoverSources(home)
	out := make([]SourceSelectionInfo, 0, len(infos))
	for _, s := range infos {
		si := SourceSelectionInfo{ID: s.ID, Title: s.Title, Desc: s.Desc, Found: s.Found, Parts: []PartSelectionInfo{}}
		for _, p := range s.Parts {
			si.Parts = append(si.Parts, PartSelectionInfo{
				ID: p.ID, Title: p.Title, Found: p.Found,
				Checked: backup.Selected(cfg.Sources, p.ID),
			})
		}
		out = append(out, si)
	}
	return out, nil
}

// SaveConfig 保存配置。
func (a *App) SaveConfig(cfg *config.Config) error {
	if cfg.Theme == "" {
		cfg.Theme = "light"
	}
	return config.Save(cfg)
}

// ClearConfig 清除配置。
func (a *App) ClearConfig() error {
	return config.Clear()
}

// TestConnection 测试 WebDAV 连接。
func (a *App) TestConnection() error {
	cfg, err := config.LoadOrCreate()
	if err != nil {
		return err
	}
	if err := ValidateRemote(cfg); err != nil {
		return err
	}
	return NewClient(cfg).TestConnection()
}

// BackupResult 是备份操作的返回结果。
type BackupResult struct {
	Filename string `json:"filename"`
	Files    int    `json:"files"`
	Size     string `json:"size"`
	Local    string `json:"local"`
	// Skipped 表示内容与最近一次成功上传的快照一致，本次没有打包也没有上传。
	Skipped bool `json:"skipped,omitempty"`
	// Warnings 是备份成功但值得告知的信息，例如目标在主目录外的链接未被记录。
	Warnings []string `json:"warnings,omitempty"`
}

// ValidateRemote 校验 WebDAV 配置是否完整。
func ValidateRemote(cfg *config.Config) error {
	var missing []string
	if strings.TrimSpace(cfg.Remote.URL) == "" {
		missing = append(missing, "服务器地址")
	}
	if strings.TrimSpace(cfg.Remote.Username) == "" {
		missing = append(missing, "账户")
	}
	if strings.TrimSpace(config.EffectivePassword(cfg)) == "" {
		missing = append(missing, "密码")
	}
	if len(missing) > 0 {
		return fmt.Errorf("WebDAV 配置不完整，缺少：%s", strings.Join(missing, "、"))
	}
	return validateWebDAVURL(cfg.Remote.URL)
}

// validateWebDAVURL 校验地址结构：scheme 须为 http/https、主机非空、端口在 1-65535。
// 只做结构校验，不校验域名/IP 字符，避免误伤 nas.local、IPv6 等局域网写法。
func validateWebDAVURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("WebDAV 地址格式不正确：%w", err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return fmt.Errorf("WebDAV 地址须以 http:// 或 https:// 开头")
	}
	if u.Hostname() == "" {
		return fmt.Errorf("WebDAV 地址缺少服务器地址")
	}
	if port := u.Port(); port != "" {
		n, err := strconv.Atoi(port)
		if err != nil || n < 1 || n > 65535 {
			return fmt.Errorf("WebDAV 地址端口须在 1-65535 之间")
		}
	}
	return nil
}

// Backup 打包本机配置并上传。上传前先校验并测试 WebDAV，通过后才产生本地备份。
func (a *App) Backup() (*BackupResult, error) {
	return a.BackupContext(context.Background(), nil, nil, nil)
}

// BackupContext 与 Backup 相同，额外支持指定配置、取消与进度回调。
// cfgOverride 非 nil 时用它（表单里刚填但未保存的地址/密码也能直接备份），
// 否则从磁盘读取。onStage 在进入新阶段时回调："prepare" 收集打包、"upload" 上传；
// onProgress 在上传时回调 (已发送字节, 总字节)。两个回调都可为 nil。
func (a *App) BackupContext(ctx context.Context, cfgOverride *config.Config,
	onStage func(stage string), onProgress func(done, total int64)) (*BackupResult, error) {
	stage := func(s string) {
		if onStage != nil {
			onStage(s)
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	stage("prepare")
	cfg := cfgOverride
	if cfg == nil {
		loaded, err := config.LoadOrCreate()
		if err != nil {
			return nil, err
		}
		cfg = loaded
	}
	if err := ValidateRemote(cfg); err != nil {
		return nil, err
	}
	client := NewClient(cfg)
	if err := client.TestConnection(); err != nil {
		return nil, fmt.Errorf("WebDAV 连接失败，请检查地址、账号和密码：%w", err)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}

	var extras []backup.ExtraFile
	// CC Switch 的配置表同样受「备份内容」勾选控制，取消勾选时不导出、不上传。
	dbPath := filepath.Join(home, ".cc-switch", "cc-switch.db")
	if backup.Selected(cfg.Sources, "ccswitch.config") {
		if _, err := os.Stat(dbPath); err == nil {
			data, err := ccswitch.Export(dbPath)
			if err != nil {
				return nil, fmt.Errorf("导出 CC Switch 配置: %w", err)
			}
			extras = append(extras, backup.ExtraFile{Snap: "cc-switch/config-tables.json", Data: data})
		}
	}

	snap, err := backup.BuildSelected(home, cfg.EncryptionKey, cfg.Sources, extras)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	// 内容与上次成功上传的快照一致时不再打包上传，避免自动备份天天堆一份相同的快照。
	// 只有能确认云端仍存有那份快照时才跳过，否则照常上传（例如用户删了云端快照）。
	if ShouldSkipBackup(cfg, snap.Fingerprint) {
		if remoteHas(client, remoteDirOf(cfg), cfg.LastBackupName) {
			cfg.LastBackup = time.Now().Format(config.TimeLayout)
			if err := config.Save(cfg); err != nil {
				return nil, err
			}
			return &BackupResult{
				Filename: cfg.LastBackupName,
				Files:    snap.Files,
				Size:     formatSize(int64(len(snap.Data))),
				Local:    "",
				Skipped:  true,
			}, nil
		}
	}

	local, err := backup.SaveLocal(snap)
	if err != nil {
		return nil, err
	}
	PruneLocalSnapshots(cfg.KeepSnapshots, snap.Filename)

	remoteDir := remoteDirOf(cfg)
	if err := client.MkdirAll(remoteDir); err != nil {
		return nil, fmt.Errorf("创建远端目录: %w", err)
	}
	stage("upload")
	if err := client.UploadContextProgress(ctx, remoteDir+"/"+snap.Filename, snap.Data, onProgress); err != nil {
		return nil, fmt.Errorf("上传快照: %w", err)
	}

	// 按保留份数清理最旧的云端快照；清理失败不影响本次备份。
	if cfg.KeepSnapshots > 0 {
		pruneRemoteSnapshots(client, remoteDir, cfg.KeepSnapshots)
	}

	cfg.LastBackup = time.Now().Format(config.TimeLayout)
	cfg.LastFingerprint = snap.Fingerprint
	cfg.LastBackupName = snap.Filename
	if err := config.Save(cfg); err != nil {
		return nil, err
	}

	return &BackupResult{
		Filename: snap.Filename,
		Files:    snap.Files,
		Size:     formatSize(int64(len(snap.Data))),
		Local:    local,
		Warnings: snap.Warnings,
	}, nil
}

// remoteDirOf 返回云端根目录，未配置时用默认值。
func remoteDirOf(cfg *config.Config) string {
	if dir := cfg.Remote.RootDir; dir != "" {
		return dir
	}
	return defaultRemoteDir
}

// ShouldSkipBackup 报告本次内容是否与上次成功上传的一致（可直接跳过打包与上传）。
// 只比内容指纹与快照名；云端是否还存有那份快照由调用方再确认。
func ShouldSkipBackup(cfg *config.Config, fingerprint string) bool {
	return fingerprint != "" && cfg.LastFingerprint == fingerprint && cfg.LastBackupName != ""
}

// remoteHas 检查云端是否仍存在指定快照。列表失败按"不存在"处理，宁可多传一份。
func remoteHas(client *webdav.Client, remoteDir, name string) bool {
	files, err := client.List(remoteDir)
	if err != nil {
		return false
	}
	for _, f := range files {
		if f.Name == name {
			return true
		}
	}
	return false
}

// PruneLocalSnapshots 按保留份数清理最旧的本地快照（与云端共用同一个份数）。
// 快照名以时间戳命名，字典序即时间序；清理失败静默忽略。
func PruneLocalSnapshots(keep int, justSaved string) {
	if keep < 1 {
		return
	}
	keep = config.NormalizeKeep(keep)
	dir, err := config.SnapshotsDir()
	if err != nil {
		return
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	var names []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasPrefix(e.Name(), backup.SnapshotPrefix) {
			names = append(names, e.Name())
		}
	}
	if len(names) <= keep {
		return
	}
	sort.Strings(names)
	for _, name := range names[:len(names)-keep] {
		if name == justSaved {
			continue
		}
		_ = os.Remove(filepath.Join(dir, name))
	}
}

// pruneRemoteSnapshots 按 keep 份保留云端快照，删除更早的（份数与本地共用）。
// 快照名以时间戳命名，字典序即时间序；清理失败静默忽略，不影响备份。
func pruneRemoteSnapshots(client *webdav.Client, remoteDir string, keep int) {
	if keep < 1 {
		return
	}
	keep = config.NormalizeKeep(keep)
	files, err := client.List(remoteDir)
	if err != nil {
		return
	}
	var names []string
	for _, f := range files {
		if ValidSnapshotName(f.Name) {
			names = append(names, f.Name)
		}
	}
	if len(names) <= keep {
		return
	}
	sort.Strings(names)
	for _, name := range names[:len(names)-keep] {
		_ = client.Delete(remoteDir + "/" + name)
	}
}

// RemoteSnapshot 是远端快照列表项。
type RemoteSnapshot struct {
	Name         string `json:"name"`
	Size         string `json:"size"`
	LastModified string `json:"lastModified"`
}

// ListRemoteSnapshots 列出远端快照。
func (a *App) ListRemoteSnapshots() ([]RemoteSnapshot, error) {
	cfg, err := config.LoadOrCreate()
	if err != nil {
		return nil, err
	}
	if cfg.Remote.URL == "" {
		return nil, fmt.Errorf("请先填写 WebDAV 服务器地址")
	}
	client := NewClient(cfg)
	remoteDir := remoteDirOf(cfg)
	files, err := client.List(remoteDir)
	if err != nil {
		return nil, err
	}
	var out []RemoteSnapshot
	for _, f := range files {
		if !strings.HasPrefix(f.Name, backup.SnapshotPrefix) {
			continue
		}
		out = append(out, RemoteSnapshot{Name: f.Name, Size: formatSize(f.Size), LastModified: f.LastModified})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name > out[j].Name })
	return out, nil
}

// RestoreResult 是恢复操作的返回结果。
type RestoreResult struct {
	Written      int      `json:"written"`
	Overwritten  int      `json:"overwritten"`
	Skipped      int      `json:"skipped"`
	Failed       int      `json:"failed"`
	MergedFiles  int      `json:"mergedFiles"`
	MergedItems  int      `json:"mergedItems"`
	LinksCreated int      `json:"linksCreated"`
	LinksSkipped int      `json:"linksSkipped"`
	Errors       []string `json:"errors"`
	SkillsBackup string   `json:"skillsBackup"`
}

// SnapshotInfo 是恢复确认界面显示的快照摘要（来自快照内的 manifest）。
type SnapshotInfo struct {
	Device    string   `json:"device"`
	CreatedAt string   `json:"createdAt"`
	Files     int      `json:"files"`
	Selection []string `json:"selection"`

	// LocalCached 表示本次恢复前本地已有该快照，直接用了本地副本、没有重新下载。
	LocalCached bool `json:"localCached,omitempty"`
	// LocalSaveErr 非空表示下载成功但写入本地副本失败；恢复仍可继续。
	LocalSaveErr string `json:"localSaveErr,omitempty"`
}

// peekData 解密并解析快照摘要。
func peekData(data []byte, key string) (*SnapshotInfo, error) {
	plain, err := restore.OpenSnapshot(data, key)
	if err != nil {
		return nil, err
	}
	pi, err := backup.PeekInfo(plain)
	if err != nil {
		return nil, err
	}
	return &SnapshotInfo{
		Device:    pi.Device,
		CreatedAt: pi.CreatedAt,
		Files:     pi.Files,
		Selection: pi.Selection,
	}, nil
}

// PeekLocal 读取本地快照的摘要，不解包文件。
func (a *App) PeekLocal(name string) (*SnapshotInfo, error) {
	dir, err := config.SnapshotsDir()
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		return nil, err
	}
	cfg, err := config.LoadOrCreate()
	if err != nil {
		return nil, err
	}
	return peekData(data, cfg.EncryptionKey)
}

// PeekRemote 读取远端快照的摘要与原始数据，供确认后恢复复用，避免二次下载。
// 策略：
//   - 本地已有同名且能正常解析的副本时，直接用本地副本，不再下载（慢速网盘下很关键）；
//   - 否则从云端下载，校验通过后写一份到本地快照目录，之后列表显示为「本地+云端」，
//     下一次恢复也不会重复下载。
//
// ctx 取消时中止下载；onDownload 回调 (已收字节, 总字节)，总字节未知时为 -1，可为 nil。
func (a *App) PeekRemote(ctx context.Context, name string, onDownload func(done, total int64)) (*SnapshotInfo, []byte, error) {
	cfg, err := config.LoadOrCreate()
	if err != nil {
		return nil, nil, err
	}
	var localPath string
	if dir, dirErr := config.SnapshotsDir(); dirErr == nil {
		localPath = filepath.Join(dir, name)
	}

	// 本地副本优先：能解析就说明内容是完整的，直接复用。
	if localPath != "" {
		if data, readErr := os.ReadFile(localPath); readErr == nil {
			if info, peekErr := peekData(data, cfg.EncryptionKey); peekErr == nil {
				info.LocalCached = true
				return info, data, nil
			}
			// 本地副本损坏，删掉后重新下载。
			_ = os.Remove(localPath)
		}
	}

	client := NewClient(cfg)
	remoteDir := remoteDirOf(cfg)
	data, err := client.DownloadContextProgress(ctx, remoteDir+"/"+name, onDownload)
	if err != nil {
		return nil, nil, err
	}
	info, err := peekData(data, cfg.EncryptionKey)
	if err != nil {
		return nil, nil, err
	}

	// 校验通过才落盘：本地也存一份，列表合并后会显示为「本地+云端」。
	if localPath != "" {
		if saveErr := backup.SaveBytes(localPath, data); saveErr != nil {
			info.LocalSaveErr = saveErr.Error()
		}
	}
	return info, data, nil
}

// RestoreFromData 从 PeekRemote 返回的快照数据执行恢复。
// onProgress 在每处理完一个条目后回调 (done, total)，可为 nil。
func (a *App) RestoreFromData(ctx context.Context, data []byte, onProgress func(done, total int)) (*RestoreResult, error) {
	cfg, err := config.LoadOrCreate()
	if err != nil {
		return nil, err
	}
	return a.applySnapshot(ctx, data, cfg.EncryptionKey, onProgress)
}

// RestoreFromRemote 从远端下载指定快照并恢复。
func (a *App) RestoreFromRemote(ctx context.Context, name string, onProgress func(done, total int)) (*RestoreResult, error) {
	cfg, err := config.LoadOrCreate()
	if err != nil {
		return nil, err
	}
	client := NewClient(cfg)
	remoteDir := remoteDirOf(cfg)
	data, err := client.DownloadContext(ctx, remoteDir+"/"+name)
	if err != nil {
		return nil, err
	}
	return a.applySnapshot(ctx, data, cfg.EncryptionKey, onProgress)
}

// RestoreLocal 从本地快照恢复。
func (a *App) RestoreLocal(ctx context.Context, name string, onProgress func(done, total int)) (*RestoreResult, error) {
	dir, err := config.SnapshotsDir()
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		return nil, err
	}
	cfg, err := config.LoadOrCreate()
	if err != nil {
		return nil, err
	}
	return a.applySnapshot(ctx, data, cfg.EncryptionKey, onProgress)
}

func (a *App) applySnapshot(ctx context.Context, data []byte, key string, onProgress func(done, total int)) (*RestoreResult, error) {
	plain, err := restore.OpenSnapshot(data, key)
	if err != nil {
		return nil, err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	r, err := restore.Restore(ctx, plain, home, onProgress)
	if err != nil && !errors.Is(err, restore.ErrCancelled) {
		return nil, err
	}
	if r == nil {
		return nil, err
	}
	if err == nil {
		cfg, cfgErr := config.LoadOrCreate()
		if cfgErr == nil {
			cfg.LastRestore = time.Now().Format(config.TimeLayout)
			_ = config.Save(cfg)
		}
	}
	return &RestoreResult{
		Written: r.Written, Overwritten: r.Overwritten,
		Skipped: r.Skipped, Failed: r.Failed,
		MergedFiles: r.MergedFiles, MergedItems: r.MergedItems,
		LinksCreated: r.LinksCreated, LinksSkipped: r.LinksSkipped,
		Errors: r.Errors, SkillsBackup: r.SkillsBackup,
	}, err
}

// ListLocalSnapshots 列出本地快照文件名。
func (a *App) ListLocalSnapshots() ([]string, error) {
	dir, err := config.SnapshotsDir()
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasPrefix(e.Name(), backup.SnapshotPrefix) {
			out = append(out, e.Name())
		}
	}
	sort.Sort(sort.Reverse(sort.StringSlice(out)))
	return out, nil
}

// DeleteResult 是删除操作的返回结果。Local/Remote 取值：deleted / absent / skipped / failed。
type DeleteResult struct {
	Name   string   `json:"name"`
	Local  string   `json:"local"`
	Remote string   `json:"remote"`
	Errors []string `json:"errors"`
}

// ValidSnapshotName 校验快照文件名，只允许本工具产出的固定格式，挡住路径穿越。
func ValidSnapshotName(name string) bool {
	if name == "" || name == "." || name == ".." {
		return false
	}
	if filepath.Base(name) != name {
		return false
	}
	if !strings.HasPrefix(name, backup.SnapshotPrefix) {
		return false
	}
	return strings.HasSuffix(name, ".zip") || strings.HasSuffix(name, ".zip.enc")
}

// DeleteSnapshot 删除指定快照。无论从本地还是云端列表触发，都同时删除两侧的同名文件，
// 避免一侧残留形成孤儿。单侧失败不影响另一侧，结果逐侧报告，可重试。
func (a *App) DeleteSnapshot(name string) (*DeleteResult, error) {
	if !ValidSnapshotName(name) {
		return nil, fmt.Errorf("非法的快照文件名: %q", name)
	}
	result := &DeleteResult{Name: name, Local: "absent", Remote: "skipped", Errors: []string{}}

	dir, err := config.SnapshotsDir()
	if err != nil {
		return nil, err
	}
	path := filepath.Join(dir, name)
	if _, err := os.Stat(path); err == nil {
		if err := os.Remove(path); err != nil {
			result.Local = "failed"
			result.Errors = append(result.Errors, "本地删除失败: "+err.Error())
		} else {
			result.Local = "deleted"
		}
	} else if !os.IsNotExist(err) {
		result.Local = "failed"
		result.Errors = append(result.Errors, "本地检查失败: "+err.Error())
	}

	cfg, err := config.LoadOrCreate()
	if err != nil {
		return nil, err
	}
	if cfg.Remote.URL == "" {
		return result, nil
	}
	client := NewClient(cfg)
	remoteDir := remoteDirOf(cfg)
	if err := client.Delete(remoteDir + "/" + name); err != nil {
		result.Remote = "failed"
		result.Errors = append(result.Errors, "云端删除失败: "+err.Error())
	} else {
		result.Remote = "deleted"
	}
	return result, nil
}

func formatSize(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	v := float64(n)
	for _, u := range []string{"KB", "MB", "GB"} {
		v /= unit
		if v < unit {
			return fmt.Sprintf("%.2f %s", v, u)
		}
	}
	return fmt.Sprintf("%.2f TB", v/unit)
}
