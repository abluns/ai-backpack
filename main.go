// AI背包 —— MyGo native UI 版。
// 界面状态只在主线程读写；后台任务的结果一律经 win.Update 回传主线程。
package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"sort"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/abluns/ai-backpack/internal/appservice"
	"github.com/abluns/ai-backpack/internal/config"
	"github.com/abluns/ai-backpack/internal/restore"
	"github.com/abluns/ai-backpack/internal/toolmode"
	"github.com/abluns/ai-backpack/internal/update"
)

const (
	developerName = "abluns"
	developerURL  = "https://www.aimole.cn"
	projectURL    = "https://gitcode.com/abluns/ai-backpack"

	// 窗口初始尺寸与最小尺寸，均为 DIP（与系统缩放无关的逻辑像素）。
	// 高缩放下同一块屏幕的工作区更小，创建窗口前按工作区收敛，见 initialWindowSizes。
	// 工作区比最小尺寸还小时继续收敛到工作区，保证窗口仍能放进屏幕；
	// 640 是常见屏幕下的目标值，600 高的弹框加标题栏仍放得下。
	windowWidth     = 980
	windowHeight    = 720
	windowMinWidth  = 840
	windowMinHeight = 640

	// windowEdgeMargin 是窗口与工作区之间预留的边距（DIP），
	// 避免初始窗口贴死任务栏和屏幕边缘。
	windowEdgeMargin = 24

	// restoreTimeout 恢复超过该时长仍未完成时，进度弹框显示超时标志。
	// 只覆盖本地写回与云端下载，均为慢速网络场景（100KB/s 下 5MB 约 51 秒），放宽到 120 秒。
	restoreTimeout = 120 * time.Second

	// updateCheckTimeout 是检查更新接口的超时；超时只影响「关于」页的状态文字。
	updateCheckTimeout = 20 * time.Second

	// updateCheckCooldown 是手动检查更新的冷却时间。
	// 冷却闸只拦手动点击，避免连续点击刷爆更新源接口被限流。
	updateCheckCooldown = 60 * time.Second

	// manualBackupOverdue 是未开自动备份时的逾期阈值：超过 7 天没备份就在首页提醒。
	manualBackupOverdue = 7 * 24 * time.Hour

	// autoBackupCheckInterval 是自动备份后台循环的轮询间隔。
	autoBackupCheckInterval = time.Minute
)

// windowSizes 是一次窗口布局所需的四个尺寸，均为 DIP。
type windowSizes struct {
	width, height       int
	minWidth, minHeight int
}

// initialWindowSizes 按主显示器可用工作区收敛初始窗口尺寸与最小尺寸（DIP）。
// MyGo 的窗口尺寸以 DIP 计，系统缩放越高，同一块屏幕的工作区 DIP 越小：
// 1080p@150% 约 1280×672，放不下默认的 980×720。
// 窗口居中后标题栏会顶出屏幕，最小化/最大化/关闭按钮和底部内容随之不可见。
// 最小尺寸同步收敛，保证用户还能把窗口缩到当前屏幕放得下。
func initialWindowSizes() windowSizes {
	work := mygo.Screen.PrimaryDisplay().WorkArea
	if !validWorkArea(work) {
		return windowSizes{
			width:     windowWidth,
			height:    windowHeight,
			minWidth:  windowMinWidth,
			minHeight: windowMinHeight,
		}
	}
	return windowSizes{
		width:     fitWindowDimension(windowWidth, windowMinWidth, work.Width),
		height:    fitWindowDimension(windowHeight, windowMinHeight, work.Height),
		minWidth:  min(windowMinWidth, work.Width),
		minHeight: min(windowMinHeight, work.Height),
	}
}

// validWorkArea 判断显示器工作区是否可用；拿不到显示器信息时是零值。
func validWorkArea(work mygo.Rectangle) bool {
	return work.Width > 0 && work.Height > 0
}

// fitWindowDimension 把期望边长收进工作区（DIP），两侧各预留 windowEdgeMargin；
// 边距会把最小尺寸挤没时退让为占满整条边，否则最小尺寸反而会把窗口困在屏幕外。
func fitWindowDimension(want, minForMargin, available int) int {
	limit := available - windowEdgeMargin*2
	if limit < minForMargin {
		limit = available
	}
	return min(want, limit)
}

// fitBoundsToWorkArea 把窗口矩形整个移入工作区内（均为 DIP）。
func fitBoundsToWorkArea(r, work mygo.Rectangle) mygo.Rectangle {
	r.X = min(max(r.X, work.X), work.X+work.Width-r.Width)
	r.Y = min(max(r.Y, work.Y), work.Y+work.Height-r.Height)
	return r
}

// syncWindowToDisplay 按窗口所在显示器同步最小尺寸；跨屏、改缩放或分辨率导致
// 窗口超出工作区时，把窗口整个收回屏幕内。同一块屏幕上用户自己拖动或调整大小
// 不干预，最大化、最小化和全屏交给系统处理。
func (a *app) syncWindowToDisplay() {
	if a.win == nil || a.win.IsMinimized() ||
		a.win.IsMaximized() || a.win.IsFullScreen() {
		return
	}
	bounds := a.win.Bounds()
	display := mygo.Screen.DisplayMatching(bounds)
	work := display.WorkArea
	if !validWorkArea(work) {
		return
	}
	// 最小尺寸跟着当前显示器走，保证窗口能缩到新屏放得下。
	minSize := mygo.Size{
		Width:  min(windowMinWidth, work.Width),
		Height: min(windowMinHeight, work.Height),
	}
	if minSize != a.winMinSize {
		a.win.SetMinimumSize(minSize.Width, minSize.Height)
		a.winMinSize = minSize
	}
	// 同一块屏幕上的移动不改变工作区，换屏或工作区变化才重排尺寸。
	if display.ID == a.winDisplayID && work == a.winWorkArea {
		return
	}
	// 先记下显示器与工作区再 SetBounds：SetBounds 触发的 OnMove 再进来时，
	// 会因两者未变直接返回，不需要额外的重入标志。
	a.winDisplayID, a.winWorkArea = display.ID, work
	fitted := fitBoundsToWorkArea(mygo.Rectangle{
		X:      bounds.X,
		Y:      bounds.Y,
		Width:  min(bounds.Width, work.Width),
		Height: min(bounds.Height, work.Height),
	}, work)
	if fitted == bounds {
		return
	}
	a.win.SetBounds(fitted)
}

// presets 服务商预设 → WebDAV 地址。选中即填充，仍可手工修改。
// InfiniCLOUD（原 TeraCloud）的地址含每个账号自己的子域名，无法统一写死，
// 预填一份模板，用户把 <你的ID> 换成 My Page 里显示的连接 ID 即可。
var presets = map[string]string{
	"坚果云":         "https://dav.jianguoyun.com/dav/",
	"Koofr":       "https://app.koofr.net/dav/Koofr",
	"InfiniCLOUD": "https://<你的ID>.teracloud.jp/dav/",
	"pCloud（美国）":  "https://webdav.pcloud.com",
	"pCloud（欧洲）":  "https://ewebdav.pcloud.com",
}

// providers 服务商下拉的选项。
var providers = []string{"自定义", "坚果云", "Koofr", "InfiniCLOUD", "pCloud（美国）", "pCloud（欧洲）"}

// autoHourOptions、keepOptions 是下拉文案，取值集合统一在 internal/config 维护。
var (
	autoHourOptions = config.AutoBackupHourOptions()
	keepOptions     = config.KeepOptions()
)

// sidebarIcon 解析侧边栏图标。图标用 Lucide 的线性样式，描边取 currentColor，
// 颜色随侧边栏项的文本色变化（选中时为强调色上的文字色）。
func sidebarIcon(svg string) *ui.SVG { return ui.MustParseSVG([]byte(svg)) }

