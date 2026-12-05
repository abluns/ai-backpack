// AI 配置快照备份 —— MyGo native UI 版。
// 界面状态只在主线程读写；后台任务的结果一律经 win.Update 回传主线程。
package main

import (
	"fmt"
	"log"
	"sort"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/abluns/ai-config-backup/internal/appservice"
	"github.com/abluns/ai-config-backup/internal/config"
	"github.com/abluns/ai-config-backup/internal/webdav"
)

// presets 服务商预设 → WebDAV 地址。选中即填充，仍可手工修改。
var presets = map[string]string{
	"坚果云":        "https://dav.jianguoyun.com/dav/",
	"Koofr":      "https://app.koofr.net/dav/Koofr",
	"pCloud（美国）": "https://webdav.pcloud.com",
	"pCloud（欧洲）": "https://ewebdav.pcloud.com",
}

// providers 服务商下拉的选项。
var providers = []string{"自定义", "坚果云", "Koofr", "pCloud（美国）", "pCloud（欧洲）", "自建 / 其他"}

// autoHoursOptions 自动备份间隔下拉选项，与 parseHours 配套。
var autoHoursOptions = []string{"1 小时", "3 小时", "6 小时", "12 小时", "24 小时", "72 小时"}

func knownProvider(p string) bool {
	for _, v := range providers {
		if v == p {
			return true
		}
	}
	return false
}

func parseHours(s string) int {
	switch s {
	case "1 小时":
		return 1
	case "3 小时":
		return 3
	case "6 小时":
		return 6
	case "12 小时":
		return 12
	case "72 小时":
		return 72
	default:
		return 24
	}
}

func hoursLabel(h int) string {
	for _, o := range autoHoursOptions {
		if parseHours(o) == h {
			return o
		}
	}
	return "24 小时"
}

// app 是界面状态。
type app struct {
	win *mygo.Window
	svc *appservice.App

	cfg      *config.Config // 输入控件直接绑定其字段
	password string         // 不回显已保存的密码；留空表示沿用

	sources   []appservice.SourceSelectionInfo // 本机检测到的备份来源
	selection map[string]bool                  // part ID -> 是否纳入
	autoHours string                           // 自动备份间隔（下拉绑定）

	localSnapshots  []string
	remoteSnapshots []appservice.RemoteSnapshot

	busy bool

	// 操作结果弹窗：手动操作的结果与失败提示。
	showResult  bool
	resultTitle string
	resultMsg   string

	// 待显示的轻提示（Toast）。在下一帧 view 里消费。
	pendingToast string

	expandedSources map[string]bool // 备份内容来源的子项展开状态

	askDelete      bool
	deleteTarget   string
	askRestore     bool
	restoreTarget  string
	restoreRemote  bool
	restoreInfo    *appservice.SnapshotInfo
	pendingData    []byte
	askClearConfig bool

	// 恢复进度弹框：restoring 任务执行中（强制弹框保持打开），进度回调经 win.Update 回传。
	restoring      bool
	restoreDlgOpen bool
	restoreStage   string // "download" 云端下载 / "write" 本地写回
	restoreProg    int
	restoreTotal   int
	restoreStart   time.Time
}

func main() {
	config.MigrateFromHome() // 旧版主目录数据（~/.ai-config-backup）迁到 %APPDATA%
	cfg, err := config.LoadOrCreate()
	if err != nil {
		log.Fatal(err)
	}
	// 服务商下拉绑定的值必须在选项列表内，否则显示空白；空值/未知值归一为"自定义"。
	if !knownProvider(cfg.Remote.Provider) {
		cfg.Remote.Provider = "自定义"
	}
	a := &app{cfg: cfg, svc: appservice.NewApp()}
	a.autoHours = hoursLabel(cfg.AutoBackupHours)

	mygo.App.WhenReady(func() {
		a.win = mygo.NewWindow(mygo.WindowOptions{
			Title:     "AI 配置快照备份",
			Width:     980,
			Height:    800,
			MinWidth:  840,
			MinHeight: 640,
			Content:   ui.View(a.view),
		})
		a.loadSources()
		a.refreshLocal()
		// 已配置 WebDAV 时启动即拉一次云端快照列表。
		if cfg.Remote.URL != "" {
			a.run(a.fetchRemote)
		}
		go a.autoBackupLoop()
	})
	if err := mygo.App.Run(); err != nil {
		log.Fatal(err)
	}
}

