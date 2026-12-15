<img src="assets/logo.png" width="96" alt="应用图标">

# AI背包

把本机 AI 编程工具（IDE / CLI）的配置、技能与记忆打包成本地快照，可选再上传到你自己的 WebDAV 网盘；换机或重装时可一键恢复。

Go 1.27 + [MyGo](https://github.com/egoist/mygo) native UI，纯 Go 自绘，不依赖 WebView 与前端构建链，产物是单个 exe。

## 功能

- **概览首页**：状态横幅按本地 / 云端模式与备份情况切换图标和配色，一键备份；下方三格统计已选内容、本地与云端快照数，并列出配置与快照的落盘位置。
- **备份内容可选**：「来源 → 子项」两级勾选，默认全选，支持三态全选与逐项展开，选择会持久化；技能内的字体与图片可单独跳过。
- **本地优先**：无需 WebDAV 即可生成并保留本地快照；之后配置网盘，可在快照列表把仅本地的快照一键上传到云端，无需重新打包。
- **WebDAV 上传（可选）**：内置坚果云、Koofr、InfiniCLOUD、pCloud（美国 / 欧洲）预设，也可自填地址接入自建 NAS / 其他 WebDAV；IP 或域名、带不带端口、http 与 https 均可，自签名证书可忽略校验。配置完整后可在「设置」页单独开关「云端上传」。
- **上传失败不丢本地**：本地快照写入成功即视为备份成功；云端上传失败只提示警告，本地快照与备份时间照常保留。
- **自定义快照目录**：「设置」页可把本地快照改到其他磁盘，目录只接受 ASCII 字符并校验 Windows 非法字符与保留名称。
- **内容未变则跳过**：与上次本地快照内容一致时不重复写入；若云端缺这份快照，会自动上传。
- **可选加密**：填写加密密钥后，快照以 AES-256-GCM 整体加密（PBKDF2-SHA256 派生），文件名带 `.enc`。
- **自动备份**：在「设置」页开启后，软件运行期间按 1 / 3 / 6 / 12 / 24 / 72 小时间隔执行，任务冲突时自动跳过。
- **保留份数**：本地与云端共用同一个份数（1 / 3 / 5 / 10 份，默认 3），备份成功后两侧各清理更旧的快照；不可达的一侧不受影响。
- **恢复**：备份页顶部以四格概览展示最近备份 / 恢复时间与本地 / 云端快照数；列表合并展示本地与云端快照，图标标识所在位置；下载、写回都有进度，可随时取消；云端快照会缓存到本地，二次恢复不再重复下载。
- **自动更新**：可在 GitHub / GitCode 之间切换更新源（默认 GitHub），只比较版本号、同版本不重复提示；更新接口默认匿名访问，普通用户无需任何配置，开发调试或排查接口限流时可设置环境变量 `GITCODE_TOKEN` / `GITHUB_TOKEN`（个人访问令牌，以 `Authorization: Bearer` 携带）；GitHub 下载会在 5 秒内检测连通性与速度，不通或低于 100KB/s 时自动回退到 ghfast.top / gh-proxy.com 镜像（仅 GitHub release 附件，GitCode 不受影响）；下载后校验 SHA256，通过后由辅助进程覆盖 exe 并重启。
- **托盘图标**：启动后常驻通知栏，左键打开主窗口；右键菜单提供仪表盘、立即备份、开机启动、设置与退出程序。
- **单实例**：无论原地双击、复制副本还是把 exe 改名，都只运行一个实例；后启动的进程会把已运行的主窗口调到前台后退出。
- **开机自启**：「设置」页或托盘菜单可开启，登录 Windows 后自动运行（写入当前用户的 Run 键，无需管理员权限；任务管理器里禁用后，软件内的状态会如实显示为关闭）。
- **关闭到托盘**：「设置」页可切换点关闭按钮时是最小化到托盘还是退出程序，默认退出程序。
- **技能管理方式自动适配**：按本机安装登记（Windows 卸载项、App Paths 与安装目录中的 `cc-switch.exe` / `magpie.exe`）检测 CC Switch 与 Magpie。仅安装 CC Switch 走 CC Switch 模式，仅安装 Magpie 走 Magpie 模式，两者都未安装沿用通用逻辑；两者同时安装时拦截备份与恢复并提示卸载其一，界面提供「重新检测」。备份与恢复不采集、不重建任何技能软链接，恢复完成后由 CC Switch 或 Magpie 界面同步一次链接补齐。环境变量 `AI_BACKPACK_TOOL_MODE` 可覆盖检测结果（`none` / `ccswitch` / `magpie` / `conflict`，兼容旧值 `both`），主要用于测试与临时切换。

## WebDAV 地址

预设之外的自建 / NAS 服务直接填完整地址，须带 `http://` 或 `https://` 前缀，例如：

- `https://dav.example.com/dav/`：域名，不写端口时走 443
- `http://192.168.1.10:5005/dav/`：局域网 IP 加端口（按设备实际填写）
- `https://nas.local:5006/dav/`：本地域名加端口

端口按设备实际设置填写，不写时 `https` 走 443、`http` 走 80；地址须含 `http://` 或 `https://`，裸 IP 与裸域名会被拒绝。自签名证书的 NAS 勾选「忽略 HTTPS 证书错误」后即可连接（默认关闭，仅作用于本客户端）。

## 备份来源

| 来源 | 备份内容 |
| --- | --- |
| Claude Code（`~/.claude`） | 全局配置、规则、命令、技能与项目记忆 |
| Codex（`~/.codex`） | 配置、规则、代理、提示词、凭据与记忆 |
| OpenCode（`~/.config/opencode`） | 配置、代理、命令、技能与主题 |
| Magpie（`~/.config/magpie`） | 供应商与路由组、设置与配置档、网关密钥、资源库、记忆、插件、登录凭据与同步设置 |
| CC Switch（`~/.cc-switch`） | 设备设置、登录凭据、技能与配置表 |
| Skills 技能库（`~/.agents/skills`） | 跨工具共享的技能文件 |
| WorkBuddy（`~/.workbuddy`） | 设置、MCP、记忆、技能与团队配置 |
| Qoder CLI（`~/.qoder-cn`） | 全局配置、规则、命令、技能与记忆 |
| Hermes（`~/.hermes`） | 配置、凭据、技能、定时任务与长期记忆 |
| ZCode（`~/.zcode`） | CLI 与 provider 配置、凭据、技能与项目记忆 |
| Oh My Pi（`~/.omp/agent`） | 配置、MCP、规则、技能与 profile |
| Gemini CLI（`~/.gemini`） | 配置、环境变量、策略与凭据 |
| Grok Build（`~/.grok`） | 配置、凭据、规则、技能与工作流 |
| Copilot CLI（`~/.copilot`） | 设置、指令、MCP 与技能 |
| CodeBuddy（`~/.codebuddy`） | 设置、指令、规则、MCP 与技能 |
| Claude Desktop（`~/AppData/Roaming/Claude`） | 桌面版 MCP 配置 |
| VS Code（`~/AppData/Roaming/Code/User`） | 用户设置、快捷键、代码片段与 MCP |
| Antigravity（`~/.gemini`） | CLI 与全局配置、规则、技能与凭据 |
| Pi（`~/.pi/agent`） | 配置、凭据、规则与技能 |
| DSH Harness（`~/.dsh`） | 设置、profile、技能与凭据 |
| OpenClaw（`~/.openclaw`） | 配置、凭据、工作区与技能 |
| 全局工具（`~/.mcp.json`） | MCP、Git 与 npm 的全局配置 |
| SSH（`~/.ssh`） | SSH 配置、私钥、公钥与 known_hosts |

`.bak`、`.old`、`.orig`、`.tmp`、`.swp`、`~` 结尾的备份与临时残留文件在任何位置都不会进入快照；会话记录、日志、SQLite 数据库、字节码缓存（`__pycache__`）、团队收件箱（`inboxes`，成员间对话）与插件市场的下载缓存（`marketplaces`，含各平台二进制）也不会进入快照（CC Switch 的配置表由专用导出处理）。

Magpie 资源库的下载与安装暂存目录 `library/.downloads`、`library/.installing`，以及可按本机环境重新生成的缓存与状态文件（`mcp-hub-servers.json`、`library/plugin-native.json`）不进备份。

插件与扩展属于各 IDE 的用户安装行为，由工具自己管理，不进备份：除 Magpie 资源库顶层的 `library/plugins`（属于资源库内容，随资源库一起备份）外，任何层级的 `plugins` / `plugin` / `extensions` 目录整体跳过（新增工具无需再补规则），`installed_plugins.json`、`known_marketplaces.json`、`configured-plugins.json` 这类清单同样跳过。换机恢复后需要在各工具内重新安装插件。

Magpie 模式下不展示也不收集「Skills 技能库（`~/.agents/skills`）」与「CC Switch（`~/.cc-switch`）」两个来源，技能真身由「Magpie 资源库」负责，CC Switch 配置表也不导出。

恢复按文件级合并：技能内容不同会覆盖，覆盖前先把整个 `~/.agents/skills` 备份一份；MCP 配置按键级合并，只补入本机没有的服务器，同名服务器保留本机设置；其他文件只补缺失，已存在的本机内容不会被旧快照覆盖。快照内出现白名单之外的路径前缀时直接拒绝，不会写到主目录的其他位置。Magpie 模式下跳过旧快照中的 `agents/skills/*`、`cc-switch/skills/*` 与 `cc-switch/config-tables.json`，不调用 CC Switch 配置表写回；旧 CC Switch 快照里的技能需在 Magpie 中重新安装或手动迁移。

技能软链接（Windows 上的目录 junction，如 `~/.claude/skills/*` 指向 `~/.agents/skills/*`）不再被收集或重建，旧快照 `manifest.json` 中遗留的 `links` 字段会被忽略。恢复完成后请打开当前使用的管理工具界面点击一次同步/修复链接：CC Switch 模式在 CC Switch 中同步，Magpie 模式在 Magpie 中触发技能同步。

## 数据位置

- 配置：`%APPDATA%\ai-backpack\config.json`（无 `APPDATA` 时退回主目录）
- 本地快照：默认 `%APPDATA%\ai-backpack\snapshots\`，可在「设置」页改到其他目录

配置文件与快照都不进入备份包。WebDAV 密码可用环境变量 `AI_BACKUP_WEBDAV_PASSWORD` 覆盖，避免明文落盘。

## 构建

需要 Go 1.27+。构建脚本会自动结束占用产物的同名进程，再编译并生成校验文件。

```powershell
python build.py              # 版本号取自 internal/config 的 AppVersion
python build.py 1.0.8        # 指定版本号
python build.py --fix        # 先 gofmt / goimports 再构建
python build.py --skip-tests # 跳过单元测试
python build.py --check      # 只做检查与测试，不产出二进制
```

也可用环境变量 `AI_CONFIG_VERSION` 指定版本号。输出在 `bin/`：

- `ai-backpack.exe`：主程序（图标已嵌入 PE 资源）
- `ai-backpack.exe.sha256`：自动更新用的校验文件

测试统一放在 `tests/`，运行 `go test ./...`。

## 项目结构

```
main.go                    界面、路由与各页面状态机
icon.go                    图标嵌入与品牌图渲染
internal/appservice        界面与备份/恢复/WebDAV 之间的服务层
internal/toolmode          CC Switch / Magpie 安装检测与技能管理模式
internal/backup            备份规则、收集、清单与快照打包
internal/restore           快照解包与文件级合并恢复
internal/crypto            快照 AES-256-GCM 加解密
internal/ccswitch          CC Switch SQLite 导出与合并
internal/webdav            WebDAV 客户端（进度、超时、证书校验开关与 404 处理）
internal/update            GitHub / GitCode 版本检查、下载校验与覆盖重启
internal/config            配置读写与下拉选项归一
assets/                    图标母版与 ICO
tests/                     单元测试
build.py                   六步构建脚本
```

## 项目地址

- GitCode：<https://gitcode.com/abluns/ai-backpack>
- 开发者：[abluns](https://www.aimole.cn)