// heroIcon 用 Heroicons 的路径数据构造 24×24、stroke-width 2 的描边图标，
// 免去每个图标重复书写 SVG 头尾；多段路径按顺序传入。
func heroIcon(paths ...string) *ui.SVG {
	var b strings.Builder
	b.WriteString(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round">`)
	for _, p := range paths {
		b.WriteString(`<path d="`)
		b.WriteString(p)
		b.WriteString(`"/>`)
	}
	b.WriteString(`</svg>`)
	return sidebarIcon(b.String())
}

// 侧边栏图标：路径取自 Heroicons（MIT 许可），24×24 描边样式。
var (
	iconOverview = heroIcon("m2.25 12 8.954-8.955c.44-.439 1.152-.439 1.591 0L21.75 12M4.5 9.75v10.125c0 .621.504 1.125 1.125 1.125H9.75v-4.875c0-.621.504-1.125 1.125-1.125h2.25c.621 0 1.125.504 1.125 1.125V21h4.125c.621 0 1.125-.504 1.125-1.125V9.75M8.25 21h8.25")
	iconBackup   = heroIcon("M16.023 9.348h4.992v-.001M2.985 19.644v-4.992m0 0h4.992m-4.993 0 3.181 3.183a8.25 8.25 0 0 0 13.803-3.7M4.031 9.865a8.25 8.25 0 0 1 13.803-3.7l3.181 3.182m0-4.991v4.99")
	iconSources  = heroIcon("m21 7.5-9-5.25L3 7.5m18 0-9 5.25m9-5.25v9l-9 5.25M3 7.5l9 5.25M3 7.5v9l9 5.25m0-9v9")
	iconRemote   = heroIcon("M2.25 15a4.5 4.5 0 0 0 4.5 4.5H18a3.75 3.75 0 0 0 1.332-7.257 3 3 0 0 0-3.758-3.848 5.25 5.25 0 0 0-10.233 2.33A4.502 4.502 0 0 0 2.25 15Z")
	iconAbout    = heroIcon("m11.25 11.25.041-.02a.75.75 0 0 1 1.063.852l-.708 2.836a.75.75 0 0 0 1.063.853l.041-.021M21 12a9 9 0 1 1-18 0 9 9 0 0 1 18 0Zm-9-3.75h.008v.008H12V8.25Z")
	iconSettings = heroIcon(
		"M9.594 3.94c.09-.542.56-.94 1.11-.94h2.593c.55 0 1.02.398 1.11.94l.213 1.281c.063.374.313.686.645.87.074.04.147.083.22.127.325.196.72.257 1.075.124l1.217-.456a1.125 1.125 0 0 1 1.37.49l1.296 2.247a1.125 1.125 0 0 1-.26 1.431l-1.003.827c-.293.241-.438.613-.43.992a7.723 7.723 0 0 1 0 .255c-.008.378.137.75.43.991l1.004.827c.424.35.534.955.26 1.43l-1.298 2.247a1.125 1.125 0 0 1-1.369.491l-1.217-.456c-.355-.133-.75-.072-1.076.124a6.47 6.47 0 0 1-.22.128c-.331.183-.581.495-.644.869l-.213 1.281c-.09.543-.56.94-1.11.94h-2.594c-.55 0-1.019-.398-1.11-.94l-.213-1.281c-.062-.374-.312-.686-.644-.87a6.52 6.52 0 0 1-.22-.127c-.325-.196-.72-.257-1.076-.124l-1.217.456a1.125 1.125 0 0 1-1.369-.49l-1.297-2.247a1.125 1.125 0 0 1 .26-1.431l1.004-.827c.292-.24.437-.613.43-.991a6.932 6.932 0 0 1 0-.255c.007-.38-.138-.751-.43-.992l-1.004-.827a1.125 1.125 0 0 1-.26-1.43l1.297-2.247a1.125 1.125 0 0 1 1.37-.491l1.216.456c.356.133.751.072 1.076-.124.072-.044.146-.086.22-.128.332-.183.582-.495.644-.869l.214-1.28Z",
		"M15 12a3 3 0 1 1-6 0 3 3 0 0 1 6 0Z")
	iconPower    = heroIcon("M5.636 5.636a9 9 0 1 0 12.728 0M12 3v9")
	iconMinimize = heroIcon("M3 16.5v2.25A2.25 2.25 0 0 0 5.25 21h13.5A2.25 2.25 0 0 0 21 18.75V16.5M16.5 12 12 16.5m0 0L7.5 12m4.5 4.5V3")
	iconClose    = heroIcon("M6 18 18 6M6 6l12 12")
)

// 备份与恢复页用的图标，同样取自 Heroicons（MIT 许可），24×24 描边样式。
var (
	iconClock  = heroIcon("M12 6v6h4.5m4.5 0a9 9 0 1 1-18 0 9 9 0 0 1 18 0Z")
	iconCloud  = heroIcon("M2.25 15a4.5 4.5 0 0 0 4.5 4.5H18a3.75 3.75 0 0 0 1.332-7.257 3 3 0 0 0-3.758-3.848 5.25 5.25 0 0 0-10.233 2.33A4.502 4.502 0 0 0 2.25 15Z")
	iconLaptop = heroIcon("M9 17.25v1.007a3 3 0 0 1-.879 2.122L7.5 21h9l-.621-.621A3 3 0 0 1 15 18.257V17.25m6-12V15a2.25 2.25 0 0 1-2.25 2.25H5.25A2.25 2.25 0 0 1 3 15V5.25m18 0A2.25 2.25 0 0 0 18.75 3H5.25A2.25 2.25 0 0 0 3 5.25m18 0V12a2.25 2.25 0 0 1-2.25 2.25H5.25A2.25 2.25 0 0 1 3 12V5.25")
	iconShield = heroIcon("M9 12.75 11.25 15 15 9.75m-3-7.036A11.959 11.959 0 0 1 3.598 6 11.99 11.99 0 0 0 3 9.749c0 5.592 3.824 10.29 9 11.623 5.176-1.332 9-6.03 9-11.622 0-1.31-.21-2.571-.598-3.751h-.152c-3.196 0-6.1-1.248-8.25-3.285Z")
	iconLink   = heroIcon("M13.19 8.688a4.5 4.5 0 0 1 1.242 7.244l-4.5 4.5a4.5 4.5 0 0 1-6.364-6.364l1.757-1.757m13.35-.622 1.757-1.757a4.5 4.5 0 0 0-6.364-6.364l-4.5 4.5a4.5 4.5 0 0 0 1.242 7.244")
)

func knownProvider(p string) bool {
	for _, v := range providers {
		if v == p {
			return true
		}
	}
	return false
}

// app 是界面状态。
type app struct {
	win *mygo.Window
	svc *appservice.App

	// router 保存页面历史。页面路径也是侧边栏项的 ID。
	router *ui.Router
	// dataDir 是配置文件与快照所在目录，启动时读取一次，供「关于」页展示。
	dataDir string

	cfg      *config.Config // 输入控件直接绑定其字段
	password string         // 不回显已保存的密码；留空表示沿用

	// mode 是按本机 CC Switch / Magpie 安装检测结果映射后的备份恢复模式。
	mode toolmode.Mode

	autoStart bool // 开机自启开关，真实状态由 MyGo 官方 Run 键实现维护

	tray          *mygo.Tray     // 通知栏图标
	trayBackup    *mygo.MenuItem // 托盘菜单里的立即备份项，用于冲突时禁用
	trayAutoStart *mygo.MenuItem // 托盘菜单里的开机启动项，用于同步勾选状态

	quitting bool // App.Quit 的退出序列进行中，窗口 close 须放行

	// 窗口所在显示器与最小尺寸的状态，跨屏和缩放变化时用于判断是否需要重排。
	winDisplayID int64
	winWorkArea  mygo.Rectangle
	winMinSize   mygo.Size

	sources   []appservice.SourceSelectionInfo // 本机检测到的备份来源
	selection map[string]bool                  // part ID -> 是否纳入
	autoHours string                           // 自动备份间隔（下拉绑定）
	keepLabel string                           // 快照保留份数（本地与云端共用，下拉绑定）

	localSnapshots  []string
	localInfos      map[string]appservice.LocalSnapshotInfo // 本地快照文件名 -> 设备与大小
	remoteSnapshots []appservice.RemoteSnapshot
	snapshotDir     string // 实际使用的本地快照目录（含自定义目录）
	remoteErr       string // 云端列表拉取失败的说明，在快照卡片内联显示
	remoteLoading   bool   // 云端列表拉取中（独立于 busy，避免慢网盘锁住全部按钮）
	// remoteRefreshPending 表示拉取期间又请求了刷新（例如上传刚结束），
	// 本次结果返回后需要再拉一次，避免界面一直停在上传前的旧列表。
	remoteRefreshPending bool
	remotePruning        bool // 正在按保留份数清理云端，避免重复触发
	// remoteKey 是当前 remoteSnapshots 所属的 WebDAV 目标（地址+账号+根目录）。
	// 换了服务商或地址后它与当前配置不一致，界面据此丢弃上一台服务器的列表。
	remoteKey string

	busy bool

	// 操作结果弹窗：手动操作的结果与失败提示。
	showResult  bool
	resultTitle string
	resultMsg   string

	// 待显示的轻提示（Toast）。在下一帧 view 里消费。
	// detail 非空时用 MyGo 的两行 Toast（标题加粗、说明次色），避免把多行塞进标题。
	pendingToast       string
	pendingToastDetail string

	// 测试连接的内联结果（不弹框）：进行中 / 成功 / 失败文案。
	testConnecting bool
	testResult     string
	testFailed     bool

	expandedSources map[string]bool // 备份内容来源的子项展开状态

	askDelete      bool
	deleteTarget   string
	deleteScope    string // 删除确认框的范围：scopeBoth / scopeLocal / scopeRemote
	askRestore     bool
	restoreTarget  string
	restoreRemote  bool
	restoreInfo    *appservice.SnapshotInfo
	pendingData    []byte
	askClearConfig bool

	// 恢复进度弹框：restoring 任务执行中。弹框可以随时关闭（任务继续），
	// 取消按钮通过 restoreCancel 真正中止任务。
	restoring         bool
	restoreDlgOpen    bool
	restoreStage      string // "download" 云端下载 / "write" 本地写回
	restoreProg       int
	restoreTotal      int
	restoreStart      time.Time
	restoreCancel     context.CancelFunc
	restoreCancelling bool
	askCancelRestore  bool

	// 备份进度弹框：backingUp 任务执行中。弹框可收起（任务继续），取消按钮真正中止上传。
	backingUp        bool
	backupDlgOpen    bool
	backupStage      string // "prepare" 收集打包 / "upload" 上传
	backupProg       int64
	backupTotal      int64
	backupStart      time.Time
	backupCancel     context.CancelFunc
	backupCancelling bool

	// 上传进度：把本地已有快照上传到云端，按文件数计进度。
	uploading        bool
	uploadDlgOpen    bool
	uploadDone       int
	uploadTotal      int
	uploadName       string
	uploadBytesDone  int64
	uploadBytesTotal int64
	uploadStart      time.Time
	uploadCancel     context.CancelFunc
	uploadCancelling bool

	// 更新检查与安装。检查结果只用于「关于」页展示，失败不打扰用户。
	updateChecking  bool
	updateChecked   bool
	updateNoRelease bool
	updateErr       string
	latestRelease   *update.Release
	latestSource    update.Source // latestRelease 所属的来源
	updateAvailable bool
	// updateSourceIdx 是「关于」页更新源分段控件的选中索引，与 cfg.UpdateSource 同步。
	updateSourceIdx int
	// updateCooldownUntil 是手动检查更新的冷却截止时间；冷却期内点击只提示，不发请求。
	updateCooldownUntil time.Time

	askUpdate        bool
	updateDlgOpen    bool
	updatePhase      string // "download" 下载 / "verify" 校验 / "apply" 安装
	updateProg       int64
	updateTotal      int64
	updateCancel     context.CancelFunc
	updateCancelling bool
}

func main() {
	// 更新辅助进程：等待主程序退出，覆盖 exe 并重启。必须在界面初始化前处理。
	if len(os.Args) > 1 && os.Args[1] == config.ApplyFlag {
		os.Exit(update.RunApplyHelper(os.Args[1:]))
	}

	// 单实例身份固定为 AppName，不随 exe 文件名变化：
	// MyGo 默认用可执行文件名做锁标识，复制或改名后的副本会被当成另一个软件。
	mygo.App.SetName(config.AppName)

	// 单实例：已有一个实例在跑时，新进程把命令行与工作目录转给它后直接退出；
	// 第一个实例在 OnSecondInstance 里把主窗口调到前台。
	if !mygo.App.RequestSingleInstanceLock() {
		return
	}

	cfg, err := config.LoadOrCreate()
	if err != nil {
		log.Fatal(err)
	}
	// 服务商下拉绑定的值必须在选项列表内，否则显示空白；空值/未知值归一为"自定义"。
	if !knownProvider(cfg.Remote.Provider) {
		cfg.Remote.Provider = "自定义"
	}
	a := &app{cfg: cfg, svc: appservice.NewApp(), router: ui.NewRouter("/overview")}
	if dir, err := config.DataDir(); err == nil {
		a.dataDir = dir
	}
	a.refreshSnapshotDir(cfg)
	a.autoHours = config.AutoBackupHoursLabel(cfg.AutoBackupHours)
	a.keepLabel = config.KeepLabel(cfg.KeepSnapshots)
	// 更新源来自配置，未知值归一为 GitHub。
	cfg.UpdateSource = string(update.NormalizeSource(cfg.UpdateSource))
	a.updateSourceIdx = updateSourceIndex(update.Source(cfg.UpdateSource))
	a.remoteKey = remoteIdentity(cfg)

	// App.Quit 的退出序列会逐个走窗口 close 事件，「最小化到托盘」的关闭拦截
	// 必须在退出期间放行，否则托盘「退出程序」会被当作窗口关闭而取消。
	mygo.App.OnBeforeQuit(func(*mygo.QuitEvent) { a.quitting = true })
	mygo.App.OnQuitCanceled(func() { a.quitting = false })

	// 再次双击 exe：新进程被单实例闸转手后退出，这里把主窗口调到前台。
	mygo.App.OnSecondInstance(func([]string, string) { a.showFromTray() })

	mygo.App.WhenReady(func() {
		// 初始尺寸按主显示器工作区收敛，避免高缩放下标题栏和内容跑出屏幕。
		sizes := initialWindowSizes()
		a.win = mygo.NewWindow(mygo.WindowOptions{
			Title:     config.DisplayName,
			Width:     sizes.width,
			Height:    sizes.height,
			MinWidth:  sizes.minWidth,
			MinHeight: sizes.minHeight,
			Content:   ui.View(a.view),
		})
		// 初始尺寸按主显示器工作区收敛后，记录窗口所在显示器与最小尺寸。
		a.winMinSize = mygo.Size{Width: sizes.minWidth, Height: sizes.minHeight}
		if d := mygo.Screen.PrimaryDisplay(); validWorkArea(d.WorkArea) {
			a.winDisplayID, a.winWorkArea = d.ID, d.WorkArea
		}
		// 运行中切换分辨率或缩放比例时，窗口尺寸按 DIP 保持，可能超出新工作区，
		// 这里跟着把窗口收回屏幕内。跨屏拖动由 OnMove 走同一套逻辑。
		mygo.Screen.OnDisplaysChanged(a.syncWindowToDisplay)
		a.win.OnMove(a.syncWindowToDisplay)
		// 标题栏与任务栏图标。exe 文件图标由 rsrc_windows_amd64.syso 提供。
		if err := a.win.SetIcon(logoPNG); err != nil {
			log.Printf("设置窗口图标失败: %v", err)
		}
		// 开启「关闭到托盘」时拦截窗口关闭，只隐藏不退出；退出序列进行中放行。
		a.win.OnClose(func(e *mygo.CloseEvent) {
			if a.cfg.CloseToTray && !a.quitting {
				e.PreventDefault()
				a.win.Hide()
			}
		})
		a.autoStart = mygo.App.OpenAtLogin()
		a.detectToolMode()
		a.setUpTray()
		a.loadSources()
		a.refreshLocal()
		// 启动时静默检查一次更新；失败只在「关于」页显示，不干扰使用。
		a.checkUpdate(false)
		// 已完整配置 WebDAV 时启动即拉一次云端快照列表；配置不全不请求，避免误报错误。
		if appservice.ValidateRemote(cfg) == nil {
			a.fetchRemoteQuiet()
		}
		go a.autoBackupLoop()
	})
	if err := mygo.App.Run(); err != nil {
		log.Fatal(err)
	}
}

// view 构建窗口：左侧导航固定，右侧由路由器显示当前页面。
// 页面切换不重建侧边栏；后台任务状态保存在 app 上，跨页不丢失。
func (a *app) view(c *ui.Context) {
	ui.Row(c).Fill().AlignItems(ui.Stretch).Children(func() {
		a.sidebar(c)
		// MinWidth(0) 让页面内容随窗口收窄，不把侧边栏挤出去。
		ui.Column(c).Grow(1).MinWidth(0).Children(func() {
			a.router.View(c, func(r *ui.Route) {
				ui.Scroll(c).Grow(1).Padding(24, 28, 32).Gap(16).Children(func() {
					a.page(c, r)
				})
			})
		})
		a.alertsView(c)
	})
}

// sidebar 渲染左侧导航。选中项的 ID 就是路由路径。
func (a *app) sidebar(c *ui.Context) {
	t := c.Theme()
	ui.Column(c).Width(220).Shrink(0).Background(t.Surface).Children(func() {
		ui.Row(c).Padding(16, 14, 8, 14).Gap(10).AlignItems(ui.Center).Children(func() {
			brandMark(c, 30)
			ui.Column(c).Gap(1).Grow(1).MinWidth(0).Children(func() {
				ui.Text(c, config.DisplayName).FontSize(14).Bold().SingleLine()
				ui.Text(c, "多 IDE 配置 · 技能 · 记忆").FontSize(t.FontSize - 2).TextColor(t.TextMuted).SingleLine()
			})
		})
		page := a.router.Path()
		if ui.Sidebar(c, &page, func() {
			ui.SidebarItem(c, "/overview", iconOverview, "概览")
			ui.SidebarItem(c, "/backup", iconBackup, "备份与恢复")
			ui.SidebarItem(c, "/sources", iconSources, "备份内容")
			ui.SidebarItem(c, "/remote", iconRemote, "WebDAV 设置")
			ui.SidebarItem(c, "/settings", iconSettings, "设置")
			ui.SidebarItem(c, "/about", iconAbout, "关于")
		}).Grow(1).Label("导航").Changed() {
			a.router.Push(page)
		}
		switch {
		case a.backingUp:
			a.sidebarProgress(c, a.backupShortStatus(), func() {
				a.backupDlgOpen = true
				a.win.Invalidate()
			})
		case a.restoring:
			a.sidebarProgress(c, a.restoreShortStatus(), func() {
				a.restoreDlgOpen = true
				a.win.Invalidate()
			})
		case a.uploading:
			a.sidebarProgress(c, a.uploadShortStatus(), func() {
				a.uploadDlgOpen = true
				a.win.Invalidate()
			})
		}
		ui.Divider(c)
		ui.Text(c, "上次备份 "+backupAgoLabel(a.cfg.LastBackup)).FontSize(t.FontSize-2).
			TextColor(t.TextMuted).Padding(10, 14, 14, 14).SingleLine()
	})
}

// sidebarProgress 是侧边栏底部的任务进度行，附带「查看」按钮重新打开进度弹框。
func (a *app) sidebarProgress(c *ui.Context, status string, open func()) {
	t := c.Theme()
	ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(6).Padding(0, 14, 4, 14).Children(func() {
		ui.Text(c, status).FontSize(t.FontSize - 2).TextColor(t.Accent).Grow(1).SingleLine()
		ui.Button(c, "查看").Padding(2, 8).OnClick(open)
	})
}

// page 按路由路径构建页面。
func (a *app) page(c *ui.Context, r *ui.Route) {
	switch {
	case r.Match("/overview"):
		r.Title("概览")
		a.overviewPage(c)
	case r.Match("/backup"):
		r.Title("备份与恢复")
		a.backupPage(c)
	case r.Match("/sources"):
		r.Title("备份内容")
		a.sourcesPage(c)
	case r.Match("/remote"):
		r.Title("WebDAV 设置")
		a.remotePage(c)
	case r.Match("/settings"):
		r.Title("设置")
		a.settingsPage(c)
	case r.Match("/about"):
		r.Title("关于")
		a.aboutPage(c)
	default:
		ui.Text(c, "页面不存在").TextColor(c.Theme().TextMuted)
	}
}

// pageHeader 是每个页面顶部统一的标题与说明。
func (a *app) pageHeader(c *ui.Context, title, desc string) {
	t := c.Theme()
	ui.Column(c).Gap(2).Children(func() {
		ui.Text(c, title).FontSize(20).Bold()
		ui.Text(c, desc).FontSize(t.FontSize - 2).TextColor(t.TextMuted)
	})
}

// card 是带圆角边框的分区容器。上内边距收窄，标题用强调条与正文区分。
func card(c *ui.Context, fn func()) {
	t := c.Theme()
	ui.Column(c).FillWidth().Gap(10).Padding(12, 16, 16, 16).Radius(t.Radius+2).
		Background(t.Background).Border(1, t.Border).Children(fn)
}

// toolModeCard 只在概览页展示本机工具的接入方式与“重新检测”入口。
// 文案与状态基调由 toolmode 包集中提供，这里只负责映射主题色。
func (a *app) toolModeCard(c *ui.Context) {
	t := c.Theme()
	color := t.TextMuted
	switch a.mode.Tone() {
	case toolmode.ToneActive:
		color = t.Accent
	case toolmode.ToneDanger:
		color = t.Danger
	}
	card(c, func() {
		statusBanner(c, iconLink, color, "工具接入方式", a.mode.Summary(), func() {
			statusBadge(c, a.mode.Label(), color)
			ui.Button(c, "重新检测").Disabled(a.busy).OnClick(a.refreshToolMode)
		})
	})
}

// detectToolMode 读取本机安装检测并映射为当前模式，同时同步托盘备份入口的禁用状态。
// 须在主线程调用。
func (a *app) detectToolMode() {
	mode, _ := toolmode.DetectMode()
	a.mode = mode
	if a.trayBackup != nil {
		a.trayBackup.SetEnabled(!a.conflictActive())
	}
}

// conflictActive 报告当前是否处于双装冲突状态。
func (a *app) conflictActive() bool {
	return a.mode == toolmode.ModeConflict
}

// blockConflict 在冲突状态弹出提示并返回 true，用于拦截备份/恢复入口。
func (a *app) blockConflict() bool {
	if !a.conflictActive() {
		return false
	}
	a.showDialog("检测到安装冲突", toolmode.ConflictMessage())
	a.win.Invalidate()
	return true
}

// syncModeAfterConflict 在备份或恢复返回冲突错误时同步界面模式与来源，
// 让用户无需重启即可看到冲突提示和“重新检测”入口。
func (a *app) syncModeAfterConflict(err error) {
	if !errors.Is(err, toolmode.ErrConflict) {
		return
	}
	a.detectToolMode()
	a.loadSources()
}

// refreshToolMode 重新检测本机安装状态并刷新备份来源。
func (a *app) refreshToolMode() {
	if a.busy {
		return
	}
	a.detectToolMode()
	a.loadSources()
	if a.mode == toolmode.ModeConflict {
		a.toast("检测到安装冲突，请卸载其中一个后重新检测。")
	} else {
		a.toast("当前接入方式：" + a.mode.Label() + "。")
	}
	a.win.Invalidate()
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
	compactModal(c, open, func() {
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
		ui.Row(c).Fill().AlignItems(ui.Center).Gap(12).Children(func() {
			ui.Row(c).Grow(1).AlignItems(ui.Center).Gap(8).Children(func() {
				accentBar(c)
				ui.Column(c).Gap(1).Children(func() {
					ui.Text(c, "备份来源").Bold()
					ui.Text(c, "勾选后立即保存，下次备份生效").
						FontSize(t.FontSize - 2).TextColor(t.TextMuted)
				})
			})
			if len(a.sources) > 0 {
				// 全局全选框：全部选中为勾选，部分为混合态；点击在全选与全不选之间切换。
				state := a.allSourcesState()
				if ui.CheckboxState(c.Key("__all_sources__"), &state, "全选").Changed() {
					a.setAllChecked(state == ui.CheckOn)
				}
			}
		})
		if len(a.sources) == 0 {
			noticePanel(c, "正在检测本机目录…", t.TextMuted)
			return
		}
		// 全部来源平铺渲染，页面滚动负责查看；多子项来源默认收起，点击"子项"展开。
		ui.Column(c).Fill().Gap(6).Children(func() {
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
	color := t.Accent
	status := "可备份"
	if !s.Found {
		color = t.Danger
		status = "未检测到"
	}
	ui.Column(c).Fill().Gap(6).Padding(10, 12).Radius(t.Radius + 2).
		Background(t.Surface).Children(func() {
		ui.Row(c).Fill().AlignItems(ui.Center).Gap(10).Children(func() {
			// 主勾选框：全部子项选中才算勾选，部分选中显示为混合态；
			// 点击时部分/未选变全选，已全选则全部取消。
			state := a.sourceState(s)
			if ui.CheckboxState(c.Key(s.ID), &state, "").Changed() {
				a.setSourceChecked(s, state == ui.CheckOn)
			}
			ui.Column(c).Grow(1).Gap(1).Children(func() {
				ui.Text(c, s.Title).Bold()
				ui.Text(c, s.Desc).FontSize(t.FontSize - 2).TextColor(t.TextMuted)
			})
			statusBadge(c, status, color)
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
			ui.Divider(c)
			ui.Column(c).Fill().Gap(2).Padding(0, 0, 0, 28).Children(func() {
				for _, p := range s.Parts {
					pp := p
					// 读取实时选择状态，而不是 DiscoverSources 时的快照，否则勾选无法回显。
					on := a.selection[pp.ID]
					if ui.Checkbox(c.Key(pp.ID), &on, pp.Title).Changed() {
						a.setPartChecked(pp.ID, on)
					}
				}
			})
		}
	})
}

// allSourcesState 返回全局全选框状态：全部子项选中为勾选，部分为混合，全未选为未勾选。
func (a *app) allSourcesState() ui.CheckState {
	total, on := 0, 0
	for _, s := range a.sources {
		for _, p := range s.Parts {
			total++
			if a.selection[p.ID] {
				on++
			}
		}
	}
	switch {
	case total == 0 || on == total:
		return ui.CheckOn
	case on == 0:
		return ui.CheckOff
	default:
		return ui.CheckMixed
	}
}

// setAllChecked 一次性勾选或取消所有来源的全部子项。
func (a *app) setAllChecked(all bool) {
	if a.selection == nil {
		a.selection = make(map[string]bool)
	}
	for _, s := range a.sources {
		for _, p := range s.Parts {
			a.selection[p.ID] = all
		}
	}
	a.persistSelection()
}

// sourceState 返回来源主勾选框的状态：全部选中为勾选，部分为混合，全未选为未勾选。
func (a *app) sourceState(s appservice.SourceSelectionInfo) ui.CheckState {
	if len(s.Parts) == 0 {
		return ui.CheckOn
	}
	on := 0
	for _, p := range s.Parts {
		if a.selection[p.ID] {
			on++
		}
	}
	switch {
	case on == len(s.Parts):
		return ui.CheckOn
	case on == 0:
		return ui.CheckOff
	default:
		return ui.CheckMixed
	}
}

func (a *app) setSourceChecked(s appservice.SourceSelectionInfo, all bool) {
	if a.selection == nil {
		a.selection = make(map[string]bool)
	}
	for _, p := range s.Parts {
		a.selection[p.ID] = all
	}
	a.persistSelection()
}

func (a *app) setPartChecked(part string, on bool) {
	if a.selection == nil {
		a.selection = make(map[string]bool)
	}
	a.selection[part] = on
	a.persistSelection()
}

// persistConfig 把当前配置写盘：失败弹框说明来源，无论成败都刷新界面，
// 返回是否写入成功。成功后的提示由调用方按各自文案补充。
func (a *app) persistConfig(source string) bool {
	err := config.Save(a.cfg)
	a.win.Invalidate()
	if err != nil {
		a.showDialog("保存"+source+"失败", err.Error())
		return false
	}
	return true
}

// persistSelection 把当前选择写入配置并立即落盘，避免上传时遗漏。
// 只更新当前可见子项，保留被模式隐藏来源（如 Magpie 模式的 agents/ccswitch）的选择。
func (a *app) persistSelection() {
	merged := make(map[string]bool, len(a.cfg.Sources)+len(a.selection))
	for part, on := range a.cfg.Sources {
		merged[part] = on
	}
	for part, on := range a.selection {
		merged[part] = on
	}
	a.cfg.Sources = merged
	a.persistConfig("备份内容选择")
}

// providerHint 返回服务商相关的地址填写提示，避免用户把模板原样当成真实地址。
func providerHint(provider string) string {
	switch provider {
	case "InfiniCLOUD":
		return "地址形如 https://<你的ID>.teracloud.jp/dav/，<你的ID> 换成 My Page 里「外部应用连接」显示的连接 ID；" +
			"需先在 My Page 开启外部应用连接并获取应用密码。"
	case "Koofr":
		return "地址形如 https://app.koofr.net/dav/Koofr；密码用「应用密码」（App password），不是登录密码。"
	case "坚果云":
		return "密码用「应用密码」，在坚果云网页版「安全选项」里生成。"
	case "自定义":
		return "自建 / NAS 的地址通常形如 https://192.168.1.10:5005/dav/，端口按设备实际设置填写。"
	default:
		return ""
	}
}

func (a *app) formCard(c *ui.Context) {
	t := c.Theme()
	card(c, func() {
		ui.Row(c).AlignItems(ui.Center).Gap(8).Children(func() {
			accentBar(c)
			ui.Text(c, "连接信息").Bold()
		})
		// 用 MyGo 的 Form/Field：标签独立成列并自动对齐，说明与错误由字段统一排版。
		ui.Form(c, func() {
			ui.Field(c, "服务商", func() {
				if ui.Select(c, &a.cfg.Remote.Provider, providers).FillWidth().Changed() {
					if u, ok := presets[a.cfg.Remote.Provider]; ok {
						a.cfg.Remote.URL = u
					}
				}
			})
			ui.Field(c, "远程根目录", func() {
				ui.TextInput(c, &a.cfg.Remote.RootDir).FillWidth().Placeholder(config.AppName)
			})
			ui.Field(c, "服务器地址", func() {
				ui.TextInput(c, &a.cfg.Remote.URL).FillWidth().Placeholder("https://dav.example.com/dav/")
				fieldHint(c, providerHint(a.cfg.Remote.Provider))
			})
			ui.Field(c, "HTTPS 证书", func() {
				ui.Checkbox(c, &a.cfg.Remote.InsecureTLS, "忽略证书错误（自签名证书时开启）")
			})
			ui.Field(c, "账户", func() {
				ui.TextInput(c, &a.cfg.Remote.Username).FillWidth().Placeholder("邮箱或用户名")
			})
			ui.Field(c, "密码", func() {
				ui.TextInput(c, &a.password).FillWidth().Password().Placeholder("留空则沿用已保存的密码")
			})
			ui.Field(c, "加密密钥", func() {
				ui.TextInput(c, &a.cfg.EncryptionKey).FillWidth().Password().Placeholder("留空则不加密")
				fieldHint(c, "只保存在本机；换机恢复时需要填写同一密钥。")
			})
			ui.Field(c, "保留份数", func() {
				if ui.Select(c, &a.keepLabel, keepOptions).Width(160).Changed() {
					a.cfg.KeepSnapshots = config.ParseKeep(a.keepLabel)
					if a.persistConfig("保留份数") {
						// 调小份数后立刻清理本地超额快照，避免列表继续显示旧份数。
						a.svc.PruneLocalToKeep()
						a.refreshLocal()
						a.pruneRemoteToKeep()
					}
				}
				fieldHint(c, "本地与云端共用。")
			})
		})
		ui.Row(c).Gap(8).Children(func() {
			label := "测试连接"
			if a.testConnecting {
				label = "正在测试…"
			}
			ui.Button(c, label).Disabled(a.busy || a.testConnecting).OnClick(a.runTestConnection)
			ui.Button(c, "保存").Disabled(a.busy).OnClick(a.saveConfig)
			ui.Button(c, "清除配置").Disabled(a.busy).OnClick(func() { a.askClearConfig = true })
		})
		// 测试结果用内联小字显示，不弹框；只有真正需要确认的操作才用弹框。
		if a.testResult != "" {
			color := t.TextMuted
			if a.testFailed {
				color = t.Danger
			}
			ui.Text(c, a.testResult).FontSize(t.FontSize - 2).TextColor(color)
		}
	})
}

// overviewPage 是首页：一眼看清备份状态，并给出下一步动作。
func (a *app) overviewPage(c *ui.Context) {
	a.pageHeader(c, "概览", "本机 AI 配置的备份状态")
	a.toolModeCard(c)

	configured := a.remoteConfigured()
	title, desc := a.overviewStatus(configured)

	// 状态横幅：图标与文案同源，状态色贯穿图标、底纹与徽标；操作按钮单独一行。
	statusIcon, statusColor := a.overviewStatusStyle(c, configured)
	card(c, func() {
		statusBanner(c, statusIcon, statusColor, title, desc, func() {
			a.webdavPill(c, configured)
		})
		ui.Divider(c)
		ui.Row(c).Gap(8).Children(func() {
			ui.PrimaryButton(c, "立即备份").Disabled(a.busy || a.conflictActive()).OnClick(a.runBackup)
			ui.Button(c, "查看快照").OnClick(func() { a.router.Push("/backup") })
			if !configured {
				ui.Button(c, "配置 WebDAV（可选）").OnClick(func() { a.router.Push("/remote") })
			}
		})
	})

	a.overviewStatsCard(c)
	a.dataLocationCard(c)
	a.contentSummaryCard(c)
}

// overviewStatsCard 在首页用三格概括备份态势：已选内容、本地与云端快照数，
// 复用「备份与恢复」页的 statCell，保持两处视觉一致。
func (a *app) overviewStatsCard(c *ui.Context) {
	t := c.Theme()
	total, on := 0, 0
	for _, s := range a.sources {
		if !s.Found {
			continue
		}
		for _, p := range s.Parts {
			if !p.Found {
				continue
			}
			total++
			if a.selection[p.ID] {
				on++
			}
		}
	}
	cloud := "未启用"
	if a.remoteConfigured() {
		cloud = fmt.Sprintf("%d 份", len(a.remoteRows()))
	}
	card(c, func() {
		ui.Grid(c).Columns(3).Gap(0).Children(func() {
			a.statCell(c, iconSources, "已备份内容", fmt.Sprintf("%d / %d 项", on, total), t.Accent)
			a.statCell(c, iconLaptop, "本地快照", fmt.Sprintf("%d 份", len(a.localSnapshots)), t.Accent)
			a.statCell(c, iconCloud, "云端快照", cloud, t.Warning)
		})
	})
}

// overviewStatusStyle 返回状态横幅的图标与颜色：云端未启用用强调色，
// 无备份或已逾期用警告色，正常用成功色。
func (a *app) overviewStatusStyle(c *ui.Context, configured bool) (*ui.SVG, ui.Color) {
	t := c.Theme()
	last := strings.TrimSpace(a.cfg.LastBackup)
	if !configured {
		if last == "" || a.backupOverdue() {
			return iconClock, t.Warning
		}
		return iconLaptop, t.Accent
	}
	if last == "" || a.backupOverdue() {
		return iconClock, t.Warning
	}
	return iconShield, t.Success
}

// remoteConfigured 判断 WebDAV 信息是否完整。表单里刚输入但未保存的密码也算。
func (a *app) remoteConfigured() bool {
	cfg := *a.cfg
	if a.password != "" {
		cfg.Remote.Password = a.password
	}
	return appservice.ValidateRemote(&cfg) == nil
}

// overviewStatus 返回首页状态卡的标题与说明，按配置和备份情况切换。
func (a *app) overviewStatus(configured bool) (string, string) {
	last := strings.TrimSpace(a.cfg.LastBackup)
	switch {
	case !configured && last == "":
		return "先保存一份本地快照", "无需 WebDAV：快照先保存在本机，之后配置网盘可一键上传到云端。"
	case !configured && a.backupOverdue():
		return "该备份了", fmt.Sprintf("距上次本地备份已 %s，自动备份%s。", agoLabel(last), boolOnOff(a.cfg.AutoBackup))
	case !configured:
		return "本地备份正常", fmt.Sprintf("上次备份 %s · 本地 %d 份，云端未启用。",
			agoLabel(last), len(a.localSnapshots))
	case last == "":
		return "还没有备份", "生成第一份快照，之后随时可以恢复。"
	case a.backupOverdue():
		return "该备份了", fmt.Sprintf("距上次备份已 %s，自动备份%s。", agoLabel(last), boolOnOff(a.cfg.AutoBackup))
	default:
		return "备份正常", fmt.Sprintf("上次备份 %s · 云端 %d 份，本地 %d 份。",
			agoLabel(last), len(a.remoteRows()), len(a.localSnapshots))
	}
}

// backupOverdue 判断是否已超过备份周期：开启自动备份时按间隔，否则按 7 天。
func (a *app) backupOverdue() bool {
	age := lastBackupAge(a.cfg.LastBackup)
	if a.cfg.AutoBackup {
		hours := config.NormalizeAutoBackupHours(a.cfg.AutoBackupHours)
		return age > time.Duration(hours)*time.Hour
	}
	return age > manualBackupOverdue
}

// fieldHint 是字段下方的说明文字：比主标小一号，用次要色。
// MyGo 的 Field.Description 用 FontSize-1，与项目统一的辅助字号差一档，故自行渲染。
func fieldHint(c *ui.Context, text string) {
	if text == "" {
		return
	}
	t := c.Theme()
	ui.Text(c, text).FontSize(t.FontSize - 2).TextColor(t.TextMuted)
}

// statusBanner 是带主题色图标块、标题说明列与右侧附加内容的横向状态行，
// 供工具接入方式与备份状态两处共用同一套视觉结构。
func statusBanner(c *ui.Context, icon *ui.SVG, color ui.Color, title, desc string, trailing func()) {
	t := c.Theme()
	ui.Row(c).Fill().AlignItems(ui.Center).Gap(14).Children(func() {
		ui.Box(c).Size(48, 48).Radius(t.Radius + 2).Background(color.Alpha(0.12)).
			Center().Children(func() {
			ui.Icon(c, icon).FontSize(24).TextColor(color)
		})
		ui.Column(c).Grow(1).Gap(4).MinWidth(0).Children(func() {
			ui.Text(c, title).FontSize(17).Bold()
			ui.Text(c, desc).FontSize(t.FontSize - 2).TextColor(t.TextMuted)
		})
		if trailing != nil {
			trailing()
		}
	})
}

// statusBadge 是 MyGo 的胶囊徽标：正常用主题强调色，异常用危险色。
func statusBadge(c *ui.Context, label string, color ui.Color) {
	ui.Badge(c, label).Background(color.Alpha(0.12)).TextColor(color)
}

// noticePanel 是卡片内的提示条：整行浅色底，用于空状态、加载中与错误提示。
// 用颜色的低透明度版本作为底色，文字仍用原色，避免提示散落在正文里。
func noticePanel(c *ui.Context, text string, color ui.Color) {
	t := c.Theme()
	ui.Column(c).FillWidth().Padding(12, 14).Radius(t.Radius + 2).
		Background(color.Alpha(0.08)).Children(func() {
		ui.Text(c, text).FontSize(t.FontSize - 2).TextColor(color)
	})
}

// stepRow 是「使用流程」里的一步：左侧序号徽标，右侧正文。
func stepRow(c *ui.Context, n int, text string) {
	t := c.Theme()
	ui.Row(c).Fill().AlignItems(ui.Center).Gap(10).Children(func() {
		ui.Badge(c, fmt.Sprint(n)).Background(t.Accent.Alpha(0.12)).TextColor(t.Accent)
		ui.Text(c, text).Grow(1)
	})
}

// webdavPill 是首页右上角的存储模式标记。
func (a *app) webdavPill(c *ui.Context, configured bool) {
	t := c.Theme()
	label, bg, fg := "仅本地模式", t.TextMuted.Alpha(0.12), t.TextMuted
	switch {
	case configured && a.cfg.Remote.UploadDisabled:
		label, bg, fg = "WebDAV 已配置 · 上传已关", t.Warning.Alpha(0.12), t.Warning
	case configured:
		label, bg, fg = "WebDAV 已配置", t.Accent.Alpha(0.12), t.Accent
	}
	ui.Row(c).AlignItems(ui.Center).Gap(6).Padding(4, 10).Radius(999).Background(bg).Shrink(0).Children(func() {
		ui.Box(c).Width(7).Height(7).Radius(4).Background(fg)
		ui.Text(c, label).FontSize(t.FontSize - 2).TextColor(fg).SingleLine()
	})
}

// dataLocationCard 展示配置与快照的落盘位置，概览与「关于」页共用。
func (a *app) dataLocationCard(c *ui.Context) {
	t := c.Theme()
	card(c, func() {
		ui.Row(c).AlignItems(ui.Center).Gap(8).Children(func() {
			accentBar(c)
			ui.Text(c, "数据位置").Bold()
		})
		if a.dataDir == "" {
			noticePanel(c, "无法获取数据目录。", t.Danger)
		} else {
			ui.Column(c).Gap(8).Children(func() {
				a.dataDirRow(c, "配置", filepath.Join(a.dataDir, "config.json"), a.dataDir)
				dir := a.snapshotDir
				if dir == "" {
					dir = filepath.Join(a.dataDir, "snapshots")
				}
				a.dataDirRow(c, "快照", dir, dir)
			})
		}
		ui.Text(c, "快照只保存在本机和你的 WebDAV 网盘，不经过任何第三方服务。").
			FontSize(t.FontSize - 2).TextColor(t.TextMuted)
		ui.Text(c, "加密密钥只保存在本机。换机恢复时需要填写同一密钥，否则云端快照无法解密。").
			FontSize(t.FontSize - 2).TextColor(t.TextMuted)
	})
}

// dataDirRow 是数据位置卡片里的一行：标签、路径占满剩余宽度、右侧打开按钮。
// 用普通 Row 而不是 Form/Field，让按钮保持和「立即备份」一致的默认高度。
func (a *app) dataDirRow(c *ui.Context, label, path, dir string) {
	t := c.Theme()
	ui.Row(c).Fill().AlignItems(ui.Center).Gap(8).Children(func() {
		ui.Text(c, label).TextColor(t.TextMuted).Shrink(0)
		ui.Text(c, path).Grow(1).MinWidth(0).SingleLine()
		ui.Button(c, "打开").OnClick(func() { a.openDir(dir) })
	})
}

// openDir 用系统资源管理器打开一个目录；目录不可访问或启动失败时弹框提示。
func (a *app) openDir(dir string) {
	if dir == "" {
		return
	}
	if _, err := os.Stat(dir); err != nil {
		a.showDialog("无法打开目录", "目录不存在或不可访问："+dir)
		return
	}
	// explorer.exe 即使成功打开目录也常返回非零退出码，因此只启动、不查退出码。
	if err := exec.Command("explorer.exe", filepath.Clean(dir)).Start(); err != nil {
		a.showDialog("无法打开目录", err.Error())
	}
}

// contentSummaryCard 在首页展示已选的备份内容概况。
func (a *app) contentSummaryCard(c *ui.Context) {
	t := c.Theme()
	total, on := 0, 0
	var names []string
	for _, s := range a.sources {
		if !s.Found {
			continue
		}
		names = append(names, s.Title)
		for _, p := range s.Parts {
			if !p.Found {
				continue
			}
			total++
			if a.selection[p.ID] {
				on++
			}
		}
	}
	card(c, func() {
		ui.Row(c).Fill().AlignItems(ui.Center).Children(func() {
			ui.Row(c).Grow(1).AlignItems(ui.Center).Gap(8).Children(func() {
				accentBar(c)
				ui.Text(c, "备份内容").Bold()
			})
			ui.Button(c, "调整").OnClick(func() { a.router.Push("/sources") })
		})
		switch {
		case len(a.sources) == 0:
			noticePanel(c, "正在检测本机目录…", t.TextMuted)
		case total == 0:
			noticePanel(c, "本机未检测到可备份的配置。", t.Danger)
		default:
			ui.Text(c, fmt.Sprintf("已选 %d / %d 项", on, total)).FontSize(t.FontSize - 2)
			if len(names) > 0 {
				// 用可换行的 chip 行完整展示，每个来源名整体不拆开；
				// 不用 SingleLine：那会把内容截成省略号。
				ui.Row(c).Fill().Wrap().Gap(6).Children(func() {
					for _, name := range names {
						sourceChip(c, name)
					}
				})
			}
		}
	})
}

// sourceChip 是概览页里的一个来源名标签，整词显示、不省略。
func sourceChip(c *ui.Context, name string) {
	t := c.Theme()
	ui.Row(c).Shrink(0).Padding(2, 8).Radius(t.Radius).Background(t.Surface).Children(func() {
		ui.Text(c, name).FontSize(t.FontSize - 2).TextColor(t.Text)
	})
}

// backupPage 是「备份与恢复」页：生成新快照与恢复历史版本。
// 自动备份策略在「设置」页配置，本页只负责手动生成与恢复。
func (a *app) backupPage(c *ui.Context) {
	a.pageHeader(c, "备份与恢复", "生成新快照、恢复历史版本")

	a.backupStatsCard(c)
	a.snapshotsCard(c)
}

// backupStatsCard 在页面顶部用四个数据格概括备份状态：最近备份、最近恢复、
// 本地与云端快照数。图标与数值同色，次要标签用弱化色。
func (a *app) backupStatsCard(c *ui.Context) {
	t := c.Theme()
	configured := a.remoteConfigured()
	card(c, func() {
		ui.Grid(c).Columns(2).Gap(0).Children(func() {
			a.statCell(c, iconClock, "最近备份", backupAgoLabel(a.cfg.LastBackup), t.Accent)
			a.statCell(c, iconShield, "最近恢复", restoreAgoLabel(a.cfg.LastRestore), t.Success)
			remoteCount := "未启用"
			if configured {
				remoteCount = fmt.Sprintf("%d 份", len(a.remoteRows()))
			}
			a.statCell(c, iconLaptop, "本地快照", fmt.Sprintf("%d 份", len(a.localSnapshots)), t.Accent)
			a.statCell(c, iconCloud, "云端快照", remoteCount, t.Warning)
		})
	})
}

// statCell 是统计卡里的一个数据格：左侧色块托底图标，右侧标签与数值。
func (a *app) statCell(c *ui.Context, icon *ui.SVG, label, value string, color ui.Color) {
	t := c.Theme()
	ui.Row(c).Gap(12).AlignItems(ui.Center).Padding(8, 12).Children(func() {
		ui.Box(c).Size(36, 36).Radius(t.Radius).Background(color.Alpha(0.1)).
			Center().Children(func() {
			ui.Icon(c, icon).FontSize(18).TextColor(color)
		})
		ui.Column(c).Gap(2).MinWidth(0).Children(func() {
			ui.Text(c, label).FontSize(t.FontSize - 2).TextColor(t.TextMuted).SingleLine()
			ui.Text(c, value).FontSize(14).Bold().SingleLine()
		})
	})
}

// snapshotsCard 是「备份与恢复」页的快照卡片：立即备份入口 + 本地与云端合并列表，
// 每一行可恢复到本机或删除。
func (a *app) snapshotsCard(c *ui.Context) {
	t := c.Theme()
	rows := a.mergedSnapshotRows()
	localOnly := 0
	for _, r := range rows {
		if r.hasLocal && !r.hasRemote {
			localOnly++
		}
	}
	card(c, func() {
		ui.Row(c).Fill().AlignItems(ui.Center).Gap(8).Children(func() {
			ui.Row(c).Grow(1).AlignItems(ui.Center).Gap(8).Children(func() {
				accentBar(c)
				ui.Text(c, "快照").Bold()
				if len(rows) > 0 {
					statusBadge(c, fmt.Sprintf("%d", len(rows)), t.Accent)
				}
			})
			if a.remoteConfigured() && localOnly > 0 {
				ui.Button(c, fmt.Sprintf("上传到云端（%d）", localOnly)).
					Disabled(a.busy || a.remoteLoading || a.remoteTargetChanged()).
					OnClick(a.runUploadAll)
			}
			ui.Button(c, "刷新").Disabled(a.remoteLoading || a.remoteTargetChanged()).OnClick(a.refreshSnapshots)
			ui.PrimaryButton(c, "立即备份").Disabled(a.busy || a.conflictActive()).OnClick(a.runBackup)
		})
		ui.Divider(c)

		switch {
		case !a.remoteConfigured():
			noticePanel(c, "当前为仅本地模式：快照只保存在本机。配置 WebDAV 后可把本地快照上传到云端。", t.TextMuted)
		case a.remoteTargetChanged():
			noticePanel(c, "WebDAV 目标已修改，保存配置后会自动刷新云端列表；当前不显示其他服务器上的快照。", t.TextMuted)
		case a.remoteErr != "":
			noticePanel(c, "云端列表暂时无法获取："+a.remoteErr, t.Danger)
		}
		if len(rows) == 0 {
			noticePanel(c, "还没有快照，点右上角「立即备份」生成第一份。", t.TextMuted)
		} else {
			ui.Column(c).Fill().Gap(2).Children(func() {
				for i, r := range rows {
					if i > 0 {
						ui.Divider(c)
					}
					a.snapshotRowView(c, r)
				}
			})
		}
	})
}

// sourcesPage 是「备份内容」页。
func (a *app) sourcesPage(c *ui.Context) {
	a.pageHeader(c, "备份内容", "选择快照里要包含哪些工具与 IDE 配置")
	a.sourcesCard(c)
}

// remotePage 是「WebDAV 设置」页。
func (a *app) remotePage(c *ui.Context) {
	a.pageHeader(c, "WebDAV 设置", "云端备份可选，本地快照始终保留；上传开关在「设置」页")
	a.formCard(c)
}

// aboutPage 汇总版本、更新与使用流程。
func (a *app) aboutPage(c *ui.Context) {
	t := c.Theme()
	a.pageHeader(c, "关于", "版本与更新")

	// 「关于」页第一张卡：品牌区 + 版本与更新。
	card(c, func() {
		ui.Row(c).AlignItems(ui.Center).Gap(14).Children(func() {
			brandMark(c, 44)
			ui.Column(c).Gap(1).Children(func() {
				ui.Text(c, config.DisplayName).FontSize(t.FontSize + 3).Bold()
				ui.Text(c, "版本与更新").FontSize(t.FontSize - 2).TextColor(t.TextMuted)
			})
		})
		ui.Divider(c)

		// 更新源、版本与项目信息用 MyGo 的 Form：标签自动对齐成系统设置风格。
		ui.Form(c, func() {
			ui.Field(c, "更新源", func() {
				// 包一层 Row：Form 的内容列默认横向拉伸，分段控件跟着拉满会很怪。
				ui.Row(c).Children(func() {
					if ui.Segmented(c, &a.updateSourceIdx, "GitHub", "Gitcode").
						Disabled(a.updateChecking || a.updateDlgOpen).Changed() {
						a.switchUpdateSource()
					}
				})
			})
			ui.Field(c, "版本", func() {
				ui.Column(c).Gap(2).Children(func() {
					// 版本号、更新状态与按钮排在同一行，状态文字占满剩余宽度并右对齐按钮。
					ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(10).Children(func() {
						ui.Text(c, config.AppVersion)
						color := t.TextMuted
						if a.updateAvailable {
							color = t.Accent
						}
						if a.updateErr != "" {
							color = t.Danger
						}
						status := a.updateStatusText()
						if a.updateErr != "" {
							// 错误详情可能很长，这里只放简短结论，完整原因另起一行。
							status = "检查失败"
						}
						ui.Text(c, status).FontSize(t.FontSize - 2).TextColor(color).Grow(1).MinWidth(0).SingleLine()
						ui.Button(c, "检测更新").Disabled(a.updateChecking || a.updateDlgOpen).OnClick(func() {
							a.checkUpdate(true)
						})
						if a.updateAvailable {
							ui.PrimaryButton(c, "下载并安装").Disabled(a.updateDlgOpen || a.busy || a.restoring).OnClick(func() {
								a.askUpdate = true
								a.win.Invalidate()
							})
						}
					})
					if a.latestRelease != nil && a.updateAvailable {
						name := strings.TrimSpace(a.latestRelease.Name)
						if name != "" && name != a.latestRelease.TagName && displayVersion(name) != displayVersion(a.latestRelease.TagName) {
							ui.Text(c, name).FontSize(t.FontSize - 2).TextColor(t.TextMuted)
						}
					}
				})
			})
			ui.Field(c, "构建", func() {
				ui.Text(c, buildLabel()).MinWidth(0).SingleLine()
			})
			ui.Field(c, "技术栈", func() {
				ui.Text(c, techStackLabel()).MinWidth(0).SingleLine()
			})
			ui.Field(c, "开发者", func() {
				ui.Link(c, developerName, developerURL)
			})
			ui.Field(c, "项目地址", func() {
				ui.Link(c, strings.TrimPrefix(projectURL, "https://"), projectURL)
			})
		})
		if a.updateErr != "" {
			noticePanel(c, a.updateErr, t.Danger)
		}

		ui.Divider(c)

		ui.Text(c, "下载后会校验 SHA256；校验通过才关闭并覆盖当前程序，未保存的修改不会保留。").
			FontSize(t.FontSize - 2).TextColor(t.TextMuted)
	})

	card(c, func() {
		ui.Row(c).AlignItems(ui.Center).Gap(8).Children(func() {
			accentBar(c)
			ui.Text(c, "使用流程").Bold()
		})
		ui.Column(c).Fill().Gap(6).Children(func() {
			stepRow(c, 1, "在「备份内容」里勾选要备份的配置，点「立即备份」保存本地快照。")
			stepRow(c, 2, "需要异地备份时，在「WebDAV 设置」里填写网盘地址与账号，再到「设置」里开启云端上传。")
			stepRow(c, 3, "之后可在快照列表把仅本地的快照上传到云端；恢复时在同一页选择一份。")
		})
	})
}

// setUpTray 创建通知栏图标与右键菜单。窗口隐藏到托盘后托盘是唯一入口，
// 左键点击恢复窗口；菜单项的 Click 回调在主线程执行，可直接改界面状态。
func (a *app) setUpTray() {
	icon, err := trayIconPNG()
	if err != nil {
		log.Printf("生成托盘图标失败: %v", err)
		a.toast("通知栏图标不可用：" + err.Error())
		return
	}
	tray, err := mygo.NewTray(mygo.TrayOptions{
		ID:      config.AppName,
		Icon:    icon,
		ToolTip: config.DisplayName,
	})
	if err != nil {
		log.Printf("创建托盘图标失败: %v", err)
		a.toast("通知栏图标不可用：" + err.Error())
		return
	}
	a.tray = tray
	a.trayBackup = &mygo.MenuItem{
		Label: "立即备份", Disabled: a.conflictActive(),
		Click: func(*mygo.MenuItem, *mygo.Window) {
			a.showFromTray()
			a.runBackup()
		},
	}
	a.trayAutoStart = &mygo.MenuItem{
		Label: "开机启动", Type: mygo.MenuItemCheckbox, Checked: a.autoStart,
		Click: func(it *mygo.MenuItem, _ *mygo.Window) { a.setAutoStart(it.Checked) },
	}
	menu := mygo.NewMenu([]*mygo.MenuItem{
		{Label: "仪表盘", Click: func(*mygo.MenuItem, *mygo.Window) {
			a.showFromTray()
			a.router.Push("/overview")
		}},
		a.trayBackup,
		a.trayAutoStart,
		{Label: "设置", Click: func(*mygo.MenuItem, *mygo.Window) {
			a.showFromTray()
			a.router.Push("/settings")
		}},
		mygo.Separator(),
		{Label: "退出程序", Click: func(*mygo.MenuItem, *mygo.Window) { mygo.App.Quit() }},
	})
	tray.SetMenu(menu)
	tray.OnClick(func() { a.showFromTray() })
	mygo.App.OnWillQuit(func(*mygo.QuitEvent) { tray.Destroy() })
}

// showFromTray 从托盘打开主窗口。Show 用 SW_SHOW 激活窗口，但对最小化的
// 窗口不带还原语义，须先 Restore 才能从任务栏缩起状态回到前台。
func (a *app) showFromTray() {
	// 启动完成前收到第二条实例消息时窗口还没创建；等 WhenReady 建好后自会显示。
	if a.win == nil {
		return
	}
	if a.win.IsMinimized() {
		a.win.Restore()
	}
	a.win.Show()
	a.win.Invalidate()
}

// settingsPage 设置页：开机自启、自动备份、云端上传、快照目录与窗口关闭行为。
func (a *app) settingsPage(c *ui.Context) {
	a.pageHeader(c, "设置", "开机自启、自动备份、云端上传、快照目录与窗口关闭行为")
	a.autoStartCard(c)
	a.autoBackupCard(c)
	a.cloudUploadCard(c)
	a.localDirCard(c)
	a.closeCard(c)
}

// settingHead 是设置卡片的行头：着色图标盒 + 标题与其下说明小字，Grow 撑开
// 把右侧控件推到卡片最右。
func settingHead(c *ui.Context, icon *ui.SVG, title, hint string) {
	t := c.Theme()
	ui.Box(c).Size(36, 36).Radius(t.Radius).Background(t.Accent.Alpha(0.1)).
		Center().Children(func() {
		ui.Icon(c, icon).FontSize(18).TextColor(t.Accent)
	})
	ui.Column(c).Gap(2).Grow(1).MinWidth(0).Children(func() {
		ui.Text(c, title).Bold().SingleLine()
		ui.Text(c, hint).FontSize(t.FontSize - 2).TextColor(t.TextMuted).SingleLine()
	})
}

// closeCard 关闭行为卡片：开关名即开关含义（开启 = 最小化到托盘），避免歧义。
// 改动立即落盘，与保留份数下拉的做法一致。
func (a *app) closeCard(c *ui.Context) {
	card(c, func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(10).Children(func() {
			settingHead(c, iconMinimize, "最小化到托盘",
				"开启：点关闭按钮隐藏到通知栏，左键托盘图标重新打开；关闭：点关闭按钮直接退出程序")
			if ui.Switch(c, &a.cfg.CloseToTray).Changed() {
				if a.persistConfig("设置") {
					a.toast("设置已保存。")
				}
			}
		})
	})
}

// autoBackupCard 是自动备份设置，沿用设置页的行式卡片：
// 第一行开关，第二行间隔；关闭自动备份时间隔下拉禁用。
func (a *app) autoBackupCard(c *ui.Context) {
	card(c, func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(10).Children(func() {
			settingHead(c, iconBackup, "自动备份",
				"软件运行期间，到达间隔且当前没有任务时自动备份一次")
			auto := a.cfg.AutoBackup
			if ui.Switch(c, &auto).Changed() {
				a.cfg.AutoBackup = auto
				a.persistAuto()
			}
		})
		ui.Divider(c)
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(10).Children(func() {
			settingHead(c, iconClock, "备份间隔",
				"关闭自动备份时仅保留设置，不会执行备份")
			if ui.Select(c, &a.autoHours, autoHourOptions).Width(160).
				Disabled(!a.cfg.AutoBackup).Changed() {
				a.persistAuto()
			}
		})
	})
}

// cloudUploadCard 是云端上传开关。它是备份行为偏好，放在设置页；
// WebDAV 连接信息仍留在「WebDAV 设置」页。未配置时置灰并给出配置入口，
// 避免开关看似可用却无法生效。
func (a *app) cloudUploadCard(c *ui.Context) {
	t := c.Theme()
	configured := a.remoteConfigured()
	card(c, func() {
		enabled := configured && !a.cfg.Remote.UploadDisabled
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(10).Children(func() {
			settingHead(c, iconCloud, "云端上传",
				"备份时自动上传到 WebDAV；本地快照始终保留")
			// Disabled 态按框架语义不会触发 Changed；这里再用 configured 兜底，
			// 保证未配置 WebDAV 时绝不会改写已保存的开关值。
			if ui.Switch(c, &enabled).Disabled(!configured).Changed() && configured {
				a.cfg.Remote.UploadDisabled = !enabled
				if a.persistConfig("云端上传设置") {
					a.toast("云端上传已" + boolOnOff(enabled) + "。")
				}
			}
		})
		ui.Divider(c)
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(10).Children(func() {
			state := "已开启：备份时自动上传云端。"
			switch {
			case !configured:
				state = "未启用：填写完整的服务器地址、账户和密码后才能开启。"
			case a.cfg.Remote.UploadDisabled:
				state = "已关闭：备份只保存本地，之后可在快照列表里上传到云端。"
			}
			color := t.TextMuted
			if !configured {
				color = t.Warning
			}
			ui.Text(c, state).FontSize(t.FontSize - 2).TextColor(color).Grow(1).MinWidth(0)
			if !configured {
				ui.Button(c, "配置 WebDAV").OnClick(func() { a.router.Push("/remote") })
			}
		})
	})
}

// localDirCard 是本地快照目录设置：默认放数据目录，也可选其他磁盘。
// 目录规则按 Windows 限制校验，避免备份时才发现路径不可写。
func (a *app) localDirCard(c *ui.Context) {
	dir := a.snapshotDir
	if dir == "" {
		dir = "（无法获取数据目录）"
	}
	card(c, func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(10).Children(func() {
			settingHead(c, iconBackup, "本地快照目录",
				"快照默认放在数据目录；可改到空间更大的磁盘")
			if ui.Button(c, "选择目录").Disabled(a.busy).Clicked() {
				a.chooseLocalDir()
			}
			// 常驻显示：已在默认目录时置灰，方便知道可以一键切回默认。
			if ui.Button(c, "恢复默认").Disabled(a.busy || a.cfg.LocalDir == "").Clicked() {
				a.setLocalDir("")
			}
		})
		ui.Divider(c)
		ui.Text(c, dir).MinWidth(0).SingleLine()
		fieldHint(c, "只支持 ASCII 字符与 Windows 合法路径名；切换后只显示新目录里的快照，旧快照不迁移。")
	})
}

// chooseLocalDir 用系统目录选择框挑一个本地快照目录。
func (a *app) chooseLocalDir() {
	if a.busy {
		return
	}
	cur := a.cfg.LocalDir
	if cur == "" {
		cur = a.snapshotDir
	}
	paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
		Parent:            a.win,
		Title:             "选择本地快照目录",
		DefaultPath:       cur,
		Directory:         true,
		CreateDirectories: true,
	})
	if err != nil {
		a.showDialog("选择目录失败", err.Error())
		a.win.Invalidate()
		return
	}
	if len(paths) == 0 {
		return
	}
	a.setLocalDir(paths[0])
}

// refreshSnapshotDir 按给定配置刷新界面展示与操作用的本地快照目录缓存。
func (a *app) refreshSnapshotDir(cfg *config.Config) {
	if dir, err := config.SnapshotsDirFor(cfg.LocalDir); err == nil {
		a.snapshotDir = dir
	}
}

// setLocalDir 校验并保存本地快照目录；空值表示恢复默认目录。
func (a *app) setLocalDir(dir string) {
	dir = strings.TrimSpace(dir)
	if err := config.ValidateLocalDir(dir); err != nil {
		a.showDialog("快照目录不可用", err.Error())
		a.win.Invalidate()
		return
	}
	resolved, err := config.SnapshotsDirFor(dir)
	if err != nil {
		a.showDialog("快照目录不可用", "无法创建或访问该目录："+err.Error())
		a.win.Invalidate()
		return
	}
	a.cfg.LocalDir = dir
	if !a.persistConfig("本地快照目录") {
		return
	}
	a.snapshotDir = resolved
	a.refreshLocal()
	a.toast("本地快照目录已更新。")
}

// autoStartCard 是开机自启卡片：开关走 MyGo 官方的登录自启实现，
// 托盘菜单的「开机启动」与此开关同步。
func (a *app) autoStartCard(c *ui.Context) {
	card(c, func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(10).Children(func() {
			settingHead(c, iconPower, "开机自启",
				"登录 Windows 后自动运行；托盘菜单的「开机启动」与此开关同步")
			on := a.autoStart
			if ui.Switch(c, &on).Changed() {
				a.setAutoStart(on)
			}
		})
	})
}