func (a *app) view(c *ui.Context) {
	t := c.Theme()
	// 整页滚动：内容超过窗口高度时底部卡片可通过滚动查看。
	// 内容列只撑宽度不撑高度：Fill() 会把列高锁死在视口高度，
	// 内容溢出时 flex 收缩会把末尾卡片压扁（快照区被压到与按钮重叠）。
	ui.Scroll(c).Fill().Children(func() {
		ui.Column(c).FillWidth().Padding(20).Gap(14).Children(func() {
			ui.Row(c).Fill().Children(func() {
				ui.Column(c).Grow(1).Children(func() {
					ui.Text(c, "AI 配置快照备份").FontSize(20).Bold()
					ui.Text(c, "多 IDE 配置 · 技能 · 长期记忆").TextColor(t.TextMuted)
				})
				ui.Column(c).AlignItems(ui.End).Gap(2).Children(func() {
					ui.Text(c, "上次备份："+orDash(a.cfg.LastBackup)).TextColor(t.TextMuted)
					ui.Text(c, "上次恢复："+orDash(a.cfg.LastRestore)).TextColor(t.TextMuted)
				})
			})

			a.sourcesCard(c)
			a.formCard(c)
			a.actionsCard(c)
			a.alertsView(c)
		})
	})
}

// card 是带圆角边框的分区容器。上内边距收窄，标题用强调条与正文区分。
func card(c *ui.Context, fn func()) {
	t := c.Theme()
	ui.Column(c).FillWidth().Gap(10).Padding(12, 16, 16, 16).Radius(t.Radius+2).
		Background(t.Surface).Border(1, t.Border).Children(fn)
}

// accentBar 是卡片标题左侧的主题色竖条。
func accentBar(c *ui.Context) {
	ui.Box(c).Width(4).Height(16).Radius(2).Background(c.Theme().Accent)
}

// dangerButton 是红底白字的危险操作按钮，用于删除、清除等不可逆操作。
// MyGo 的 Button 只提供红字（Destructive），红底白字用官方 ButtonBase 基座自定外观。
func dangerButton(c *ui.Context, label string, disabled bool, fn func()) {
	t := c.Theme()
	b := ui.ButtonBase(c).Label(label).Padding(t.Space(1.5), t.Space(3.5)).Radius(t.Radius)
	bg, fg := t.Danger, ui.RGB(255, 255, 255)
	switch {
	case disabled:
		bg, fg = t.Surface, t.TextMuted
	case b.Pressed():
		bg = t.Danger.Mix(ui.RGB(0, 0, 0), 0.2)
	case b.Hovered():
		bg = t.Danger.Mix(ui.RGB(0, 0, 0), 0.12)
	}
	b.Background(bg).Children(func() {
		ui.Text(c, label).TextColor(fg)
	})
	if !disabled {
		b.OnClick(fn)
	}
}

// confirmView 是危险操作确认框：观感与系统弹窗一致，确认按钮红底白字。
func (a *app) confirmView(c *ui.Context, open *bool, title, msg, confirm string, fn func()) {
	t := c.Theme()
	ui.Modal(c, open, func() {
		ui.Column(c).MinWidth(360).Gap(12).Children(func() {
			ui.Text(c, title).Bold().FontSize(15)
			ui.Text(c, msg).TextColor(t.TextMuted)
			ui.Row(c).Gap(8).Justify(ui.End).Children(func() {
				if ui.Button(c, "取消").Clicked() {
					*open = false
				}
				dangerButton(c, confirm, false, func() {
					*open = false
					fn()
				})
			})
		})
	})
}

func (a *app) sourcesCard(c *ui.Context) {
	t := c.Theme()
	card(c, func() {
		ui.Row(c).Fill().AlignItems(ui.Center).Children(func() {
			ui.Row(c).Grow(1).AlignItems(ui.Center).Gap(8).Children(func() {
				accentBar(c)
				ui.Text(c, "备份内容").Bold()
			})
			ui.Text(c, "勾选要纳入快照的内容，保存后生效").TextColor(t.TextMuted)
		})
		if len(a.sources) == 0 {
			ui.Text(c, "正在检测本机目录…").TextColor(t.TextMuted)
			return
		}
		// 全部来源平铺渲染，页面滚动负责查看；多子项来源默认收起，点击"子项"展开。
		ui.Column(c).Fill().Gap(10).Children(func() {
			for _, s := range a.sources {
				a.sourceRow(c, s)
			}
		})
	})
}

