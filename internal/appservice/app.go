package appservice

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/abluns/ai-backpack/internal/backup"
	"github.com/abluns/ai-backpack/internal/ccswitch"
	"github.com/abluns/ai-backpack/internal/config"
	"github.com/abluns/ai-backpack/internal/restore"
	"github.com/abluns/ai-backpack/internal/toolmode"
	"github.com/abluns/ai-backpack/internal/webdav"
)

// defaultRemoteDir 是未配置时云端快照目录的默认值。
const defaultRemoteDir = config.AppName

// App 是暴露给界面的服务。
type App struct{}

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

// loadSnapshotDir 读取配置并解析本地快照目录，供需要「配置 + 本地目录」的操作共用。
func loadSnapshotDir() (*config.Config, string, error) {
	cfg, err := config.LoadOrCreate()
	if err != nil {
		return nil, "", err
	}
	dir, err := config.SnapshotsDirFor(cfg.LocalDir)
	if err != nil {
		return nil, "", err
	}
	return cfg, dir, nil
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
// 检测按当前技能管理模式过滤来源（Magpie 模式不展示 agents 与 ccswitch）。
func (a *App) DiscoverSources() ([]SourceSelectionInfo, error) {
	mode, _ := toolmode.DetectMode()
	return a.DiscoverSourcesForMode(mode)
}

// DiscoverSourcesForMode 按指定技能管理模式返回来源与子项选择状态。
func (a *App) DiscoverSourcesForMode(mode toolmode.Mode) ([]SourceSelectionInfo, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	cfg, err := config.LoadOrCreate()
	if err != nil {
		return nil, err
	}
	infos := backup.DiscoverSourcesWithMode(home, mode)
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
	// Skipped 表示内容与上次本地快照一致，本次没有写入新的本地文件。
	Skipped bool `json:"skipped,omitempty"`
	// Uploaded 表示本次快照已同步到云端（可能是新上传，也可能是指定快照上传）。
	Uploaded bool `json:"uploaded,omitempty"`
	// UploadErr 非空表示本地快照已保存，但上传云端失败；本地备份仍算成功。
	UploadErr string `json:"uploadError,omitempty"`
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

// Backup 打包本机配置并保存本地快照；云端上传可用时一并上传。
func (a *App) Backup() (*BackupResult, error) {
	return a.BackupContext(context.Background(), nil, nil, nil)
}

// BackupContext 与 Backup 相同，额外支持指定配置、取消与进度回调。
// cfgOverride 非 nil 时用它（表单里刚填但未保存的地址/密码也能直接备份），
// 否则从磁盘读取。onStage 在进入新阶段时回调："prepare" 收集打包、"upload" 上传；
// onProgress 在上传时回调 (已发送字节, 总字节)。两个回调都可为 nil。
//
// 本地写入是成功判据：打包并写入本地快照后才尝试上传。未配置 WebDAV、
// 关闭云端上传或上传失败都不影响本次本地备份，只在结果里给出 UploadErr。
func (a *App) BackupContext(ctx context.Context, cfgOverride *config.Config,
	onStage func(stage string), onProgress func(done, total int64)) (*BackupResult, error) {
	stage := func(s string) {
		if onStage != nil {
			onStage(s)
		}
	}
	mode, err := toolmode.DetectMode()
	if err != nil {
		return nil, err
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
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}

	var extras []backup.ExtraFile
	// CC Switch 的配置表同样受「备份内容」勾选控制，取消勾选或 Magpie 模式下不导出。
	dbPath := filepath.Join(home, ".cc-switch", "cc-switch.db")
	if mode.UsesCCSwitch() && backup.Selected(cfg.Sources, "ccswitch.config") {
		if _, err := os.Stat(dbPath); err == nil {
			data, err := ccswitch.Export(dbPath)
			if err != nil {
				return nil, fmt.Errorf("导出 CC Switch 配置: %w", err)
			}
			extras = append(extras, backup.ExtraFile{Snap: "cc-switch/config-tables.json", Data: data})
		}
	}

	snap, err := backup.BuildSelectedWithMode(home, cfg.EncryptionKey, cfg.Sources, extras, mode)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	localDir, err := config.SnapshotsDirFor(cfg.LocalDir)
	if err != nil {
		return nil, err
	}
	localPath := filepath.Join(localDir, cfg.LastBackupName)

	// 内容与上次本地快照一致且该文件仍在时，不再写入本地；有云端时只检查/上传。
	// 云端是否还存有那份快照用列表差异判断，不依赖持久化上传队列。
	if ShouldSkipBackup(cfg, snap.Fingerprint) {
		if _, statErr := os.Stat(localPath); statErr == nil {
			res := &BackupResult{
				Filename: cfg.LastBackupName,
				Files:    snap.Files,
				Size:     formatSize(int64(len(snap.Data))),
				Local:    localPath,
				Skipped:  true,
			}
			if UploadEnabled(cfg) {
				client := NewClient(cfg)
				if !remoteHas(client, remoteDirOf(cfg), cfg.LastBackupName) {
					name := cfg.LastBackupName
					stage("upload")
					uploaded, uploadErr := a.uploadLocalMirror(ctx, cfg, name, onProgress)
					res.Uploaded = uploaded
					if uploaded {
						cfg.LastUpload = time.Now().Format(config.TimeLayout)
					}
					if uploadErr != nil {
						if ctx.Err() != nil {
							return nil, ctx.Err()
						}
						res.UploadErr = uploadErr.Error()
					}
				} else {
					// 云端已有这份快照：不重复上传，但仍按当前份数清理云端旧快照，
					// 否则调小份数后云端会一直留着超额文件。
					pruneRemoteSnapshots(client, remoteDirOf(cfg), cfg.KeepSnapshots,
						nameSet([]string{cfg.LastBackupName}))
				}
			}
			cfg.LastBackup = time.Now().Format(config.TimeLayout)
			if err := config.Save(cfg); err != nil {
				return nil, err
			}
			// 内容未变时不写入新文件，但保留份数可能刚被调小，仍需按当前份数清理。
			pruneLocalSnapshotsIn(localDir, cfg.KeepSnapshots, cfg.LastBackupName)
			return res, nil
		}
	}

	local, err := backup.SaveLocal(cfg.LocalDir, snap)
	if err != nil {
		return nil, err
	}
	pruneLocalSnapshotsIn(localDir, cfg.KeepSnapshots, snap.Filename)

	// 本地写入成功即视为备份成功：先落状态，再尝试上传云端。
	cfg.LastBackup = time.Now().Format(config.TimeLayout)
	cfg.LastFingerprint = snap.Fingerprint
	cfg.LastBackupName = snap.Filename
	if err := config.Save(cfg); err != nil {
		return nil, err
	}

	res := &BackupResult{
		Filename: snap.Filename,
		Files:    snap.Files,
		Size:     formatSize(int64(len(snap.Data))),
		Local:    local,
	}
	if !UploadEnabled(cfg) {
		return res, nil
	}

	stage("upload")
	if err := uploadToRemote(ctx, cfg, snap.Filename, snap.Data, onProgress); err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		res.UploadErr = err.Error()
		return res, nil
	}
	res.Uploaded = true
	cfg.LastUpload = time.Now().Format(config.TimeLayout)
	if err := config.Save(cfg); err != nil {
		return nil, err
	}
	return res, nil
}

// UploadEnabled 报告当前配置是否应当上传云端：WebDAV 配置完整且用户没有关闭上传。
// 这只决定备份时是否自动上传；手动「上传到云端」仍可在配置完整时执行。
func UploadEnabled(cfg *config.Config) bool {
	return !cfg.Remote.UploadDisabled && ValidateRemote(cfg) == nil
}

// uploadToRemote 把一份快照数据上传到云端，成功后按保留份数清理云端旧快照；
// 本次上传的文件名会被保护，不会刚传完就被清理。
func uploadToRemote(ctx context.Context, cfg *config.Config, name string, data []byte,
	onProgress func(done, total int64)) error {
	client := NewClient(cfg)
	remoteDir := remoteDirOf(cfg)
	if err := client.MkdirAll(remoteDir); err != nil {
		return fmt.Errorf("创建云端目录失败: %w", err)
	}
	if err := uploadOne(ctx, client, remoteDir, name, data, onProgress); err != nil {
		return err
	}
	pruneRemoteSnapshots(client, remoteDir, cfg.KeepSnapshots, nameSet([]string{name}))
	return nil
}

// uploadOne 把一份数据上传到已建好的远端目录下；上传失败的提示文案在此统一。
// 快照上传成功后再写一份设备名旁文件；旁文件失败不影响快照本身。
func uploadOne(ctx context.Context, client *webdav.Client, remoteDir, name string, data []byte,
	onProgress func(done, total int64)) error {
	if err := client.UploadContextProgress(ctx, remoteDir+"/"+name, data, onProgress); err != nil {
		return fmt.Errorf("上传云端失败: %w", err)
	}
	uploadSnapshotMeta(ctx, client, remoteDir, name)
	return nil
}

// snapshotMetaName 是快照设备名旁文件的远端文件名。用 .json 结尾，
// ValidSnapshotName 会把它与真正的快照区分开。
func snapshotMetaName(name string) string {
	return name + ".meta.json"
}

// snapshotMeta 是快照旁文件的内容：记录生成这份快照的电脑名。
type snapshotMeta struct {
	Device string `json:"device"`
}

// uploadSnapshotMeta 在上传快照后写入设备名旁文件。这是尽力而为的附带信息：
// 失败只意味着其他电脑看不到设备名，不影响快照可用性。
func uploadSnapshotMeta(ctx context.Context, client *webdav.Client, remoteDir, name string) {
	device, err := os.Hostname()
	device = strings.TrimSpace(device)
	if err != nil || device == "" {
		return
	}
	data, err := json.Marshal(snapshotMeta{Device: device})
	if err != nil {
		return
	}
	_ = client.UploadContextProgress(ctx, remoteDir+"/"+snapshotMetaName(name), data, nil)
}

// readRemoteDevice 读取远端快照旁文件里的设备名；没有旁文件或读取失败时返回空。
// 旁文件很小，但慢网盘仍可能卡住，因此给单次请求设上限。
func readRemoteDevice(client *webdav.Client, remoteDir, name string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	data, err := client.DownloadContext(ctx, remoteDir+"/"+snapshotMetaName(name))
	if err != nil {
		return ""
	}
	var meta snapshotMeta
	if err := json.Unmarshal(data, &meta); err != nil {
		return ""
	}
	return strings.TrimSpace(meta.Device)
}

// uploadLocalMirror 把本地已有快照上传到云端。云端已存在时也直接覆盖上传，
// 内容相同不会造成数据损坏。
func (a *App) uploadLocalMirror(ctx context.Context, cfg *config.Config, name string,
	onProgress func(done, total int64)) (bool, error) {
	if !ValidSnapshotName(name) {
		return false, fmt.Errorf("非法的快照文件名: %q", name)
	}
	dir, err := config.SnapshotsDirFor(cfg.LocalDir)
	if err != nil {
		return false, err
	}
	data, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		return false, err
	}
	if err := uploadToRemote(ctx, cfg, name, data, onProgress); err != nil {
		return false, err
	}
	return true, nil
}