// setAutoStart 切换开机自启（MyGo 官方实现，写当前用户 Run 键）。
// 失败时回读真实状态，界面开关与托盘菜单的勾选一起回弹。
func (a *app) setAutoStart(on bool) {
	if err := mygo.App.SetOpenAtLogin(on); err != nil {
		on = mygo.App.OpenAtLogin()
		a.showDialog("设置开机自启失败", err.Error())
	} else {
		a.toast("开机自启已" + boolOnOff(on) + "。")
	}
	a.autoStart = on
	if a.trayAutoStart != nil {
		a.trayAutoStart.SetChecked(on)
	}
	a.win.Invalidate()
}

// updateStatusText 是「关于」页更新区的状态文案。
func (a *app) updateStatusText() string {
	switch {
	case a.updateChecking:
		return "正在检查最新版本…"
	case a.updateErr != "":
		return a.updateErr
	case a.updateNoRelease:
		return "仓库还没有发布版本。"
	case a.latestRelease != nil && a.updateAvailable:
		latest, _ := update.ParseVersion(a.latestRelease.TagName)
		current, _ := update.ParseVersion(config.AppVersion)
		if latest.Compare(current) == 0 {
			return fmt.Sprintf("发现 %s 的新构建，发布于 %s。",
				displayVersion(a.latestRelease.TagName), a.latestRelease.CreatedAt.Local().Format("2006/1/2"))
		}
		return fmt.Sprintf("发现新版本 %s，发布于 %s。",
			displayVersion(a.latestRelease.TagName), a.latestRelease.CreatedAt.Local().Format("2006/1/2"))
	case a.updateChecked && a.latestRelease != nil:
		return fmt.Sprintf("已是最新版本 %s。", displayVersion(a.latestRelease.TagName))
	case !a.updateChecked:
		return "尚未检查最新版本。"
	default:
		return "已是最新版本。"
	}
}