func (a *app) sourceRow(c *ui.Context, s appservice.SourceSelectionInfo) {
	t := c.Theme()
	if a.expandedSources == nil {
		a.expandedSources = make(map[string]bool)
	}
	ui.Column(c).Fill().Gap(4).Children(func() {
		ui.Row(c).Fill().AlignItems(ui.Center).Gap(8).Children(func() {
			all := a.sourceChecked(s)
			if ui.Checkbox(c.Key(s.ID), &all, "").Changed() {
				a.setSourceChecked(s, all)
			}
			ui.Column(c).Grow(1).Gap(0).Children(func() {
				ui.Row(c).Fill().Gap(8).AlignItems(ui.Center).Children(func() {
					ui.Text(c, s.Title).Bold()
					if !s.Found {
						ui.Text(c, "本机未检测到").TextColor(t.TextMuted)
					}
				})
				ui.Text(c, s.Desc).TextColor(t.TextMuted)
			})
			// 多子项来源提供展开/收起开关。
			if len(s.Parts) > 1 && s.Found {
				label := "子项 ▸"
				if a.expandedSources[s.ID] {
					label = "收起 ▾"
				}
				id := s.ID
				ui.Button(c, label).OnClick(func() {
					a.expandedSources[id] = !a.expandedSources[id]
					a.win.Invalidate()
				})
			}
		})
		expanded := a.expandedSources[s.ID] && s.Found
		if expanded && len(s.Parts) > 0 {
			ui.Column(c).Fill().Gap(2).Padding(0, 0, 0, 28).Children(func() {
				for _, p := range s.Parts {
					pp := p
					checked := pp.Checked
					if ui.Checkbox(c.Key(pp.ID), &checked, pp.Title).Changed() {
						a.setPartChecked(pp.ID, checked)
					}
				}
			})
		}
	})
}

func (a *app) sourceChecked(s appservice.SourceSelectionInfo) bool {
	for _, p := range s.Parts {
		if !a.selection[p.ID] {
			return false
		}
	}
	return true
}

func (a *app) setSourceChecked(s appservice.SourceSelectionInfo, all bool) {
	for _, p := range s.Parts {
		a.selection[p.ID] = all
	}
	a.persistSelection()
}

func (a *app) setPartChecked(part string, on bool) {
	a.selection[part] = on
	a.persistSelection()
}

// persistSelection 把当前选择写入配置并立即落盘，避免上传时遗漏。
func (a *app) persistSelection() {
	a.cfg.Sources = a.selection
	if err := config.Save(a.cfg); err != nil {
		a.showDialog("保存备份内容选择失败", err.Error())
	}
	a.win.Invalidate()
}