// remoteDirOf 返回云端根目录，未配置时用默认值。
func remoteDirOf(cfg *config.Config) string {
	if dir := cfg.Remote.RootDir; dir != "" {
		return dir
	}
	return defaultRemoteDir
}

// ShouldSkipBackup 报告本次内容是否与上次本地快照的一致（可跳过重复写入）。
// 只比内容指纹与快照名；本地文件是否还在、云端是否已备份由调用方确认。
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

// pruneLocalSnapshotsIn 按保留份数清理指定目录下最旧的本地快照。
// 快照名以时间戳命名，字典序即时间序；清理失败静默忽略。
func pruneLocalSnapshotsIn(dir string, keep int, justSaved string) {
	if keep < 1 {
		return
	}
	keep = config.NormalizeKeep(keep)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	var names []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasPrefix(e.Name(), config.SnapshotPrefix) {
			names = append(names, e.Name())
		}
	}
	if len(names) <= keep {
		return
	}
	sort.Strings(names)
	// 需要删除 len(names)-keep 份。若刚写入的那份恰好排在待删区（时钟回拨等），
	// 跳过它并继续删下一份，保证清理后正好剩 keep 份，而不是 keep+1 份。
	remove := len(names) - keep
	for _, name := range names {
		if remove == 0 {
			break
		}
		if name == justSaved {
			continue
		}
		// 删除失败不消耗配额：跳过这份继续删更早的，仍能收敛到 keep 份。
		if err := os.Remove(filepath.Join(dir, name)); err != nil {
			continue
		}
		remove--
	}
}