// displayVersion 把 v0.2.0 这类 tag 显示成 0.2.0。
func displayVersion(tag string) string {
	if v, ok := update.ParseVersion(tag); ok {
		return v.String()
	}
	return tag
}

// techStackLabel 返回技术栈与运行环境，供「关于」页展示。
func techStackLabel() string {
	mygoVer := "MyGo"
	if info, ok := debug.ReadBuildInfo(); ok {
		for _, dep := range info.Deps {
			if dep.Path == "github.com/egoist/mygo" {
				mygoVer = "MyGo " + strings.TrimPrefix(dep.Version, "v")
				break
			}
		}
	}
	return fmt.Sprintf("Go %s · %s · %s/%s",
		strings.TrimPrefix(runtime.Version(), "go"), mygoVer, runtime.GOOS, runtime.GOARCH)
}

// buildLabel 返回构建信息：短提交号与提交日期；没有 VCS 信息时显示开发版。
func buildLabel() string {
	rev, at := buildInfo()
	var parts []string
	if len(rev) >= 7 {
		parts = append(parts, rev[:7])
	}
	if !at.IsZero() {
		parts = append(parts, at.Local().Format("2006/1/2"))
	}
	if len(parts) == 0 {
		return "开发版"
	}
	return strings.Join(parts, " · ")
}