func (a *app) formCard(c *ui.Context) {
	t := c.Theme()
	card(c, func() {
		ui.Row(c).AlignItems(ui.Center).Gap(8).Children(func() {
			accentBar(c)
			ui.Text(c, "WebDAV 远端配置").Bold()
		})
		ui.Row(c).Fill().Gap(12).Children(func() {
			ui.Column(c).Grow(1).Gap(4).Children(func() {
				ui.Text(c, "服务商").TextColor(t.TextMuted)
				// 显式定高：Select 在此布局下会被 Fill 垂直拉伸，压到下一行标签。
				if ui.Select(c, &a.cfg.Remote.Provider, providers).Fill().Height(34).Changed() {
					if u, ok := presets[a.cfg.Remote.Provider]; ok {
						a.cfg.Remote.URL = u
					}
				}
			})
			ui.Column(c).Grow(1).Gap(4).Children(func() {
				ui.Text(c, "远程根目录").TextColor(t.TextMuted)
				ui.TextInput(c, &a.cfg.Remote.RootDir).Fill().Placeholder("ai-config-backup")
			})
		})
		ui.Column(c).Fill().Gap(4).Children(func() {
			ui.Text(c, "WebDAV 服务器地址").TextColor(t.TextMuted)
			ui.TextInput(c, &a.cfg.Remote.URL).Fill().Placeholder("https://dav.example.com/dav/")
		})
		ui.Row(c).Fill().Gap(12).Children(func() {
			ui.Column(c).Grow(1).Gap(4).Children(func() {
				ui.Text(c, "账户").TextColor(t.TextMuted)
				ui.TextInput(c, &a.cfg.Remote.Username).Fill().Placeholder("邮箱或用户名")
			})
			ui.Column(c).Grow(1).Gap(4).Children(func() {
				ui.Text(c, "密码（应用专用密码）").TextColor(t.TextMuted)
				ui.TextInput(c, &a.password).Fill().Password().Placeholder("留空则沿用已保存的密码")
			})
		})
		ui.Column(c).Fill().Gap(4).Children(func() {
			ui.Text(c, "云数据加密密钥（可选，留空明文存储）").TextColor(t.TextMuted)
			ui.TextInput(c, &a.cfg.EncryptionKey).Fill().Password().Placeholder("留空则不加密")
		})
		ui.Row(c).Gap(8).Children(func() {
			ui.Button(c, "测试连接").Disabled(a.busy).OnClick(a.runTestConnection)
			ui.Button(c, "保存配置").Disabled(a.busy).OnClick(a.saveConfig)
			ui.Button(c, "清除配置").Disabled(a.busy).OnClick(func() { a.askClearConfig = true })
		})
	})
}

func (a *app) actionsCard(c *ui.Context) {
	t := c.Theme()
	card(c, func() {
		ui.Row(c).Fill().AlignItems(ui.Center).Gap(8).Children(func() {
			accentBar(c)
			ui.Text(c, "备份与恢复").Bold().Grow(1)
			// 自动备份行
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				auto := a.cfg.AutoBackup
				if ui.Checkbox(c, &auto, "自动备份").Changed() {
					a.cfg.AutoBackup = auto
					a.persistAuto()
				}
				if ui.Select(c, &a.autoHours, autoHoursOptions).Height(34).Disabled(!a.cfg.AutoBackup).Changed() {
					a.persistAuto()
				}
			})
		})
		ui.Text(c, "自动备份在软件运行期间生效，到点按当前勾选的备份内容执行。").
			TextColor(t.TextMuted)
		ui.Row(c).Gap(8).Children(func() {
			ui.PrimaryButton(c, "上传到云端").Disabled(a.busy).OnClick(a.runBackup)
			ui.Button(c, "刷新快照").Disabled(a.busy).OnClick(a.refreshSnapshots)
		})
		a.snapshotListView(c, "快照", a.mergedSnapshotRows())
	})
}

// persistAuto 把自动备份设置落盘。
func (a *app) persistAuto() {
	a.cfg.AutoBackupHours = parseHours(a.autoHours)
	if err := config.Save(a.cfg); err != nil {
		a.showDialog("保存自动备份设置失败", err.Error())
	}
	a.toast(fmt.Sprintf("自动备份已%s（间隔 %d 小时），仅软件运行期间生效。",
		boolOnOff(a.cfg.AutoBackup), a.cfg.AutoBackupHours))
	a.win.Invalidate()
}

