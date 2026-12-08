<img src="assets/logo.png" width="96" alt="应用图标">

# AI 背包

把本机 AI 编程工具（IDE / CLI）的配置、技能与记忆打包成快照，先上传到你自己的 WebDAV 网盘，再保留一份本地副本；换机或重装时可一键恢复。

Go 1.27 + [MyGo](https://github.com/egoist/mygo) native UI，纯 Go 自绘，不依赖 WebView 与前端构建链，产物是单个 exe。

## 功能

- **备份内容可选**：「来源 → 子项」两级勾选，默认全选，支持三态全选与逐项展开，选择会持久化；技能内的字体与图片可单独跳过。
- **WebDAV 上传**：内置坚果云、Koofr、InfiniCLOUD、pCloud（美国 / 欧洲）预设，也可自填地址接入自建 NAS / 其他 WebDAV；IP 或域名、带不带端口、http 与 https 均可，自签名证书可忽略校验。
- **本地副本**：每份快照上传成功后再存一份到本机，云端不可达时仍能恢复。
- **内容未变则跳过**：与上次成功上传的快照内容一致时不重新打包上传，只更新备份时间。
- **可选加密**：填写加密密钥后，快照以 AES-256-GCM 整体加密（PBKDF2-SHA256 派生），文件名带 `.enc`。
- **自动备份**：软件运行期间按 1 / 3 / 6 / 12 / 24 / 72 小时间隔执行，任务冲突时自动跳过。
- **保留份数**：本地与云端共用同一个份数（1 / 3 / 5 / 10 份，默认 3），备份成功后两侧各清理更旧的快照；不可达的一侧不受影响。
- **恢复**：列表合并展示本地与云端快照；下载、写回都有进度，可随时取消；云端快照会缓存到本地，二次恢复不再重复下载。
- **自动更新**：可在 GitHub / GitCode 之间切换更新源（默认 GitHub），支持同版本新构建提示；下载后校验 SHA256，通过后由辅助进程覆盖 exe 并重启。

## WebDAV 地址

预设之外的自建 / NAS 服务直接填完整地址，须带 `http://` 或 `https://` 前缀，例如：

- `https://dav.example.com/dav/`：域名，不写端口时走 443
- `http://192.168.1.10:5005/dav/`：局域网 IP 加端口（按设备实际填写）
- `https://nas.local:5006/dav/`：本地域名加端口

端口按设备实际设置填写，不写时 `https` 走 443、`http` 走 80；地址须含 `http://` 或 `https://`，裸 IP 与裸域名会被拒绝。自签名证书的 NAS 勾选「忽略 HTTPS 证书错误」后即可连接（默认关闭，仅作用于本客户端）。

## 备份来源

| 来源 | 备份内容 |
| --- | --- |
| Skills 技能库 | `.agents/skills` 技能实体源（其他 IDE 里通常是链接） |
| Claude Code | 全局配置、插件清单、钩子、自定义命令与项目记忆 |
| Codex | `AGENTS.md`、`config.toml`、登录凭证 |
| Hermes | `config.yaml`、`memories/` |
| OpenCode | 配置、代理、命令、主题与插件 |
| ZCode | CLI 配置与记忆 |
| WorkBuddy | MCP 配置、`SOUL.md` / `MEMORY.md` 与个人目录 |
| Copilot | `config.json` 与 MCP 配置 |
| CodeBuddy | MCP 配置 |
| CC Switch | `settings.json` 与账号映射（不含会话数据库；表数据按配置表导出） |
| 全局工具 | `.mcp.json`、`.gitconfig`、`.npmrc` |
| VS Code | 用户设置、快捷键、代码片段、MCP 配置（含 Insiders） |
| Claude Desktop | `claude_desktop_config.json`（桌面版 MCP） |
| Grok Build | TUI 配置（config.toml）、规则、工作流、钩子与命令（原 Cursor CLI） |
| Gemini CLI | `settings.json` 与 `GEMINI.md` |
| Antigravity | CLI 与全局配置（`~/.gemini/antigravity-cli/`、`~/.gemini/config/`）、全局 MCP 与凭据 |
| Qwen Code | `settings.json` 与 `QWEN.md` |
| OpenClaw | 全局配置、凭据、Agent 配置与技能 |
| Pi | MCP 配置（技能走 Skills 技能库） |
| Oh My Pi | 全局配置、MCP、规则、自定义命令与 profile |
| DSH Harness | profiles 配置与登录凭证 |

`.bak`、`.old`、`.orig`、`.tmp`、`.swp`、`~` 结尾的备份与临时残留文件在任何位置都不会进入快照；`settings.json-aiping` 这类按服务商留存的配置是有效配置，照常备份。

恢复按文件级合并：技能内容不同会覆盖，覆盖前先把整个 `~/.agents/skills` 备份一份；MCP 配置按键级合并，只补入本机没有的服务器，同名服务器保留本机设置；其他文件只补缺失，已存在的本机内容不会被旧快照覆盖。快照内出现白名单之外的路径前缀时直接拒绝，不会写到主目录的其他位置。

## 数据位置

- 配置：`%APPDATA%\ai-backpack\config.json`（无 `APPDATA` 时退回主目录）
- 本地快照：`%APPDATA%\ai-backpack\snapshots\`

配置文件与快照都不进入备份包。WebDAV 密码可用环境变量 `AI_BACKUP_WEBDAV_PASSWORD` 覆盖，避免明文落盘。

## 构建

需要 Go 1.27+。构建脚本会自动结束占用产物的同名进程，再编译并生成校验文件。

```powershell
python build.py              # 版本号取自 main.go 的 appVersion
python build.py 0.3.2        # 指定版本号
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
internal/backup            备份规则、收集、清单与快照打包
internal/restore           快照解包与文件级合并恢复
internal/crypto            快照 AES-256-GCM 加解密
internal/ccswitch          CC Switch SQLite 导出与合并
internal/webdav            WebDAV 客户端（进度、超时、证书校验开关与 404 处理）
internal/update            GitHub / GitCode 版本检查、下载校验与覆盖重启
internal/config            配置读写与下拉选项归一
assets/                    图标母版与 ICO
tools/make_icon.py         图标生成脚本
tests/                     单元测试
build.py                   六步构建脚本
```

## 项目地址

- GitCode：<https://gitcode.com/abluns/ai-backpack>
- 开发者：[abluns](https://www.aimole.cn)