// buildInfo 读取 Go 构建信息里的提交号与提交时间；无构建信息时退回 exe 修改时间。
func buildInfo() (string, time.Time) {
	var rev string
	var at time.Time
	if info, ok := debug.ReadBuildInfo(); ok {
		for _, s := range info.Settings {
			switch s.Key {
			case "vcs.revision":
				rev = s.Value
			case "vcs.time":
				if t, err := time.Parse(time.RFC3339, s.Value); err == nil {
					at = t
				}
			}
		}
	}
	if at.IsZero() {
		if exe, err := os.Executable(); err == nil {
			if fi, err := os.Stat(exe); err == nil {
				at = fi.ModTime()
			}
		}
	}
	return rev, at
}

// persistAuto 把自动备份设置落盘。
func (a *app) persistAuto() {
	a.cfg.AutoBackupHours = config.ParseAutoBackupHours(a.autoHours)
	if a.persistConfig("自动备份设置") {
		a.toast(fmt.Sprintf("自动备份已%s（间隔 %d 小时），仅软件运行期间生效。",
			boolOnOff(a.cfg.AutoBackup), a.cfg.AutoBackupHours))
	}
}

// snapshotRowView 渲染一行快照，带恢复与删除按钮。
// 不用内部滚动容器：整页只有页面级滚动，嵌套 Scroll 会让高度计算失真。
func (a *app) snapshotRowView(c *ui.Context, r snapshotRow) {
	t := c.Theme()
	ui.Row(c).Key(r.name).Fill().Gap(10).AlignItems(ui.Center).Padding(8, 4).Children(func() {
		// 左侧图标按快照所在位置取色：两端都有用强调色，单侧用弱化色。
		color, icon := t.TextMuted, iconLaptop
		switch {
		case r.hasLocal && r.hasRemote:
			color, icon = t.Accent, iconShield
		case r.hasRemote:
			color, icon = t.Warning, iconCloud
		}
		ui.Box(c).Size(32, 32).Radius(t.Radius).Background(color.Alpha(0.1)).
			Center().Children(func() {
			ui.Icon(c, icon).FontSize(16).TextColor(color)
		})

		ui.Column(c).Grow(1).Gap(2).MinWidth(0).Children(func() {
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Text(c, snapshotTitle(r.name)).SingleLine()
				statusBadge(c, r.location(), color)
			})
			if m := r.meta(); m != "" {
				ui.Text(c, m).FontSize(t.FontSize - 2).TextColor(t.TextMuted).SingleLine()
			}
		})

		if r.hasLocal && !r.hasRemote && a.remoteConfigured() {
			if ui.Button(c, "上传到云端").Disabled(a.busy).Clicked() {
				a.runUploadOne(r.name)
			}
		}
		if ui.Button(c, "恢复").Disabled(a.busy || a.conflictActive()).Clicked() {
			a.beginRestore(r.name, !r.hasLocal)
		}
		dangerButton(c, "删除", a.busy, func() {
			a.deleteTarget = r.name
			a.deleteScope = r.scope()
			a.askDelete = true
		})
	})
}

// snapshotTitle 把快照文件名里的时间戳转成可读时间；解析失败时退回原文件名。
func snapshotTitle(name string) string {
	base := strings.TrimPrefix(name, config.SnapshotPrefix)
	base = strings.TrimSuffix(base, ".enc")
	base = strings.TrimSuffix(base, ".zip")
	if t, err := time.ParseInLocation(config.StampLayout, base, time.Local); err == nil {
		return t.Format("2006/1/2 15:04:05")
	}
	return name
}

// configPath 返回配置文件路径，供确认框展示。数据目录未知时退回文件名。
func (a *app) configPath() string {
	if a.dataDir == "" {
		return "config.json"
	}
	return filepath.Join(a.dataDir, "config.json")
}

// backupAgoLabel 用于侧边栏的备份时间；从未备份时返回完整短句。
func backupAgoLabel(stamp string) string {
	if strings.TrimSpace(stamp) == "" {
		return "还没有备份"
	}
	return agoLabel(stamp)
}

// restoreAgoLabel 用于上次恢复时间；从未恢复时返回"从未恢复"。
func restoreAgoLabel(stamp string) string {
	if strings.TrimSpace(stamp) == "" {
		return "从未恢复"
	}
	return agoLabel(stamp)
}

// agoLabel 把配置里的本地时间转成"几分钟前/几小时前/几天前"。
func agoLabel(stamp string) string {
	stamp = strings.TrimSpace(stamp)
	if stamp == "" {
		return "—"
	}
	t, err := time.ParseInLocation(config.TimeLayout, stamp, time.Local)
	if err != nil {
		return stamp
	}
	d := time.Since(t)
	switch {
	case d < time.Minute:
		return "刚刚"
	case d < time.Hour:
		return fmt.Sprintf("%d 分钟前", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%d 小时前", int(d.Hours()))
	default:
		return fmt.Sprintf("%d 天前", int(d.Hours()/24))
	}
}

// 删除确认框的范围标记：按快照实际存在的一侧或两侧给提示。
const (
	scopeBoth   = "both"   // 本地与云端都有，两侧同名快照一起删
	scopeLocal  = "local"  // 仅本地存在，云端不受影响
	scopeRemote = "remote" // 仅云端存在，本地不受影响
)

// snapshotRow 是合并后快照列表的一行。
type snapshotRow struct {
	name      string
	size      string
	device    string
	hasLocal  bool
	hasRemote bool
}

// meta 返回快照卡片第二行：大小与生成设备，缺项自动省略。
// 大小本身已是不带空格的紧凑格式，这里只负责与设备名之间的分隔。
func (r snapshotRow) meta() string {
	parts := make([]string, 0, 2)
	if r.size != "" {
		parts = append(parts, r.size)
	}
	if r.device != "" {
		parts = append(parts, r.device)
	}
	return strings.Join(parts, " · ")
}

// scope 返回删除确认框用的范围标记。
func (r snapshotRow) scope() string {
	switch {
	case r.hasLocal && r.hasRemote:
		return scopeBoth
	case r.hasLocal:
		return scopeLocal
	default:
		return scopeRemote
	}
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
	remotes := a.remoteRows()
	rows := make([]snapshotRow, 0, len(a.localSnapshots)+len(remotes))
	idx := make(map[string]*snapshotRow, len(remotes))
	for _, s := range remotes {
		rows = append(rows, snapshotRow{
			name:      s.Name,
			size:      s.Size,
			device:    s.Device,
			hasRemote: true,
		})
		idx[s.Name] = &rows[len(rows)-1]
	}
	for _, name := range a.localSnapshots {
		info := a.localInfos[name]
		if r, ok := idx[name]; ok {
			r.hasLocal = true
			// 旧远端快照可能没有设备名旁文件，用本地清单补上。
			if r.device == "" {
				r.device = info.Device
			}
			continue
		}
		rows = append(rows, snapshotRow{name: name, size: info.Size, device: info.Device, hasLocal: true})
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].name > rows[j].name })
	return rows
}

// refreshSnapshots 刷新快照列表：本地即时读取，远端后台拉取。
func (a *app) refreshSnapshots() {
	a.refreshLocal()
	a.fetchRemoteQuiet()
}

// fetchRemoteQuiet 在后台拉取云端列表。失败不弹框，只在快照卡片内联提示，
// 避免启动时因网络或配置问题打断用户。
// 它使用独立的 remoteLoading，不占用全局 busy：慢速网盘下一次列表请求可能要几十秒，
// 若复用 busy，备份/删除结束后所有操作按钮会被“顺手刷新”长期锁死。
func (a *app) fetchRemoteQuiet() {
	if a.remoteLoading {
		a.remoteRefreshPending = true
		return
	}
	// 记录本次请求所属目标：返回时若已切换地址，丢弃旧结果，避免串台。
	key := a.remoteKey
	a.remoteLoading = true
	a.remoteRefreshPending = false
	a.remoteErr = ""
	a.win.Invalidate()
	win := a.win
	go func() {
		res, err := a.svc.ListRemoteSnapshots()
		win.Update(func() {
			a.remoteLoading = false
			if a.remoteKey != key {
				// 期间换了 WebDAV 目标，本次结果属于旧服务器，丢弃。
				a.win.Invalidate()
				if a.remoteRefreshPending {
					a.remoteRefreshPending = false
					a.fetchRemoteQuiet()
				}
				return
			}
			if err != nil {
				a.remoteErr = err.Error()
			} else {
				a.remoteSnapshots = res
			}
			a.win.Invalidate()
			// 上传结束时可能撞上仍在进行的旧请求：等它返回后再拉一次新列表。
			if a.remoteRefreshPending {
				a.remoteRefreshPending = false
				a.fetchRemoteQuiet()
			}
		})
	}()
}

// remoteRows 返回可展示的云端快照：目标已切换时返回空，避免显示上一台服务器的数据。
func (a *app) remoteRows() []appservice.RemoteSnapshot {
	if a.remoteTargetChanged() {
		return nil
	}
	return a.remoteSnapshots
}