// snapshotListView 渲染一组快照行。每行带恢复与删除按钮。
// 不用内部滚动容器：整页只有页面级滚动，嵌套 Scroll 会导致内容高度计算错误、底部卡片够不到。
func (a *app) snapshotListView(c *ui.Context, title string, rows []snapshotRow) {
	t := c.Theme()
	// 不用 Grow：页面滚动容器里没有"剩余空间"可分，Grow(1) 会让该列以 0 为基准
	// 参与伸缩，内容溢出时被压扁，快照标题与列表重叠。
	ui.Column(c).FillWidth().Gap(6).Children(func() {
		ui.Row(c).Fill().AlignItems(ui.Center).Children(func() {
			ui.Text(c, title).Bold().Grow(1)
			if len(rows) > 8 {
				ui.Text(c, fmt.Sprintf("共 %d 个", len(rows))).TextColor(t.TextMuted)
			}
		})
		if len(rows) == 0 {
			ui.Text(c, "暂无快照").TextColor(t.TextMuted)
			return
		}
		shown := rows
		if len(shown) > 8 {
			shown = shown[:8]
		}
		ui.Column(c).Fill().Gap(4).Children(func() {
			for _, r := range shown {
				name := r.name
				fromRemote := !r.hasLocal
				ui.Row(c.Key(name)).Fill().Gap(8).AlignItems(ui.Center).Children(func() {
					ui.Text(c, r.name).Grow(1)
					ui.Text(c, r.location()).TextColor(t.TextMuted)
					if r.meta != "" {
						ui.Text(c, r.meta).TextColor(t.TextMuted)
					}
					ui.Button(c, "恢复").Disabled(a.busy).OnClick(func() {
						a.beginRestore(name, fromRemote)
					})
					dangerButton(c, "删除", a.busy, func() {
						a.deleteTarget = name
						a.askDelete = true
					})
				})
			}
			if len(rows) > 8 {
				ui.Text(c, fmt.Sprintf("仅显示最近 8 个，共 %d 个。", len(rows))).TextColor(t.TextMuted)
			}
		})
	})
}

// snapshotRow 是合并后快照列表的一行。
type snapshotRow struct {
	name      string
	meta      string
	hasLocal  bool
	hasRemote bool
}

// location 返回快照的存在位置标记：两侧都有 → "本地+云端"，否则单侧。
func (r snapshotRow) location() string {
	switch {
	case r.hasLocal && r.hasRemote:
		return "本地+云端"
	case r.hasLocal:
		return "本地"
	default:
		return "云端"
	}
}

// mergedSnapshotRows 把本地与远端快照按名字合并为一列。
// 两侧都有 → 一行；只在单侧 → 该侧标记。按名字倒序（即时间新→旧）。
func (a *app) mergedSnapshotRows() []snapshotRow {
	rows := make([]snapshotRow, 0, len(a.localSnapshots)+len(a.remoteSnapshots))
	idx := make(map[string]*snapshotRow, len(a.remoteSnapshots))
	for _, s := range a.remoteSnapshots {
		rows = append(rows, snapshotRow{
			name:      s.Name,
			meta:      strings.TrimSpace(s.Size + "  " + s.LastModified),
			hasRemote: true,
		})
		idx[s.Name] = &rows[len(rows)-1]
	}
	for _, name := range a.localSnapshots {
		if r, ok := idx[name]; ok {
			r.hasLocal = true
			continue
		}
		rows = append(rows, snapshotRow{name: name, hasLocal: true})
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].name > rows[j].name })
	return rows
}

// refreshSnapshots 刷新快照列表：本地即时读取，远端后台拉取。
func (a *app) refreshSnapshots() {
	a.refreshLocal()
	a.run(a.fetchRemote)
}

// fetchRemote 拉取云端快照列表。列表更新本身就是反馈，成功不弹窗。
func (a *app) fetchRemote() (string, error) {
	res, err := a.svc.ListRemoteSnapshots()
	if err != nil {
		return "", err
	}
	a.win.Update(func() { a.remoteSnapshots = res })
	return "", nil
}

// formatCreatedAt 把 manifest 的 RFC3339 时间转为本地可读格式。
func formatCreatedAt(s string) string {
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t.Local().Format("2006/1/2 15:04:05")
	}
	return s
}

// beginRestore 后台读取快照摘要（设备/时间/文件数），成功后弹出恢复确认框。
// 远端快照下载的数据缓存到 pendingData，确认后直接恢复，避免二次下载。
func (a *app) beginRestore(name string, remote bool) {
	if a.busy {
		return
	}
	a.busy = true
	win := a.win
	go func() {
		var info *appservice.SnapshotInfo
		var data []byte
		var err error
		if remote {
			// 云端下载可能很慢（慢速网盘 100KB/s 很常见），进度弹框显示下载阶段。
			a.win.Update(func() {
				a.restoring = true
				a.restoreStage = "download"
				a.restoreProg, a.restoreTotal = 0, 0
				a.restoreStart = time.Now()
				a.win.Invalidate()
			})
			info, data, err = a.svc.PeekRemote(name)
		} else {
			info, err = a.svc.PeekLocal(name)
		}
		win.Update(func() {
			a.busy = false
			a.restoring = false
			if err != nil {
				a.showDialog("读取快照信息失败", err.Error())
				a.win.Invalidate()
				return
			}
			a.restoreInfo = info
			a.pendingData = data
			a.restoreTarget = name
			a.restoreRemote = remote
			a.askRestore = true
			a.win.Invalidate()
		})
	}()
}

