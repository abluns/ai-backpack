package config

// 这里只收拢跨包契约常量与产品身份。判据（2026-12-09 确定）：被两个及以上包
// 消费的协议常量，以及被 build.py 读取、-X 注入的值（AppVersion/AppName/DisplayName）
// 集中在此；只被单个包使用的实现参数放回各自包顶自持，避免调用点带包前缀、
// 包失去自描述。

// AppVersion 是当前版本号，发布构建由 build.py 用 -X 注入覆盖。
// 必须保持 var：Go 链接器只能改写变量，不能改写常量。
var AppVersion = "0.3.4"

// 应用身份。build.py 从本文件读取 AppName/DisplayName。
const (
	// AppName 是工具名，同时用作数据目录名、更新仓库名与快照前缀的来源，
	// 改产品名时这几处约定一起联动。
	AppName = "ai-backpack"
	// DisplayName 是界面显示用的产品名。
	DisplayName = "AI 背包"
)

// 跨包共用的格式常量。
const (
	// TimeLayout 是配置里记录备份/恢复时间的格式，config、appservice 与 main 共用。
	TimeLayout = "2006-01-02 15:04:05"
	// SnapshotPrefix 是快照文件名前缀，与数据目录名（AppName）同源。
	SnapshotPrefix = AppName + "-"
	// StampLayout 是生成文件名/目录名用的紧凑时间戳格式，字典序即时间序。
	StampLayout = "20060102-150405"
)

// ApplyFlag 是更新辅助进程的命令行开关，main 与 update 包共用。
const ApplyFlag = "--apply-update"