// remoteIdentity 返回一份 WebDAV 目标的标识：地址、账号与根目录。
// 密码不参与（同一账号换密码仍指向同一份数据），末尾斜杠差异忽略。
func remoteIdentity(cfg *config.Config) string {
	return strings.TrimRight(cfg.Remote.URL, "/") + "\x00" +
		cfg.Remote.Username + "\x00" + cfg.Remote.RootDir
}

// remoteTargetChanged 判断表单里的 WebDAV 目标是否已与当前云端列表的来源不同。
// 用于切换地址后不再显示上一台服务器（如 Koofr）的备份列表。
func (a *app) remoteTargetChanged() bool {
	return remoteIdentity(a.cfg) != a.remoteKey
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
// 下载阶段也可取消，取消后不再弹确认框。
func (a *app) beginRestore(name string, remote bool) {
	if a.blockConflict() {
		return
	}
	if a.busy || a.updateDlgOpen {
		if a.updateDlgOpen {
			a.toast("更新进行中，暂不能恢复。")
			a.win.Invalidate()
		}
		return
	}
	a.busy = true
	ctx, cancel := context.WithCancel(context.Background())
	a.restoreCancel = cancel
	a.restoreCancelling = false
	win := a.win
	go func() {
		var info *appservice.SnapshotInfo
		var data []byte
		var err error
		if remote {
			// 云端下载可能很慢（慢速网盘 100KB/s 很常见），进度弹框显示下载阶段。
			a.win.Update(func() {
				a.restoring = true
				a.restoreDlgOpen = true
				a.restoreStage = "download"
				a.restoreProg, a.restoreTotal = 0, 0
				a.restoreStart = time.Now()
				a.win.Invalidate()
			})
			info, data, err = a.svc.PeekRemote(ctx, name, func(done, total int64) {
				win.Update(func() {
					a.restoreProg, a.restoreTotal = int(done), int(total)
					a.win.Invalidate()
				})
			})
		} else {
			info, err = a.svc.PeekLocal(name)
		}
		win.Update(func() {
			a.busy = false
			a.restoring = false
			a.restoreDlgOpen = false
			a.restoreCancel = nil
			a.restoreCancelling = false
			if errors.Is(err, context.Canceled) || ctx.Err() != nil {
				a.toast("已取消恢复。")
				a.win.Invalidate()
				return
			}
			if err != nil {
				a.showDialog("读取快照信息失败", err.Error())
				a.win.Invalidate()
				return
			}
			a.restoreInfo = info
			a.pendingData = data
			a.restoreTarget = name
			a.restoreRemote = remote
			// 云端快照已缓存到本地，刷新本地列表让该行立刻显示为「本地+云端」。
			if remote {
				a.refreshLocal()
			}
			a.askRestore = true
			a.win.Invalidate()
		})
	}()
}

// alertsView 渲染确认对话框、操作结果弹窗与轻提示。
func (a *app) alertsView(c *ui.Context) {
	if a.pendingToast != "" {
		c.AddToast(ui.Toast{ID: a.pendingToast, Title: a.pendingToast, Description: a.pendingToastDetail})
		a.pendingToast = ""
		a.pendingToastDetail = ""
	}
	if a.showResult {
		ui.AlertDialog(c, &a.showResult, a.resultTitle, a.resultMsg, "确定")
	}
	if a.askDelete {
		name := a.deleteTarget
		prompt := fmt.Sprintf("本地与云端的同名快照都会删除，且不可撤销：%s", name)
		switch a.deleteScope {
		case scopeLocal:
			prompt = fmt.Sprintf("这份快照只在本地，删除后云端不受影响，且不可撤销：%s", name)
		case scopeRemote:
			prompt = fmt.Sprintf("这份快照只在云端，删除后本地不受影响，且不可撤销：%s", name)
		}
		a.confirmView(c, &a.askDelete, "删除快照", prompt,
			"删除", func() {
				a.deleteTarget = ""
				a.deleteScope = ""
				a.runSnapshotOp(func() (string, error) {
					res, err := a.svc.DeleteSnapshot(name)
					if err != nil {
						return "", err
					}
					msg := fmt.Sprintf("已删除 %s（本地%s，云端%s）", name,
						deleteStatusLabel(res.Local), deleteStatusLabel(res.Remote))
					if len(res.Errors) > 0 {
						msg += "：" + strings.Join(res.Errors, "；")
					}
					return msg, nil
				})
			})
	}
	if a.askRestore {
		a.restoreConfirmView(c)
		// 点背景或 Esc 关闭时也要释放缓存数据，避免下一次恢复误用旧快照。
		if !a.askRestore {
			a.pendingData = nil
		}
	}
	if a.askUpdate {
		title := "更新软件"
		if a.latestRelease != nil {
			title = "更新到 " + displayVersion(a.latestRelease.TagName)
		}
		switch ui.AlertDialog(c, &a.askUpdate, title,
			fmt.Sprintf("将从 %s 下载新版，校验 SHA256 通过后关闭并重启软件。\n\n更新前请保存正在编辑的内容，未保存的修改会丢失。",
				update.SourceName(a.latestSource)),
			"取消", "下载并安装") {
		case 1:
			a.beginUpdateDownload()
		}
	}
	// 取消确认框会盖住进度框；同时渲染两个 Modal 会叠加两层遮罩，只显示确认框。
	if a.backingUp {
		a.backupProgressView(c)
	}
	if a.uploading {
		a.uploadProgressView(c)
	}
	if a.restoring && !a.askCancelRestore {
		a.restoreProgressView(c)
	}
	if a.askCancelRestore {
		a.cancelRestoreView(c)
	}
	if a.updateDlgOpen {
		a.updateProgressView(c)
	}
	if a.askClearConfig {
		a.confirmView(c, &a.askClearConfig, "清除配置",
			fmt.Sprintf("将删除本机的 WebDAV 配置文件（%s），快照不受影响。", a.configPath()),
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
				a.refreshSnapshotDir(cfg)
				a.remoteSnapshots = nil
				a.remoteErr = ""
				a.remoteKey = remoteIdentity(cfg)
				a.toast("配置已清除。")
				a.router.Push("/overview")
				a.win.Invalidate()
			})
	}
}

// autoBackupLoop 每分钟检查一次是否到达自动备份时间。到点且空闲则执行备份。
func (a *app) autoBackupLoop() {
	for {
		time.Sleep(autoBackupCheckInterval)
		cfg, err := config.LoadOrCreate()
		if err != nil || !cfg.AutoBackup || a.busy {
			continue
		}
		interval := time.Duration(config.NormalizeAutoBackupHours(cfg.AutoBackupHours)) * time.Hour
		if lastBackupAge(cfg.LastBackup) < interval {
			continue
		}
		msg, warnings, err := a.doBackup(context.Background())
		a.win.Update(func() {
			// 双装冲突由服务层拦截，静默跳过并同步界面；卸载其一后下一轮自动恢复。
			if err != nil {
				if errors.Is(err, toolmode.ErrConflict) {
					a.syncModeAfterConflict(err)
					return
				}
				a.showDialog("自动备份失败", err.Error())
			} else {
				a.toastWarn("自动备份完成："+msg, warnings)
			}
			a.afterBackupReload()
			a.refreshRemoteAuto()
		})
	}
}

// lastBackupAge 解析 LastBackup（本地时间格式）并返回距今时长；解析失败返回极大值（视为到期）。
func lastBackupAge(s string) time.Duration {
	if t, err := time.ParseInLocation(config.TimeLayout, s, time.Local); err == nil {
		return time.Since(t)
	}
	return time.Duration(1 << 62)
}

// doBackup 执行一次备份并返回摘要与警告。供手动上传与自动备份共用。
func (a *app) doBackup(ctx context.Context) (string, []string, error) {
	res, err := a.svc.BackupContext(ctx, nil, nil, nil)
	if err != nil {
		return "", nil, err
	}
	if res.Skipped {
		msg, warn := skipOutcome(res)
		return msg, warn, nil
	}
	msg := fmt.Sprintf("%s（%d 个文件，%s）", res.Filename, res.Files, res.Size)
	outcome, uploadWarn := uploadOutcome(res)
	return msg + "，" + outcome, uploadWarn, nil
}

// uploadOutcome 归纳一次备份在上传侧的结局：已上传云端 / 上传失败但本地已保存 / 仅保存本地。
// 返回的 warnings 需要随提示展示（如上传失败原因）。
func uploadOutcome(res *appservice.BackupResult) (outcome string, warnings []string) {
	switch {
	case res.Uploaded:
		return "已上传云端", nil
	case res.UploadErr != "":
		return "已保存本地，上传云端失败", []string{res.UploadErr}
	default:
		return "仅保存本地", nil
	}
}

// skipOutcome 归纳「内容与上次一致、跳过写入」时的提示与警告。
func skipOutcome(res *appservice.BackupResult) (string, []string) {
	switch {
	case res.Uploaded:
		return "内容与上次一致，已上传到云端", nil
	case res.UploadErr != "":
		return "内容与上次一致，本地快照已存在，上传到云端失败", []string{res.UploadErr}
	default:
		return "内容与上次一致，已跳过", nil
	}
}

// runSnapshotOp 在后台执行会改动快照列表的操作（备份/删除），结束后同时刷新
// 本地与云端列表，省去用户再手动点一次「刷新列表」。
func (a *app) runSnapshotOp(op func() (string, error)) {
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
				a.toast(msg)
			}
			a.afterBackupReload()
			a.refreshRemoteAuto()
		})
	}()
}

// pruneRemoteToKeep 在后台按当前保留份数清理云端，完成后刷新列表。
// 调小份数后云端也要跟着收缩，否则合并列表仍会多出仅云端的旧快照。
func (a *app) pruneRemoteToKeep() {
	if a.remotePruning || a.busy || !a.remoteConfigured() {
		return
	}
	cfg := *a.cfg
	if a.password != "" {
		cfg.Remote.Password = a.password
	}
	a.remotePruning = true
	win := a.win
	go func() {
		removed, err := a.svc.PruneRemoteToKeep(&cfg)
		win.Update(func() {
			a.remotePruning = false
			if err != nil {
				// 清理失败不打扰用户，下次备份仍会按份数处理。
				a.win.Invalidate()
				return
			}
			if removed > 0 {
				a.toast(fmt.Sprintf("已清理 %d 份云端旧快照", removed))
			}
			a.refreshRemoteAuto()
		})
	}()
}

// refreshRemoteAuto 在 WebDAV 配置完整时后台刷新一次云端列表。
// 失败静默，只在快照卡片内联提示；不占用全局 busy。
func (a *app) refreshRemoteAuto() {
	cfg := *a.cfg
	if a.password != "" {
		cfg.Remote.Password = a.password
	}
	if appservice.ValidateRemote(&cfg) != nil {
		return
	}
	a.fetchRemoteQuiet()
}

// runRestore 在后台执行恢复，进度弹框显示条目进度。
// onProgress 的回调发生在恢复 goroutine，经 win.Update 回传主线程。
// 弹框可随时关闭；取消按钮通过 ctx 在下一个条目开始前停止任务。
func (a *app) runRestore(op func(ctx context.Context, onProgress func(done, total int)) (string, error)) {
	if a.busy {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	a.restoreCancel = cancel
	a.restoreCancelling = false
	a.busy = true
	a.restoring = true
	a.restoreDlgOpen = true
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
		defer cancel()
		msg, err := op(ctx, onProgress)
		win.Update(func() {
			a.busy = false
			a.restoring = false
			a.restoreDlgOpen = false
			a.restoreCancel = nil
			a.restoreCancelling = false
			switch {
			case errors.Is(err, restore.ErrCancelled):
				a.showDialog("恢复已取消", msg+"\n\n已写入的文件不会回滚，当前配置可能不完整，建议重新执行一次完整恢复。")
			case err != nil:
				a.syncModeAfterConflict(err)
				a.showDialog("恢复失败", err.Error()+"\n\n可稍后重新执行一次完整恢复。")
			default:
				a.showDialog("恢复完成", msg)
			}
			a.afterBackupReload()
		})
	}()
}

// cancelRestore 请求取消当前恢复。任务在下一个条目开始前停止，已写入的文件保留。
func (a *app) cancelRestore() {
	if a.restoreCancel == nil || a.restoreCancelling {
		return
	}
	a.restoreCancelling = true
	a.restoreCancel()
	a.win.Invalidate()
}

// backupStatusText 是备份进度弹框里的状态行。
func (a *app) backupStatusText() string {
	if a.backupCancelling {
		return "已请求取消…"
	}
	if a.backupStage != "upload" {
		return "正在收集配置并打包…"
	}
	if a.backupTotal > 0 {
		return fmt.Sprintf("正在上传快照 %s / %s（%d%%）",
			formatBytes(a.backupProg), formatBytes(a.backupTotal), a.backupProg*100/a.backupTotal)
	}
	if a.backupProg > 0 {
		return "正在上传快照，已发送 " + formatBytes(a.backupProg)
	}
	return "正在连接网盘，准备上传…"
}

// backupShortStatus 是侧边栏里的备份状态，关掉弹框后仍能看到进度。
func (a *app) backupShortStatus() string {
	if a.backupCancelling {
		return "正在取消备份…"
	}
	if a.backupStage != "upload" {
		return "正在打包快照…"
	}
	if a.backupTotal > 0 {
		return fmt.Sprintf("上传中 %d%%", a.backupProg*100/a.backupTotal)
	}
	return "正在上传快照…"
}

// backupProgressView 渲染备份进度弹框：阶段 + 上传百分比 + 已用时间。
// 关闭图标只收起弹窗，备份继续；取消按钮才真正停止上传。
func (a *app) backupProgressView(c *ui.Context) {
	t := c.Theme()
	compactModal(c, &a.backupDlgOpen, func() {
		ui.Column(c).MinWidth(400).Gap(10).Children(func() {
			ui.Row(c).Fill().AlignItems(ui.Center).Children(func() {
				ui.Text(c, "正在备份").Bold().FontSize(15).Grow(1)
				closeButton(c, "关闭进度窗口", "关闭窗口，备份会在后台继续", func() {
					a.backupDlgOpen = false
				})
			})
			var value float64 = -1
			if a.backupTotal > 0 {
				value = float64(a.backupProg) / float64(a.backupTotal)
				if value > 1 {
					value = 1
				}
			}
			ui.Progress(c, value)
			ui.Text(c, a.backupStatusText()).FontSize(t.FontSize - 2).TextColor(t.TextMuted)
			ui.Text(c, fmt.Sprintf("已用时 %.0f 秒", time.Since(a.backupStart).Seconds())).
				FontSize(t.FontSize - 2).TextColor(t.TextMuted)
			ui.Row(c).Fill().AlignItems(ui.Center).Gap(8).Padding(6, 0, 0, 0).Children(func() {
				ui.Text(c, "取消会中止上传；本地快照可能已经生成，不影响已备份到云端的旧快照。").
					FontSize(t.FontSize - 2).TextColor(t.TextMuted).Grow(1)
				label := "取消备份"
				if a.backupCancelling {
					label = "正在取消…"
				}
				ui.Button(c, label).Disabled(a.backupCancelling || a.backupCancel == nil).
					OnClick(func() {
						a.backupCancelling = true
						a.backupCancel()
						a.win.Invalidate()
					})
			})
		})
	})
}

// runUploadAll 把云端缺失的本地快照全部上传。
func (a *app) runUploadAll() {
	// 先按当前保留份数清理本地：列表里可能还留着调小份数前的超额快照，
	// 若一起上传，云端清理后仍会剩「仅本地」条目，按钮就永远不会消失。
	a.svc.PruneLocalToKeep()
	a.refreshLocal()
	var names []string
	for _, r := range a.mergedSnapshotRows() {
		if r.hasLocal && !r.hasRemote {
			names = append(names, r.name)
		}
	}
	a.runUpload(names)
}

// runUploadOne 把单份本地快照上传到云端。
func (a *app) runUploadOne(name string) {
	a.runUpload([]string{name})
}