// alertsView 渲染确认对话框、操作结果弹窗与轻提示。
func (a *app) alertsView(c *ui.Context) {
	if a.pendingToast != "" {
		c.Toast(a.pendingToast)
		a.pendingToast = ""
	}
	if a.showResult {
		ui.AlertDialog(c, &a.showResult, a.resultTitle, a.resultMsg, "确定")
	}
	if a.askDelete {
		name := a.deleteTarget
		a.confirmView(c, &a.askDelete, "删除快照",
			fmt.Sprintf("本地与云端的同名快照都会删除，且不可撤销：%s", name),
			"删除", func() {
				a.deleteTarget = ""
				a.run(func() (string, error) {
					res, err := a.svc.DeleteSnapshot(name)
					if err != nil {
						return "", err
					}
					return fmt.Sprintf("已删除 %s（本地 %s，云端 %s）", name, res.Local, res.Remote), nil
				})
			})
	}
	if a.askRestore {
		name, fromRemote, info := a.restoreTarget, a.restoreRemote, a.restoreInfo
		source := "本地"
		if fromRemote {
			source = "云端"
		}
		// 参照 ccs 的恢复确认框：显示上传设备、备份时间、包含内容。
		device := "—"
		if info != nil && info.Device != "" {
			device = info.Device
		}
		created := "—"
		if info != nil && info.CreatedAt != "" {
			created = formatCreatedAt(info.CreatedAt)
		}
		files := 0
		if info != nil {
			files = info.Files
		}
		scope := "全部备份内容"
		if info != nil && len(info.Selection) > 0 {
			scope = fmt.Sprintf("%d 类备份内容", len(info.Selection))
		}
		switch ui.AlertDialog(c, &a.askRestore, "从"+source+"恢复",
			fmt.Sprintf("上传设备：%s\n备份时间：%s\n包含内容：%s（%d 个文件）\n\n恢复将覆盖 skills 并补入缺失文件，同名配置文件保持不变。",
				device, created, scope, files),
			"取消", "确认恢复") {
		case 1:
			// 立即捕获快照数据：pendingData 在弹框收尾时会被清空，闭包异步执行不能引用。
			data := a.pendingData
			a.runRestore(func(onProgress func(int, int)) (string, error) {
				var res *appservice.RestoreResult
				var err error
				if fromRemote && data != nil {
					res, err = a.svc.RestoreFromData(data, onProgress)
				} else {
					res, err = a.svc.RestoreLocal(name, onProgress)
				}
				if err != nil {
					return "", err
				}
				msg := fmt.Sprintf("恢复完成：写入 %d，覆盖 %d，跳过 %d，失败 %d",
					res.Written, res.Overwritten, res.Skipped, res.Failed)
				if res.SkillsBackup != "" {
					msg += "；skills 已先备份到 " + res.SkillsBackup
				}
				return msg, nil
			})
		}
		a.pendingData = nil
	}
	if a.restoring {
		a.restoreProgressView(c)
	}
	if a.askClearConfig {
		a.confirmView(c, &a.askClearConfig, "清除配置",
			"将删除本机的 WebDAV 配置文件（~/.ai-config-backup/config.json），快照不受影响。",
			"清除", func() {
				if err := config.Clear(); err != nil {
					a.showDialog("清除配置失败", err.Error())
					a.win.Invalidate()
					return
				}
				cfg, err := config.LoadOrCreate()
				if err != nil {
					a.showDialog("重载配置失败", err.Error())
					a.win.Invalidate()
					return
				}
				a.cfg = cfg
				a.password = ""
				a.selection = allSelectedFromCfg(cfg, a.sources)
				a.remoteSnapshots = nil
				a.toast("配置已清除。")
				a.win.Invalidate()
			})
	}
}