// nameSet 把名字切片转成集合，供 pruneRemoteSnapshots 保护刚上传的快照。
func nameSet(names []string) map[string]bool {
	set := make(map[string]bool, len(names))
	for _, name := range names {
		set[name] = true
	}
	return set
}

// pruneRemoteSnapshots 按 keep 份保留云端快照，删除更早的（份数与本地共用）。
// protect 中的名字不会被删除：手动上传的旧快照刚传完就被清理会让用户困惑。
// 快照名以时间戳命名，字典序即时间序；清理失败静默忽略，不影响备份。
// 返回实际删除的份数。
func pruneRemoteSnapshots(client *webdav.Client, remoteDir string, keep int, protect map[string]bool) int {
	if keep < 1 {
		return 0
	}
	keep = config.NormalizeKeep(keep)
	files, err := client.List(remoteDir)
	if err != nil {
		return 0
	}
	var names []string
	for _, f := range files {
		if ValidSnapshotName(f.Name) {
			names = append(names, f.Name)
		}
	}
	if len(names) <= keep {
		return 0
	}
	sort.Strings(names)
	remove := len(names) - keep
	removed := 0
	for _, name := range names {
		if remove == 0 {
			break
		}
		if protect[name] {
			continue
		}
		// 删除失败不消耗配额：跳过这份继续删更早的，仍能收敛到 keep 份。
		if err := client.Delete(remoteDir + "/" + name); err != nil {
			continue
		}
		// 旁文件跟随快照删除，失败不影响快照清理。
		_ = client.Delete(remoteDir + "/" + snapshotMetaName(name))
		removed++
		remove--
	}
	return removed
}