// runUpload 在后台把指定本地快照上传到云端，进度弹框按文件数显示。
func (a *app) runUpload(names []string) {
	if a.busy || len(names) == 0 {
		return
	}
	if !a.remoteConfigured() {
		a.showDialog("无法上传", "请先在「WebDAV 设置」里填写完整的服务器地址、账户和密码。")
		a.win.Invalidate()
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	a.busy = true
	a.uploading = true
	a.uploadDlgOpen = true
	a.uploadDone, a.uploadTotal = 0, len(names)
	a.uploadName = ""
	a.uploadStart = time.Now()
	a.uploadCancel = cancel
	a.uploadCancelling = false
	cfg := *a.cfg
	if a.password != "" {
		cfg.Remote.Password = a.password
	}
	win := a.win
	go func() {
		defer cancel()
		res, err := a.svc.UploadSnapshots(ctx, &cfg, names, func(done, total int, name string) {
			win.Update(func() {
				a.uploadDone, a.uploadTotal, a.uploadName = done, total, name
				// 每个文件开始时字节进度归零；结束时进度条也已按文件数推进。
				a.uploadBytesDone, a.uploadBytesTotal = 0, 0
				a.win.Invalidate()
			})
		}, func(done, total int64) {
			win.Update(func() {
				a.uploadBytesDone, a.uploadBytesTotal = done, total
				a.win.Invalidate()
			})
		})
		win.Update(func() {
			a.busy = false
			a.uploading = false
			a.uploadDlgOpen = false
			a.uploadCancel = nil
			a.uploadCancelling = false
			switch {
			case errors.Is(err, context.Canceled):
				a.toast("已取消上传。")
			case err != nil:
				a.showDialog("上传失败", err.Error())
			default:
				msg := fmt.Sprintf("上传完成：成功 %d 份", res.Uploaded)
				if res.Failed > 0 {
					msg += fmt.Sprintf("，失败 %d 份", res.Failed)
				}
				a.toastWarn(msg, res.Errors)
			}
			a.afterBackupReload()
			a.refreshRemoteAuto()
		})
	}()
}

// uploadProgressValue 返回上传进度：已完成的文件数加上当前文件的字节比例。
func (a *app) uploadProgressValue() float64 {
	if a.uploadTotal <= 0 {
		return -1
	}
	within := 0.0
	if a.uploadBytesTotal > 0 {
		within = float64(a.uploadBytesDone) / float64(a.uploadBytesTotal)
	}
	value := (float64(a.uploadDone) + within) / float64(a.uploadTotal)
	if value > 1 {
		return 1
	}
	return value
}

// uploadShortStatus 是侧边栏里的上传状态，关掉弹框后仍能看到进度。
func (a *app) uploadShortStatus() string {
	if a.uploadCancelling {
		return "正在取消上传…"
	}
	if a.uploadTotal > 0 {
		status := fmt.Sprintf("上传中 %d/%d", a.uploadDone, a.uploadTotal)
		if v := a.uploadProgressValue(); v >= 0 {
			status += fmt.Sprintf("（%d%%）", int(v*100))
		}
		return status
	}
	return "正在上传到云端…"
}

// uploadStatusText 是上传进度弹框里的状态行。
func (a *app) uploadStatusText() string {
	if a.uploadCancelling {
		return "已请求取消…"
	}
	if a.uploadName != "" {
		n := a.uploadDone + 1
		if n > a.uploadTotal {
			n = a.uploadTotal
		}
		text := fmt.Sprintf("正在上传 %d / %d：%s", n, a.uploadTotal, a.uploadName)
		if v := a.uploadProgressValue(); v >= 0 {
			text += fmt.Sprintf("（%d%%）", int(v*100))
		}
		return text
	}
	return "正在连接网盘，准备上传…"
}

// uploadProgressView 渲染上传进度弹框。取消后已上传的文件保留。
func (a *app) uploadProgressView(c *ui.Context) {
	t := c.Theme()
	compactModal(c, &a.uploadDlgOpen, func() {
		ui.Column(c).MinWidth(400).Gap(10).Children(func() {
			ui.Row(c).Fill().AlignItems(ui.Center).Children(func() {
				ui.Text(c, "正在上传到云端").Bold().FontSize(15).Grow(1)
				closeButton(c, "关闭进度窗口", "关闭窗口，上传会在后台继续", func() {
					a.uploadDlgOpen = false
				})
			})
			ui.Progress(c, a.uploadProgressValue())
			ui.Text(c, a.uploadStatusText()).FontSize(t.FontSize - 2).TextColor(t.TextMuted).SingleLine()
			ui.Text(c, fmt.Sprintf("已用时 %.0f 秒", time.Since(a.uploadStart).Seconds())).
				FontSize(t.FontSize - 2).TextColor(t.TextMuted)
			ui.Row(c).Fill().AlignItems(ui.Center).Gap(8).Padding(6, 0, 0, 0).Children(func() {
				ui.Text(c, "取消只停止后续文件，已上传的快照会保留。").
					FontSize(t.FontSize - 2).TextColor(t.TextMuted).Grow(1)
				label := "取消上传"
				if a.uploadCancelling {
					label = "正在取消…"
				}
				ui.Button(c, label).Disabled(a.uploadCancelling || a.uploadCancel == nil).
					OnClick(func() {
						a.uploadCancelling = true
						a.uploadCancel()
						a.win.Invalidate()
					})
			})
		})
	})
}

// restoreStatusText 是进度弹框里的状态行。
func (a *app) restoreStatusText() string {
	if a.restoreCancelling {
		return "已请求取消…"
	}
	switch {
	case a.restoreStage == "download":
		if a.restoreTotal > 0 {
			return fmt.Sprintf("正在下载快照 %s / %s（%d%%）",
				formatBytes(int64(a.restoreProg)), formatBytes(int64(a.restoreTotal)),
				a.restoreProg*100/a.restoreTotal)
		}
		if a.restoreProg > 0 {
			return "正在下载快照，已收到 " + formatBytes(int64(a.restoreProg))
		}
		return "正在连接云端，等待快照开始传输…"
	case a.restoreTotal > 0:
		return fmt.Sprintf("正在写回快照 %d / %d", a.restoreProg, a.restoreTotal)
	default:
		return "正在读取快照…"
	}
}

// restoreShortStatus 是侧边栏里的恢复状态，关掉弹窗后仍能看到进度。
func (a *app) restoreShortStatus() string {
	if a.restoreCancelling {
		return "正在取消恢复…"
	}
	switch {
	case a.restoreStage == "download":
		if a.restoreTotal > 0 {
			return fmt.Sprintf("下载中 %d%%", a.restoreProg*100/a.restoreTotal)
		}
		return "正在下载快照…"
	case a.restoreTotal > 0:
		return fmt.Sprintf("恢复中 %d/%d", a.restoreProg, a.restoreTotal)
	default:
		return "正在读取快照…"
	}
}

// restoreProgressView 渲染恢复进度弹框：进度条 + 已用时间。
// 关闭图标只收起弹窗，恢复继续；取消按钮才真正停止任务。
func (a *app) restoreProgressView(c *ui.Context) {
	t := c.Theme()
	compactModal(c, &a.restoreDlgOpen, func() {
		ui.Column(c).MinWidth(400).Gap(10).Children(func() {
			ui.Row(c).Fill().AlignItems(ui.Center).Children(func() {
				ui.Text(c, "正在恢复").Bold().FontSize(15).Grow(1)
				closeButton(c, "关闭进度窗口", "关闭窗口，恢复会在后台继续", func() {
					a.restoreDlgOpen = false
				})
			})
			// 下载阶段按已收字节填充，写回阶段按条目比例填充；未知总量时显示流动条。
			var value float64 = -1
			if a.restoreTotal > 0 {
				value = float64(a.restoreProg) / float64(a.restoreTotal)
				if value > 1 {
					value = 1
				}
			}
			ui.Progress(c, value)
			ui.Text(c, a.restoreStatusText()).FontSize(t.FontSize - 2).TextColor(t.TextMuted)
			elapsed := time.Since(a.restoreStart)
			ui.Text(c, fmt.Sprintf("已用时 %.0f 秒", elapsed.Seconds())).
				FontSize(t.FontSize - 2).TextColor(t.TextMuted)
			switch {
			case a.restoreCancelling:
				ui.Text(c, "将在当前条目写完后停止；已写入的文件不会回滚，配置可能不完整。").
					FontSize(t.FontSize - 2).TextColor(t.Danger)
			case a.restoreStage == "write" && elapsed > restoreTimeout:
				ui.Text(c, fmt.Sprintf("已超过 %.0f 秒仍未完成，磁盘可能异常；恢复仍在继续，可以关闭窗口或取消。",
					restoreTimeout.Seconds())).FontSize(t.FontSize - 2).TextColor(t.Danger)
			}
			ui.Row(c).Fill().AlignItems(ui.Center).Gap(8).Padding(6, 0, 0, 0).Children(func() {
				hint := "强制取消可能让配置处于不完整状态，请谨慎操作"
				if a.restoreStage == "download" {
					hint = "当前尚未写入文件，取消是安全的"
				}
				ui.Text(c, hint).FontSize(t.FontSize - 2).TextColor(t.TextMuted).Grow(1)
				label := "取消恢复"
				if a.restoreCancelling {
					label = "正在取消…"
				}
				ui.Button(c, label).Disabled(a.restoreCancelling || a.restoreCancel == nil).
					OnClick(func() {
						a.askCancelRestore = true
						a.win.Invalidate()
					})
			})
		})
	})
}

// compactModal 用主题样式显示弹框，但内边距比 ui.Modal 默认（t.Space(5)）
// 更紧凑，标题与右上角关闭按钮更贴近面板边缘。所有自定义弹框统一使用它。
func compactModal(c *ui.Context, open *bool, fn func()) ui.Element {
	t := c.Theme()
	return ui.DialogBase(c, open, func(back, panel ui.Element) {
		back.Background(ui.RGBA(0, 0, 0, 0.4))
		panel.Padding(14, 16).Gap(t.Space(3)).Radius(t.Space(2.5)).
			Background(t.Background).MaxWidth(560).MaxHeight(600).
			Shadow(0, 10, 30, 0, ui.RGBA(0, 0, 0, 0.3))
		fn()
	})
}

// closeButton 是弹框右上角的图标关闭按钮。
func closeButton(c *ui.Context, label, tooltip string, fn func()) {
	t := c.Theme()
	b := ui.ButtonBase(c).Label(label).Padding(4).Radius(t.Radius)
	b.Tooltip(tooltip)
	bg := ui.RGBA(0, 0, 0, 0)
	switch {
	case b.Pressed():
		bg = t.SurfacePressed
	case b.Hovered():
		bg = t.SurfaceHover
	}
	b.Background(bg).Children(func() {
		ui.Icon(c, iconClose).FontSize(16).TextColor(t.TextMuted)
	})
	b.OnClick(fn)
}

// updateSourceIndex 返回来源在分段控件里的索引，未知值退回 GitHub（0）。
func updateSourceIndex(s update.Source) int {
	for i, v := range update.Sources() {
		if v == s {
			return i
		}
	}
	return 0
}

// currentUpdateSource 返回当前选中的更新源。
func (a *app) currentUpdateSource() update.Source {
	sources := update.Sources()
	if a.updateSourceIdx < 0 || a.updateSourceIdx >= len(sources) {
		return update.SourceGitHub
	}
	return sources[a.updateSourceIdx]
}

// switchUpdateSource 切换更新源并持久化，清空旧来源的结果后按新来源重新检查。
func (a *app) switchUpdateSource() {
	src := a.currentUpdateSource()
	a.cfg.UpdateSource = string(src)
	if !a.persistConfig("更新源") {
		return
	}
	a.updateChecked = false
	a.updateNoRelease = false
	a.updateErr = ""
	a.latestRelease = nil
	a.latestSource = src
	a.updateAvailable = false
	a.updateCooldownUntil = time.Time{}
	a.checkUpdate(false)
	a.toast("已切换到 " + update.SourceName(src) + " 更新源。")
}

// checkUpdate 查询当前更新源的最新发行版。manual 为 true 时把失败结果也弹框告知。
// 手动点击受冷却闸约束，冷却期内只提示、不发请求。
// 网络请求在后台 goroutine，结果经 win.Update 回主线程。
func (a *app) checkUpdate(manual bool) {
	if a.updateChecking || a.win == nil {
		return
	}
	if manual {
		if wait := time.Until(a.updateCooldownUntil); wait > 0 {
			a.toast(fmt.Sprintf("检查更新过于频繁，请 %d 秒后再试。", int(math.Ceil(wait.Seconds()))))
			a.win.Invalidate()
			return
		}
		a.updateCooldownUntil = time.Now().Add(updateCheckCooldown)
	}
	src := a.currentUpdateSource()
	a.updateChecking = true
	a.updateErr = ""
	a.win.Invalidate()
	win := a.win
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), updateCheckTimeout)
		defer cancel()
		rel, err := update.LatestFromSource(ctx, src)
		win.Update(func() {
			a.updateChecking = false
			a.updateChecked = true
			a.latestRelease = nil
			a.latestSource = src
			a.updateAvailable = false
			a.updateNoRelease = false
			switch {
			case errors.Is(err, update.ErrNoRelease):
				a.updateNoRelease = true
				if manual {
					a.toast("仓库还没有发布版本。")
				}
			case err != nil:
				// 失败信息已在「关于」页内联显示，不再额外弹框打扰。
				a.updateErr = "检查更新失败（" + update.SourceName(src) + "）：" + err.Error()
			default:
				a.latestRelease = rel
				a.updateAvailable = update.IsNewer(rel, config.AppVersion)
			}
			a.win.Invalidate()
		})
	}()
}

// beginUpdateDownload 下载发行版 exe 到系统临时目录，并校验 SHA256。
// 校验通过后关闭当前程序，由更新辅助进程覆盖 exe 并重启。
func (a *app) beginUpdateDownload() {
	rel := a.latestRelease
	if rel == nil || !a.updateAvailable || a.win == nil {
		return
	}
	if a.busy || a.restoring {
		a.toast("当前有任务在进行，请稍后再更新。")
		a.win.Invalidate()
		return
	}
	exeAsset, err := rel.WindowsAsset()
	if err != nil {
		a.showDialog("无法更新", err.Error())
		a.win.Invalidate()
		return
	}
	if _, ok := exeAsset.SHA256(); !ok {
		if _, err := rel.ChecksumAsset(exeAsset.Name); err != nil {
			a.showDialog("无法更新", err.Error()+"。请发布者附带 ai-backpack.exe.sha256 后再试。")
			a.win.Invalidate()
			return
		}
	}

	// 系统临时目录：下载和校验都完成后才动当前 exe。
	dir, err := os.MkdirTemp("", config.AppName+"-update-")
	if err != nil {
		a.showDialog("更新失败", "创建临时目录失败："+err.Error())
		a.win.Invalidate()
		return
	}
	dest := filepath.Join(dir, filepath.Base(exeAsset.Name))

	ctx, cancel := context.WithCancel(context.Background())
	a.updateCancel = cancel
	a.updateCancelling = false
	a.busy = true
	a.updateDlgOpen = true
	a.updatePhase = "download"
	a.updateProg, a.updateTotal = 0, 0
	// 只有 GitHub 的 release 附件才生成多个候选；GitCode 保持单地址直连。
	mirrors := update.DownloadURLs(exeAsset.URL, a.latestSource)
	win := a.win
	go func() {
		// 优先使用发行版附件的 digest；旧发行版没有 digest 时再取 .sha256 文件。
		want, err := rel.Checksum(ctx, exeAsset)
		if err == nil {
			err = update.DownloadWithMirrors(ctx, mirrors, dest, func(done, total int64) {
				win.Update(func() {
					a.updateProg, a.updateTotal = done, total
					a.win.Invalidate()
				})
			})
		}
		if err == nil {
			win.Update(func() {
				a.updatePhase = "verify"
				a.win.Invalidate()
			})
			err = update.VerifySHA256(dest, want)
		}
		if err != nil {
			win.Update(func() {
				a.busy = false
				a.updateDlgOpen = false
				a.updatePhase = ""
				a.updateCancel = nil
				a.updateCancelling = false
				_ = os.RemoveAll(dir)
				if errors.Is(err, context.Canceled) {
					a.toast("已取消更新。")
				} else {
					a.showDialog("更新失败", err.Error())
				}
				a.win.Invalidate()
			})
			return
		}
		win.Update(func() {
			a.updatePhase = "apply"
			a.win.Invalidate()
		})
		time.Sleep(600 * time.Millisecond)
		win.Update(func() {
			a.applyDownloadedUpdate(dest)
		})
	}()
}

// applyDownloadedUpdate 启动更新辅助进程并退出当前程序。
func (a *app) applyDownloadedUpdate(newExe string) {
	exe, err := os.Executable()
	if err != nil {
		a.busy = false
		a.updateDlgOpen = false
		a.updatePhase = ""
		a.showDialog("安装更新失败", "获取当前程序路径失败："+err.Error()+"\n新版已下载到："+newExe)
		a.win.Invalidate()
		return
	}
	if err := update.LaunchApply(newExe, exe); err != nil {
		a.busy = false
		a.updateDlgOpen = false
		a.updatePhase = ""
		a.showDialog("安装更新失败", err.Error()+"\n新版已下载到："+newExe)
		a.win.Invalidate()
		return
	}
	// 辅助进程随后会覆盖 exe 并重启；当前进程退出后它才能替换文件。
	mygo.App.Quit()
}

// cancelUpdate 请求取消更新下载。已下载的部分会随临时目录一起删除。
func (a *app) cancelUpdate() {
	if a.updateCancel == nil || a.updateCancelling {
		return
	}
	a.updateCancelling = true
	a.updateCancel()
	a.win.Invalidate()
}