// autoBackupLoop 每分钟检查一次是否到达自动备份时间。到点且空闲则执行备份。
func (a *app) autoBackupLoop() {
	for {
		time.Sleep(time.Minute)
		cfg, err := config.LoadOrCreate()
		if err != nil || !cfg.AutoBackup || a.busy {
			continue
		}
		interval := time.Duration(cfg.AutoBackupHours) * time.Hour
		if interval <= 0 {
			interval = 24 * time.Hour
		}
		if lastBackupAge(cfg.LastBackup) < interval {
			continue
		}
		msg, err := a.doBackup()
		a.win.Update(func() {
			if err != nil {
				a.showDialog("自动备份失败", err.Error())
			} else {
				a.toast("自动备份完成：" + msg)
			}
			a.afterBackupReload()
		})
	}
}

// lastBackupAge 解析 LastBackup（本地时间格式）并返回距今时长；解析失败返回极大值（视为到期）。
func lastBackupAge(s string) time.Duration {
	if t, err := time.ParseInLocation("2006-01-02 15:04:05", s, time.Local); err == nil {
		return time.Since(t)
	}
	return time.Duration(1 << 62)
}

// doBackup 执行一次备份并返回摘要。供手动上传与自动备份共用。
func (a *app) doBackup() (string, error) {
	a.applyPasswordToCfg()
	res, err := a.svc.Backup()
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%s（%d 个文件，%s），已上传云端", res.Filename, res.Files, res.Size), nil
}

// run 在后台执行 op，结束后在主线程回传结果并刷新列表。
func (a *app) run(op func() (string, error)) {
	if a.busy {
		return
	}
	a.busy = true
	win := a.win
	go func() {
		msg, err := op()
		win.Update(func() {
			a.busy = false
			if err != nil {
				a.showDialog("操作失败", err.Error())
			} else if msg != "" {
				a.showDialog("操作完成", msg)
			}
			a.afterBackupReload()
		})
	}()
}

// restoreTimeout 恢复超过该时长仍未完成时，进度弹框显示超时标志。
// 只覆盖本地写回与云端下载，均为慢速网络场景（100KB/s 下 5MB 约 51 秒），放宽到 120 秒。
const restoreTimeout = 120 * time.Second

// runRestore 在后台执行恢复，进度弹框显示条目进度。
// onProgress 的回调发生在恢复 goroutine，经 win.Update 回传主线程。
func (a *app) runRestore(op func(onProgress func(done, total int)) (string, error)) {
	if a.busy {
		return
	}
	a.busy = true
	a.restoring = true
	a.restoreStage = "write"
	a.restoreProg, a.restoreTotal = 0, 0
	a.restoreStart = time.Now()
	win := a.win
	onProgress := func(done, total int) {
		win.Update(func() {
			a.restoreProg, a.restoreTotal = done, total
			a.win.Invalidate()
		})
	}
	go func() {
		msg, err := op(onProgress)
		win.Update(func() {
			a.busy = false
			a.restoring = false
			a.restoreDlgOpen = false
			if err != nil {
				a.showDialog("恢复失败", err.Error())
			} else {
				a.showDialog("恢复完成", msg)
			}
			a.afterBackupReload()
		})
	}()
}

// restoreProgressView 渲染恢复进度弹框：进度条 + 已用时间，超阈值显示超时标志。
// 恢复不可安全中止，超时只是标志；任务结束后弹框自动关闭并弹出结果。
func (a *app) restoreProgressView(c *ui.Context) {
	t := c.Theme()
	a.restoreDlgOpen = true // Escape/点击背景关不掉，直到任务结束
	ui.Modal(c, &a.restoreDlgOpen, func() {
		ui.Column(c).MinWidth(360).Gap(10).Children(func() {
			ui.Text(c, "正在恢复").Bold().FontSize(15)
			// 下载阶段无逐字节进度（WebDAV GET 整包读取），显示流动条；写回阶段按条目比例填充。
			var value float64 = -1
			if a.restoreStage == "write" && a.restoreTotal > 0 {
				value = float64(a.restoreProg) / float64(a.restoreTotal)
			}
			ui.Progress(c, value)
			var status string
			switch {
			case a.restoreStage == "download":
				status = "正在从云端下载快照…"
			case a.restoreTotal > 0:
				status = fmt.Sprintf("正在写回快照 %d / %d", a.restoreProg, a.restoreTotal)
			default:
				status = "正在读取快照…"
			}
			ui.Text(c, status).TextColor(t.TextMuted)
			elapsed := time.Since(a.restoreStart)
			ui.Text(c, fmt.Sprintf("已用时 %.0f 秒", elapsed.Seconds())).TextColor(t.TextMuted)
			if elapsed > restoreTimeout {
				ui.Text(c, fmt.Sprintf("已超过 %.0f 秒仍未完成，网络或磁盘可能异常；恢复仍在继续，完成后会提示。",
					restoreTimeout.Seconds())).TextColor(t.Danger)
			}
		})
	})
}