// PruneLocalToKeep 按当前配置的目录与保留份数清理本地快照，保留最新的若干份。
// 改了保留份数后应立即调用，否则旧的超额快照会一直留在列表里。
func (a *App) PruneLocalToKeep() {
	cfg, dir, err := loadSnapshotDir()
	if err != nil {
		return
	}
	pruneLocalSnapshotsIn(dir, cfg.KeepSnapshots, "")
}

// PruneRemoteToKeep 按当前保留份数清理云端快照，返回删除的份数。
// WebDAV 未配置完整时不做任何事；cfgOverride 非 nil 时用它表单里的连接信息。
func (a *App) PruneRemoteToKeep(cfgOverride *config.Config) (int, error) {
	cfg, err := config.LoadOrCreate()
	if err != nil {
		return 0, err
	}
	if cfgOverride != nil {
		cfg.Remote = cfgOverride.Remote
	}
	if ValidateRemote(cfg) != nil {
		return 0, nil
	}
	return pruneRemoteSnapshots(NewClient(cfg), remoteDirOf(cfg), cfg.KeepSnapshots, nil), nil
}

// RemoteSnapshot 是远端快照列表项。
type RemoteSnapshot struct {
	Name         string `json:"name"`
	Size         string `json:"size"`
	LastModified string `json:"lastModified"`
	Device       string `json:"device,omitempty"`
}