// restoreConfirmView 是恢复确认框：展示快照来源信息与实际恢复规则。
// 规则必须与 restore.applyEntry / ccswitch.Import 的真实行为一致，
// 不能笼统写成“覆盖 skills”，否则用户会误以为其他同名文件也会被改写。
func (a *app) restoreConfirmView(c *ui.Context) {
	t := c.Theme()
	name, fromRemote, info := a.restoreTarget, a.restoreRemote, a.restoreInfo
	source := "本地"
	if fromRemote {
		source = "云端"
	}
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

	compactModal(c, &a.askRestore, func() {
		ui.Column(c).Width(460).Gap(8).Children(func() {
			ui.Text(c, "从"+source+"恢复").Bold().FontSize(15)
			ui.Text(c, fmt.Sprintf("上传设备：%s　备份时间：%s", device, created)).
				FontSize(t.FontSize - 2).TextColor(t.TextMuted)
			ui.Text(c, fmt.Sprintf("包含内容：%s（%d 个文件）", scope, files)).
				FontSize(t.FontSize - 2).TextColor(t.TextMuted)
			switch {
			case info != nil && info.LocalCached:
				ui.Text(c, "本地已存有该快照，本次直接使用本地副本，不会再从云端下载。").
					FontSize(t.FontSize - 2).TextColor(t.Accent)
			case info != nil && info.LocalSaveErr != "":
				ui.Text(c, "已下载，但保存本地副本失败："+info.LocalSaveErr).
					FontSize(t.FontSize - 2).TextColor(t.Danger)
			case fromRemote:
				ui.Text(c, "下载完成，已在本地保存一份副本。").
					FontSize(t.FontSize - 2).TextColor(t.Accent)
			}
			ui.Divider(c)
			ui.Text(c, "恢复规则").Bold()
			ui.Form(c, func() {
				for _, rule := range a.mode.RestoreRules() {
					// Magpie 模式下，快照里没有 CC Switch 数据时不展示跳过说明，
					// 避免纯 Magpie 快照的恢复弹框出现无关的 CC Switch 文字。
					if rule.Subject == toolmode.CCSwitchRuleSubject && info != nil && !info.HasCCSwitch {
						continue
					}
					restoreRule(c, rule.Subject, rule.Detail)
				}
			})
			ui.Row(c).Gap(8).Justify(ui.End).Padding(4, 0, 0, 0).Children(func() {
				if ui.Button(c, "取消").Clicked() {
					a.askRestore = false
					a.pendingData = nil
				}
				if ui.PrimaryButton(c, "确认恢复").Clicked() {
					a.askRestore = false
					// 立即捕获快照数据：pendingData 收尾时会被清空，异步闭包不能引用。
					data := a.pendingData
					a.startRestoreConfirmed(name, fromRemote, data)
				}
			})
		})
	})
}

// restoreRule 是恢复确认框里的一条规则：标签是对象，控件位置放实际行为。
func restoreRule(c *ui.Context, subject, detail string) {
	t := c.Theme()
	ui.Field(c, subject, func() {
		ui.Text(c, detail).FontSize(t.FontSize - 2).TextColor(t.TextMuted)
	})
}

// startRestoreConfirmed 按确认框的选择执行恢复，并在完成后展示结果。
func (a *app) startRestoreConfirmed(name string, fromRemote bool, data []byte) {
	a.runRestore(func(ctx context.Context, onProgress func(int, int)) (string, error) {
		var res *appservice.RestoreResult
		var err error
		if fromRemote && data != nil {
			res, err = a.svc.RestoreFromData(ctx, data, onProgress)
		} else {
			res, err = a.svc.RestoreLocal(ctx, name, onProgress)
		}
		if res == nil {
			return "", err
		}
		msg := fmt.Sprintf("新增 %d 个，覆盖 %d 个（技能），跳过 %d 个，失败 %d 个",
			res.Written, res.Overwritten, res.Skipped, res.Failed)
		if res.MergedItems > 0 {
			msg += fmt.Sprintf("；合并 MCP %d 个（%d 个文件）", res.MergedItems, res.MergedFiles)
		}
		if res.SkillsBackup != "" {
			msg += "；skills 已先备份到 " + res.SkillsBackup
		}
		if res.RestoreHint != "" {
			msg += "。" + res.RestoreHint
		}
		if errors.Is(err, restore.ErrCancelled) {
			return msg, err
		}
		if err != nil {
			return "", err
		}
		return "恢复完成：" + msg, nil
	})
}

// updateProgressValue 返回进度条的值：下载阶段按已下载比例，其余阶段为不确定态 -1。
func (a *app) updateProgressValue() float64 {
	if a.updatePhase != "download" || a.updateTotal <= 0 {
		return -1
	}
	value := float64(a.updateProg) / float64(a.updateTotal)
	if value > 1 {
		return 1
	}
	return value
}

// updateProgressText 是更新进度弹框里的状态行。
func (a *app) updateProgressText() string {
	if a.updateCancelling {
		return "正在取消更新…"
	}
	switch a.updatePhase {
	case "download":
		if a.updateTotal > 0 {
			return fmt.Sprintf("正在下载 %s / %s", formatBytes(a.updateProg), formatBytes(a.updateTotal))
		}
		return "正在下载新版安装包…"
	case "verify":
		return "正在校验 SHA256…"
	case "apply":
		return "校验通过，正在关闭并安装…"
	default:
		return "准备更新…"
	}
}

// updateProgressView 渲染更新进度弹框。
func (a *app) updateProgressView(c *ui.Context) {
	t := c.Theme()
	title := "更新软件"
	if a.latestRelease != nil {
		title = "更新到 " + displayVersion(a.latestRelease.TagName)
	}
	compactModal(c, &a.updateDlgOpen, func() {
		ui.Column(c).MinWidth(420).Gap(10).Children(func() {
			ui.Text(c, title).Bold().FontSize(15)
			ui.Progress(c, a.updateProgressValue())
			ui.Text(c, a.updateProgressText()).FontSize(t.FontSize - 2).TextColor(t.TextMuted)
			switch a.updatePhase {
			case "download":
				ui.Text(c, "取消会删除已下载的部分，不影响当前程序。").
					FontSize(t.FontSize - 2).TextColor(t.TextMuted)
				ui.Row(c).Fill().Justify(ui.End).Children(func() {
					label := "取消下载"
					if a.updateCancelling {
						label = "正在取消…"
					}
					ui.Button(c, label).Disabled(a.updateCancelling || a.updateCancel == nil).OnClick(a.cancelUpdate)
				})
			case "verify":
				ui.Text(c, "校验不通过会删除下载文件并停止更新。").
					FontSize(t.FontSize - 2).TextColor(t.TextMuted)
			}
		})
	}).Dismissed()
	if !a.updateDlgOpen && a.updatePhase != "" {
		// 下载/校验/安装过程中不允许通过点击背景或 Escape 静默关闭，必须点取消按钮。
		a.updateDlgOpen = true
		a.win.Invalidate()
	}
}

// cancelRestoreView 是强制取消恢复的确认框。写入阶段取消有数据损坏风险，必须明确告知。
func (a *app) cancelRestoreView(c *ui.Context) {
	if !a.restoring {
		// 恢复任务在确认框打开期间已结束，收掉过期确认框，避免下一次恢复误弹。
		a.askCancelRestore = false
		return
	}
	t := c.Theme()
	msg := "强制取消会中断恢复。已写入的文件不会回滚，配置可能处于一半新一半旧的损坏状态，严重时需要重新执行一次完整恢复。\n\n确定要强制取消吗？"
	color := t.Danger
	if a.restoreStage == "download" {
		msg = "当前还在下载快照，尚未写入任何本机文件，取消不会影响现有配置。\n\n确定要取消吗？"
		color = t.TextMuted
	}
	compactModal(c, &a.askCancelRestore, func() {
		ui.Column(c).MinWidth(400).Gap(12).Children(func() {
			ui.Text(c, "强制取消恢复").Bold().FontSize(15)
			ui.Text(c, msg).TextColor(color)
			ui.Row(c).Gap(8).Justify(ui.End).Children(func() {
				if ui.Button(c, "继续恢复").Clicked() {
					a.askCancelRestore = false
				}
				dangerButton(c, "确认取消恢复", false, func() {
					a.askCancelRestore = false
					a.cancelRestore()
				})
			})
		})
	})
}

// formatBytes 把字节数转成易读大小，用于更新下载进度。
// 与快照列表的 formatSize 保持一致：单位与数字之间不留空格。
func formatBytes(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%dB", n)
	}
	v := float64(n)
	for _, u := range []string{"KB", "MB", "GB"} {
		v /= unit
		if v < unit {
			return fmt.Sprintf("%.1f%s", v, u)
		}
	}
	return fmt.Sprintf("%.1fTB", v/unit)
}

// afterBackupReload 在备份/恢复完成后把磁盘配置同步回 a.cfg。须在主线程调用。
// 状态字段（LastBackup、LastFingerprint、Theme 等）一律以磁盘为准，新增持久化字段
// 无需改这里；表单可编辑字段以 a.cfg 为准并显式回写——不整体沿用磁盘旧值，否则
// 表单里未保存的编辑会被冲掉（输入框清空）。新增表单绑定字段必须加进回写清单。
// Theme 无表单绑定，随磁盘走。
func (a *app) afterBackupReload() {
	if cfg, err := config.LoadOrCreate(); err == nil {
		form := *a.cfg
		*a.cfg = *cfg
		a.cfg.Remote = form.Remote
		a.cfg.EncryptionKey = form.EncryptionKey
		a.cfg.Sources = form.Sources
		a.cfg.KeepSnapshots = form.KeepSnapshots
		a.cfg.AutoBackup = form.AutoBackup
		a.cfg.AutoBackupHours = form.AutoBackupHours
	}
	// 操作期间若安装状态发生变化，同步界面模式与来源，避免继续按旧模式展示。
	previousMode := a.mode
	a.detectToolMode()
	if a.mode != previousMode {
		a.loadSources()
	}
	a.refreshSnapshotDir(a.cfg)
	a.refreshLocal()
	a.win.Invalidate()
}

func (a *app) runTestConnection() {
	if a.busy || a.testConnecting {
		return
	}
	// 复制表单当前值到主线程，再交给后台，避免后台读取界面状态。
	cfg := *a.cfg
	if a.password != "" {
		cfg.Remote.Password = a.password
	}
	a.testConnecting = true
	a.testResult = ""
	a.testFailed = false
	a.win.Invalidate()
	win := a.win
	go func() {
		result, failed := testRemoteConnection(&cfg)
		win.Update(func() {
			a.testConnecting = false
			a.testResult = result
			a.testFailed = failed
			a.win.Invalidate()
		})
	}()
}

// testRemoteConnection 校验配置并测试 WebDAV 连接，返回内联提示文案。
func testRemoteConnection(cfg *config.Config) (string, bool) {
	if err := appservice.ValidateRemote(cfg); err != nil {
		return err.Error(), true
	}
	client := appservice.NewClient(cfg)
	start := time.Now()
	if err := client.TestConnection(); err != nil {
		return "连接失败：" + err.Error(), true
	}
	return fmt.Sprintf("连接成功，响应 %d 毫秒。", time.Since(start).Milliseconds()), false
}

func (a *app) runBackup() {
	if a.busy {
		return
	}
	if a.blockConflict() {
		return
	}
	a.startBackup()
}

// startBackup 在后台执行备份，进度弹框显示“打包 / 上传”阶段与上传百分比。
// 弹框可收起（任务继续），取消按钮通过 ctx 中止上传。
func (a *app) startBackup() {
	// 在主线程取一份配置快照：表单里刚填但未保存的地址/密码也能直接用于本次备份。
	cfg := *a.cfg
	if a.password != "" {
		cfg.Remote.Password = a.password
	}
	a.busy = true
	ctx, cancel := context.WithCancel(context.Background())
	a.backupCancel = cancel
	a.backupCancelling = false
	a.backingUp = true
	a.backupDlgOpen = true
	a.backupStage = "prepare"
	a.backupProg, a.backupTotal = 0, 0
	a.backupStart = time.Now()
	win := a.win
	go func() {
		defer cancel()
		res, err := a.svc.BackupContext(ctx, &cfg,
			func(stage string) {
				win.Update(func() {
					a.backupStage = stage
					a.backupProg, a.backupTotal = 0, 0
					a.win.Invalidate()
				})
			},
			func(done, total int64) {
				win.Update(func() {
					a.backupProg, a.backupTotal = done, total
					a.win.Invalidate()
				})
			})
		win.Update(func() {
			a.busy = false
			a.backingUp = false
			a.backupDlgOpen = false
			a.backupCancel = nil
			a.backupCancelling = false
			switch {
			case errors.Is(err, context.Canceled):
				a.toast("已取消备份。")
			case err != nil:
				a.syncModeAfterConflict(err)
				a.showDialog("备份失败", err.Error())
			case res != nil && res.Skipped:
				msg, warn := skipOutcome(res)
				a.toastWarn(msg+"。", warn)
			case res != nil:
				msg := fmt.Sprintf("%s（%d 个文件，%s）", res.Filename, res.Files, res.Size)
				outcome, uploadWarn := uploadOutcome(res)
				a.toastWarn(msg+"，"+outcome, uploadWarn)
			}
			a.afterBackupReload()
			if err == nil {
				// 备份用的可能是表单里刚改的目标：同步归属并刷新云端列表。
				a.applyRemoteTarget()
				a.refreshRemoteAuto()
			}
		})
	}()
}

// saveConfig 把表单写入配置文件。写文件很快，直接在主线程完成。
func (a *app) saveConfig() {
	a.applyPasswordToCfg()
	if !a.persistConfig("配置") {
		return
	}
	// 换了 WebDAV 目标：丢弃上一台服务器的云端列表，并按新地址重新拉取。
	a.applyRemoteTarget()
	a.toast("配置已保存。")
}

// applyRemoteTarget 在 WebDAV 目标（地址/账号/根目录）变化时，丢弃上一台服务器的
// 云端列表并在配置完整时重新拉取。返回是否发生了切换。
func (a *app) applyRemoteTarget() bool {
	key := remoteIdentity(a.cfg)
	if key == a.remoteKey {
		return false
	}
	a.remoteKey = key
	a.remoteSnapshots = nil
	a.remoteErr = ""
	if appservice.ValidateRemote(a.cfg) == nil {
		a.fetchRemoteQuiet()
	}
	return true
}

// applyPasswordToCfg 把表单里输入的密码落进 cfg（留空表示沿用已保存密码）。
func (a *app) applyPasswordToCfg() {
	if a.password != "" {
		a.cfg.Remote.Password = a.password
	}
}

// loadSources 检测本机备份来源并初始化选择状态。须在主线程调用。
func (a *app) loadSources() {
	infos, err := a.svc.DiscoverSourcesForMode(a.mode)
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
// 与 backup 包的子项选择语义一致：缺 key 视为选中，只有显式 false 才排除。
func allSelectedFromCfg(cfg *config.Config, infos []appservice.SourceSelectionInfo) map[string]bool {
	m := make(map[string]bool)
	for _, s := range infos {
		for _, p := range s.Parts {
			v, ok := cfg.Sources[p.ID]
			m[p.ID] = !ok || v
		}
	}
	return m
}

// refreshLocal 在主线程刷新本地快照列表。
// 设备名与大小只在快照首次出现时读一次清单，后续刷新复用缓存，避免反复解密。
func (a *app) refreshLocal() {
	names, err := a.svc.ListLocalSnapshots()
	if err != nil {
		a.localSnapshots = nil
		a.localInfos = nil
		return
	}
	var missing []string
	for _, name := range names {
		if _, ok := a.localInfos[name]; !ok {
			missing = append(missing, name)
		}
	}
	if len(missing) > 0 {
		if a.localInfos == nil {
			a.localInfos = make(map[string]appservice.LocalSnapshotInfo, len(names))
		}
		for name, info := range a.svc.LocalSnapshotInfos(missing) {
			a.localInfos[name] = info
		}
	}
	// 清理已删除快照的缓存，避免目录长期使用后缓存只增不减。
	infos := make(map[string]appservice.LocalSnapshotInfo, len(names))
	for _, name := range names {
		if info := a.localInfos[name]; info.Device != "" || info.Size != "" {
			infos[name] = info
		}
	}
	a.localInfos = infos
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
	a.pendingToastDetail = ""
}

// toastWarn 显示带说明的轻提示：标题是结论，说明补充细节（如上传失败原因）。
func (a *app) toastWarn(msg string, warnings []string) {
	if len(warnings) == 0 {
		a.toast(msg)
		return
	}
	a.pendingToast = msg
	a.pendingToastDetail = strings.Join(warnings, "\n")
}

func boolOnOff(b bool) string {
	if b {
		return "已开启"
	}
	return "已关闭"
}

// deleteStatusLabel 把 DeleteResult 的状态常量转成提示里的中文。
func deleteStatusLabel(status string) string {
	switch status {
	case appservice.StatusDeleted:
		return "已删除"
	case appservice.StatusAbsent:
		return "不存在"
	case appservice.StatusSkipped:
		return "未启用"
	case appservice.StatusFailed:
		return "失败"
	default:
		return status
	}
}