// afterBackupReload 刷新本地列表，并从磁盘同步最近备份/恢复时间戳。须在主线程调用。
// 不整体替换 a.cfg：表单里未保存的编辑不能被磁盘旧值冲掉（否则测试连接后输入框清空）。
func (a *app) afterBackupReload() {
	if cfg, err := config.LoadOrCreate(); err == nil {
		a.cfg.LastBackup = cfg.LastBackup
		a.cfg.LastRestore = cfg.LastRestore
	}
	a.refreshLocal()
	a.win.Invalidate()
}

func (a *app) runTestConnection() {
	a.run(func() (string, error) {
		cfg := *a.cfg // 浅拷贝：测试用表单当前值，不落盘
		if a.password != "" {
			cfg.Remote.Password = a.password
		}
		if err := appservice.ValidateRemote(&cfg); err != nil {
			return "", err
		}
		client := webdav.New(cfg.Remote.URL, cfg.Remote.Username, config.EffectivePassword(&cfg))
		start := time.Now()
		if err := client.TestConnection(); err != nil {
			return "", fmt.Errorf("WebDAV 连接失败，请检查地址、账号和密码：%w", err)
		}
		return fmt.Sprintf("连接成功，响应 %d 毫秒。", time.Since(start).Milliseconds()), nil
	})
}

func (a *app) runBackup() {
	a.run(a.doBackup)
}

// saveConfig 把表单写入配置文件。写文件很快，直接在主线程完成。
func (a *app) saveConfig() {
	a.applyPasswordToCfg()
	if err := config.Save(a.cfg); err != nil {
		a.showDialog("保存配置失败", err.Error())
		a.win.Invalidate()
		return
	}
	a.toast("配置已保存。")
	a.win.Invalidate()
}

// applyPasswordToCfg 把表单里输入的密码落进 cfg（留空表示沿用已保存密码）。
func (a *app) applyPasswordToCfg() {
	if a.password != "" {
		a.cfg.Remote.Password = a.password
	}
}

// loadSources 检测本机备份来源并初始化选择状态。须在主线程调用。
func (a *app) loadSources() {
	infos, err := a.svc.DiscoverSources()
	if err != nil {
		a.showDialog("检测备份目录失败", err.Error())
		a.win.Invalidate()
		return
	}
	a.sources = infos
	a.selection = allSelectedFromCfg(a.cfg, infos)
	a.win.Invalidate()
}

// allSelectedFromCfg 结合配置的显式取消项，构建全部 part 的选中表。
func allSelectedFromCfg(cfg *config.Config, infos []appservice.SourceSelectionInfo) map[string]bool {
	m := make(map[string]bool)
	for _, s := range infos {
		for _, p := range s.Parts {
			on := cfg.Sources == nil || cfg.Sources[p.ID]
			m[p.ID] = on
		}
	}
	return m
}

// refreshLocal 在主线程刷新本地快照列表。
func (a *app) refreshLocal() {
	names, err := a.svc.ListLocalSnapshots()
	if err != nil {
		a.localSnapshots = nil
		return
	}
	a.localSnapshots = names
	a.win.Invalidate()
}

// showDialog 设置下一次渲染要弹出的结果对话框内容。
func (a *app) showDialog(title, msg string) {
	a.resultTitle, a.resultMsg, a.showResult = title, msg, true
}

// toast 设置下一帧要显示的轻提示。
func (a *app) toast(msg string) {
	a.pendingToast = msg
}

func orDash(s string) string {
	if strings.TrimSpace(s) == "" {
		return "—"
	}
	return s
}

func boolOnOff(b bool) string {
	if b {
		return "已开启"
	}
	return "已关闭"
}