// ListRemoteSnapshots 列出远端快照，并尽力补上生成设备的名称。
// 设备名来自上传时写入的旁文件；旧快照没有旁文件时 Device 为空。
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
	metaFiles := make(map[string]bool, len(files))
	for _, f := range files {
		if name, ok := snapshotNameFromMeta(f.Name); ok {
			metaFiles[name] = true
		}
	}
	var out []RemoteSnapshot
	for _, f := range files {
		if !ValidSnapshotName(f.Name) {
			continue
		}
		out = append(out, RemoteSnapshot{Name: f.Name, Size: formatSize(f.Size), LastModified: f.LastModified})
	}
	// 旁文件是独立的小对象，并发读取避免逐份排队拖慢慢网盘。
	const workers = 4
	sem := make(chan struct{}, workers)
	var wg sync.WaitGroup
	for i := range out {
		if !metaFiles[out[i].Name] {
			continue
		}
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			out[i].Device = readRemoteDevice(client, remoteDir, out[i].Name)
		}(i)
	}
	wg.Wait()
	sort.Slice(out, func(i, j int) bool { return out[i].Name > out[j].Name })
	return out, nil
}

// snapshotNameFromMeta 从旁文件名反推快照名；不是旁文件时返回 false。
func snapshotNameFromMeta(meta string) (string, bool) {
	name, ok := strings.CutSuffix(meta, ".meta.json")
	if !ok || !ValidSnapshotName(name) {
		return "", false
	}
	return name, true
}

// UploadSyncResult 是上传本地快照的结果。
type UploadSyncResult struct {
	Total    int      `json:"total"`
	Uploaded int      `json:"uploaded"`
	Failed   int      `json:"failed"`
	Errors   []string `json:"errors,omitempty"`
}

// UploadSnapshots 把指定的本地快照上传到云端。允许覆盖同名文件，
// 内容一致时覆盖不会造成损坏，也省去一次云端列表请求。
// cfgOverride 非 nil 时用它表单里刚填的 WebDAV 连接信息，其余状态仍以磁盘为准。
// onProgress 在每个文件开始/结束时回调 (done, total, name)，可为 nil；
// onBytes 在当前文件上传时回调 (已发送字节, 该文件总字节)，可为 nil。
// ctx 取消时停止后续文件，已上传的保留。
func (a *App) UploadSnapshots(ctx context.Context, cfgOverride *config.Config, names []string,
	onProgress func(done, total int, name string), onBytes func(done, total int64)) (*UploadSyncResult, error) {
	cfg, err := config.LoadOrCreate()
	if err != nil {
		return nil, err
	}
	if cfgOverride != nil {
		cfg.Remote = cfgOverride.Remote
	}
	if err := ValidateRemote(cfg); err != nil {
		return nil, fmt.Errorf("请先完成 WebDAV 配置：%w", err)
	}
	dir, err := config.SnapshotsDirFor(cfg.LocalDir)
	if err != nil {
		return nil, err
	}
	client := NewClient(cfg)
	remoteDir := remoteDirOf(cfg)
	if err := client.MkdirAll(remoteDir); err != nil {
		return nil, fmt.Errorf("创建云端目录失败: %w", err)
	}
	result := &UploadSyncResult{Total: len(names)}
	progress := func(done int, name string) {
		if onProgress != nil {
			onProgress(done, len(names), name)
		}
	}
	for i, name := range names {
		if err := ctx.Err(); err != nil {
			return result, err
		}
		progress(i, name)
		if !ValidSnapshotName(name) {
			result.Failed++
			result.Errors = append(result.Errors, "跳过非法文件名："+name)
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			result.Failed++
			result.Errors = append(result.Errors, name+"："+err.Error())
			continue
		}
		if onBytes != nil {
			onBytes(0, int64(len(data)))
		}
		if err := uploadOne(ctx, client, remoteDir, name, data, onBytes); err != nil {
			if ctx.Err() != nil {
				return result, ctx.Err()
			}
			result.Failed++
			result.Errors = append(result.Errors, name+"："+err.Error())
			continue
		}
		result.Uploaded++
		progress(i+1, name)
	}
	pruneRemoteSnapshots(client, remoteDir, cfg.KeepSnapshots, nameSet(names))
	if result.Uploaded > 0 {
		cfg.LastUpload = time.Now().Format(config.TimeLayout)
		if err := config.Save(cfg); err != nil {
			return result, err
		}
	}
	return result, nil
}

