<img src="assets/logo.png" width="96" alt="应用图标">

# AI 配置快照备份

把本机 AI 编程工具（IDE / CLI）的配置、技能与记忆打包成快照，先上传到你自己的 WebDAV 网盘，再保留一份本地副本；换机或重装时可一键恢复。

Go 1.27 + [MyGo](https://github.com/egoist/mygo) native UI，纯 Go 自绘，不依赖 WebView 与前端构建链，产物是单个 exe。

## 功能

- **备份内容可选**：「来源 → 子项」两级勾选，默认全选，支持三态全选与逐项展开，选择会持久化。
- **WebDAV 上传**：内置坚果云、Koofr、InfiniCLOUD、pCloud（美国 / 欧洲）预设，也可自填地址接入自建 NAS / 其他 WebDAV；IP 或域名、带不带端口、http 与 https 均可，自签名证书可忽略校验。
- **本地副本**：每份快照上传成功后再存一份到本机，云端不可达时仍能恢复。
- **可选加密**：填写加密密钥后，快照以 AES-256-GCM 整体加密（PBKDF2-SHA256 派生），文件名带 `.enc`。
- **自动备份**：软件运行期间按 1 / 3 / 6 / 12 / 24 / 72 小时间隔执行，任务冲突时自动跳过。
- **保留份数**：云端保留 1–5 份（默认 1），上传成功后自动清理更旧的云端快照，本地副本不受影响。
- **恢复**：列表合并展示本地与云端快照；下载、写回都有进度，可随时取消；云端快照会缓存到本地，二次恢复不再重复下载。
- **自动更新**：从 GitCode 发行版检查新版本，支持同版本新构建提示；下载后校验 SHA256，通过后由辅助进程覆盖 exe 并重启。

## WebDAV 地址

预设之外的自建 / NAS 服务直接填完整地址，须带 `http://` 或 `https://` 前缀，例如：

- `https://dav.example.com/dav/`：域名，不写端口时走 443
- `http://192.168.1.10:5005/dav/`：局域网 IP 加端口（按设备实际填写）
- `https://nas.local:5006/dav/`：本地域名加端口

端口按设备实际设置填写，不写时 `https` 走 443、`http` 走 80；地址须含 `http://` 或 `https://`，裸 IP 与裸域名会被拒绝。自签名证书的 NAS 勾选「忽略 HTTPS 证书错误」后即可连接（默认关闭，仅作用于本客户端）。

## 备份来源

| 来源 | 备份内容 |
| --- | --- |
| Agents 技能库 | `.agents/skills` 技能实体源（其他 IDE 里通常是链接） |
| Claude Code | 全局配置、自定义命令、项目记忆 |
| Codex | `AGENTS.md`、`config.toml`、登录凭证 |
| Hermes | `config.yaml`、`memories/` |
| OpenCode | 配置与插件 |
| ZCode | CLI 配置与记忆 |
| WorkBuddy | MCP 配置、`SOUL.md` / `MEMORY.md` 与个人目录 |
| Copilot | `config.json` 与 MCP 配置 |
| CodeBuddy | MCP 配置 |
| CC Switch | `settings.json` 与账号映射（不含会话数据库） |
| 全局工具 | `.mcp.json`、`.gitconfig`、`.npmrc` |
| VS Code | 用户设置、快捷键、代码片段、MCP 配置 |
| Cursor | MCP 配置与 Cursor CLI 配置 |
| Windsurf | MCP 配置 |
| Gemini | `settings.json` 与 `GEMINI.md` |
| Qwen Code | `settings.json` 与 `QWEN.md` |
| Kiro | MCP 配置与 steering 规则 |
| Pi | MCP 配置（技能走 Agents 技能库） |
| Oh My Pi | 全局配置、MCP、规则与自定义命令 |
| DSH Harness | profiles 配置与登录凭证 |

恢复按文件级合并：

- 技能文件内容不同会覆盖，覆盖前先把整个 `~/.agents/skills` 备份一份。
- 其他文件只补缺失，本机已存在且内容不同的不覆盖。
- CC Switch 的 SQLite 数据库按主键 `INSERT OR REPLACE` 合并，不删除库里其他数据，不碰日志表。

## 数据位置

- 配置：`%APPDATA%\ai-config-backup\config.json`（无 `APPDATA` 时退回主目录）
- 本地快照：`%APPDATA%\ai-config-backup\snapshots\`

配置文件与快照都不进入备份包；旧版主目录 `~/.ai-config-backup` 的数据会在启动时自动迁移。WebDAV 密码可用环境变量 `AI_BACKUP_WEBDAV_PASSWORD` 覆盖，避免明文落盘。

## 构建

需要 Go 1.27+。构建脚本会自动结束占用产物的同名进程，再编译并生成校验文件。

```powershell
python build.py              # 版本号取自 main.go 的 appVersion
python build.py 0.3.0        # 指定版本号
python build.py --fix        # 先 gofmt / goimports 再构建
python build.py --skip-tests # 跳过单元测试
python build.py --check      # 只做检查与测试，不产出二进制
```

也可用环境变量 `AI_CONFIG_VERSION` 指定版本号。输出在 `bin/`：

- `ai-config-backup.exe`：主程序（图标已嵌入 PE 资源）
- `ai-config-backup.exe.sha256`：自动更新用的校验文件

测试统一放在 `tests/`，运行 `go test ./...`。

## 图标

- `assets/logo.png`：唯一图片母版，运行时 `SetIcon` 与侧边栏、关于页共用。
- `assets/icon.ico`：10 个尺寸（16–256）的多分辨率图标。
- `rsrc_windows_amd64.syso`：由 ICO 生成的 PE 资源，决定 Explorer 里 exe 的文件图标。

换图标时覆盖 `assets/logo.png`，然后重新生成并构建：

```powershell
python tools/make_icon.py    # 需要 Pillow；同时调用 rsrc 重出 syso
python build.py
```

## 发布与自动更新

「关于」页会从 GitCode 发行版检查更新：

- API：`https://api.gitcode.com/api/v5/repos/abluns/ai-config-backup/releases/latest?type=latest`
- 只有版本号更大，或同版本但有新构建时才提示。
- 优先使用 GitCode 为附件记录的 `sha256` digest，没有时回退到 `.sha256` 附件；两者都没有则拒绝更新。

发布新版本：

1. `python build.py <版本号>`，版本号会写入 exe。
2. 在 GitCode 创建 tag 为 `v<版本号>` 的发行版。
3. 上传 `bin/ai-config-backup.exe`；建议同时上传 `bin/ai-config-backup.exe.sha256` 作为兜底。

## 项目结构

```
main.go                    界面、路由与各页面状态机
icon.go                    图标嵌入与品牌图渲染
internal/appservice        界面与备份/恢复/WebDAV 之间的服务层
internal/backup            备份规则、收集、清单与快照打包
internal/restore           快照解包与文件级合并恢复
internal/crypto            快照 AES-256-GCM 加解密
internal/ccswitch          CC Switch SQLite 导出与合并
internal/webdav            WebDAV 客户端（进度、超时、证书校验开关与 404 处理）
internal/update            GitCode 版本检查、下载校验与覆盖重启
internal/config            配置读写与旧数据迁移
assets/                    图标母版与 ICO
tools/make_icon.py         图标生成脚本
tests/                     单元测试
build.py                   六步构建脚本
```

## 项目地址

- GitCode：<https://gitcode.com/abluns/ai-config-backup>
- 开发者：[abluns](https://www.aimole.cn)