// RestoreResult 是恢复操作的返回结果。
type RestoreResult struct {
	Written      int      `json:"written"`
	Overwritten  int      `json:"overwritten"`
	Skipped      int      `json:"skipped"`
	Failed       int      `json:"failed"`
	MergedFiles  int      `json:"mergedFiles"`
	MergedItems  int      `json:"mergedItems"`
	Errors       []string `json:"errors"`
	SkillsBackup string   `json:"skillsBackup"`
	RestoreHint  string   `json:"restoreHint,omitempty"`
}

// SnapshotInfo 是恢复确认界面显示的快照摘要（来自快照内的 manifest）。
type SnapshotInfo struct {
	Device      string   `json:"device"`
	CreatedAt   string   `json:"createdAt"`
	Files       int      `json:"files"`
	Selection   []string `json:"selection"`
	HasCCSwitch bool     `json:"hasCCSwitch,omitempty"`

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
		Device:      pi.Device,
		CreatedAt:   pi.CreatedAt,
		Files:       pi.Files,
		Selection:   pi.Selection,
		HasCCSwitch: pi.HasCCSwitch,
	}, nil
}

// PeekLocal 读取本地快照的摘要，不解包文件。
func (a *App) PeekLocal(name string) (*SnapshotInfo, error) {
	if _, err := toolmode.DetectMode(); err != nil {
		return nil, err
	}
	cfg, dir, err := loadSnapshotDir()
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(filepath.Join(dir, name))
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
	if _, err := toolmode.DetectMode(); err != nil {
		return nil, nil, err
	}
	cfg, err := config.LoadOrCreate()
	if err != nil {
		return nil, nil, err
	}
	var localPath string
	if dir, dirErr := config.SnapshotsDirFor(cfg.LocalDir); dirErr == nil {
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
	mode, err := toolmode.DetectMode()
	if err != nil {
		return nil, err
	}
	cfg, err := config.LoadOrCreate()
	if err != nil {
		return nil, err
	}
	return a.applySnapshot(ctx, data, cfg.EncryptionKey, mode, onProgress)
}

// RestoreFromRemote 从远端下载指定快照并恢复。
func (a *App) RestoreFromRemote(ctx context.Context, name string, onProgress func(done, total int)) (*RestoreResult, error) {
	mode, err := toolmode.DetectMode()
	if err != nil {
		return nil, err
	}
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
	return a.applySnapshot(ctx, data, cfg.EncryptionKey, mode, onProgress)
}

// RestoreLocal 从本地快照恢复。
func (a *App) RestoreLocal(ctx context.Context, name string, onProgress func(done, total int)) (*RestoreResult, error) {
	mode, err := toolmode.DetectMode()
	if err != nil {
		return nil, err
	}
	cfg, dir, err := loadSnapshotDir()
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		return nil, err
	}
	return a.applySnapshot(ctx, data, cfg.EncryptionKey, mode, onProgress)
}

func (a *App) applySnapshot(ctx context.Context, data []byte, key string, mode toolmode.Mode, onProgress func(done, total int)) (*RestoreResult, error) {
	plain, err := restore.OpenSnapshot(data, key)
	if err != nil {
		return nil, err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	r, err := restore.RestoreWithMode(ctx, plain, home, mode, onProgress)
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
		Errors: r.Errors, SkillsBackup: r.SkillsBackup,
		RestoreHint: r.RestoreHint,
	}, err
}

// ListLocalSnapshots 列出本地快照文件名。
func (a *App) ListLocalSnapshots() ([]string, error) {
	_, dir, err := loadSnapshotDir()
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasPrefix(e.Name(), config.SnapshotPrefix) {
			out = append(out, e.Name())
		}
	}
	sort.Sort(sort.Reverse(sort.StringSlice(out)))
	return out, nil
}

// LocalSnapshotInfo 是本地快照的展示信息：生成设备与文件大小。
type LocalSnapshotInfo struct {
	Device string `json:"device"`
	Size   string `json:"size"`
}

// LocalSnapshotInfos 读取本地快照的生成设备名与大小，供快照列表展示。
// 设备名来自快照清单；读取、解密或解析失败的快照直接跳过，列表展示不受影响。
func (a *App) LocalSnapshotInfos(names []string) map[string]LocalSnapshotInfo {
	cfg, dir, err := loadSnapshotDir()
	if err != nil {
		return nil
	}
	out := make(map[string]LocalSnapshotInfo, len(names))
	for _, name := range names {
		if !ValidSnapshotName(name) {
			continue
		}
		path := filepath.Join(dir, name)
		data, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		info := LocalSnapshotInfo{Size: formatSize(int64(len(data)))}
		if parsed, err := peekData(data, cfg.EncryptionKey); err == nil {
			info.Device = strings.TrimSpace(parsed.Device)
		}
		out[name] = info
	}
	return out
}

// DeleteResult 各侧的删除状态取值。
const (
	StatusDeleted = "deleted" // 该侧文件已删除
	StatusAbsent  = "absent"  // 该侧本来就没有这份快照
	StatusSkipped = "skipped" // 该侧未启用（如云端未配置），未做任何操作
	StatusFailed  = "failed"  // 该侧操作失败，可重试
)

// DeleteResult 是删除操作的返回结果。Local/Remote 取值见上方状态常量。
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
	if !strings.HasPrefix(name, config.SnapshotPrefix) {
		return false
	}
	return strings.HasSuffix(name, ".zip") || strings.HasSuffix(name, ".zip.enc")
}

// DeleteSnapshot 删除指定快照。两侧都存在同名文件时一起删除；
// 只有一侧存在时只删那一侧，另一侧不受影响。单侧失败不影响另一侧，
// 结果逐侧报告，可重试。
func (a *App) DeleteSnapshot(name string) (*DeleteResult, error) {
	if !ValidSnapshotName(name) {
		return nil, fmt.Errorf("非法的快照文件名: %q", name)
	}
	result := &DeleteResult{Name: name, Local: StatusAbsent, Remote: StatusSkipped, Errors: []string{}}

	cfg, dir, err := loadSnapshotDir()
	if err != nil {
		return nil, err
	}
	localPath := filepath.Join(dir, name)
	if _, err := os.Stat(localPath); err == nil {
		if err := os.Remove(localPath); err != nil {
			result.Local = StatusFailed
			result.Errors = append(result.Errors, "本地删除失败: "+err.Error())
		} else {
			result.Local = StatusDeleted
		}
	} else if !os.IsNotExist(err) {
		result.Local = StatusFailed
		result.Errors = append(result.Errors, "本地检查失败: "+err.Error())
	}

	if ValidateRemote(cfg) != nil {
		return result, nil
	}
	// 先确认云端确有同名文件再删：只有本地的那份不该向云端发 DELETE。
	client := NewClient(cfg)
	remoteDir := remoteDirOf(cfg)
	files, err := client.List(remoteDir)
	if err != nil {
		result.Remote = StatusFailed
		result.Errors = append(result.Errors, "云端列表获取失败: "+err.Error())
		return result, nil
	}
	found := false
	for _, f := range files {
		if f.Name == name {
			found = true
			break
		}
	}
	if !found {
		result.Remote = StatusAbsent
		return result, nil
	}
	if err := client.Delete(remoteDir + "/" + name); err != nil {
		result.Remote = StatusFailed
		result.Errors = append(result.Errors, "云端删除失败: "+err.Error())
	} else {
		result.Remote = StatusDeleted
		// 旁文件跟随快照删除，失败不影响快照删除结果。
		_ = client.Delete(remoteDir + "/" + snapshotMetaName(name))
	}
	return result, nil
}

// formatSize 把字节数转成紧凑的大小标签，单位与数字之间不留空格，
// 快照卡片里可以直接接在存在位置后面。
func formatSize(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%dB", n)
	}
	v := float64(n)
	for _, u := range []string{"KB", "MB", "GB"} {
		v /= unit
		if v < unit {
			return fmt.Sprintf("%.2f%s", v, u)
		}
	}
	return fmt.Sprintf("%.2fTB", v/unit)
}
