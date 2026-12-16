package backup

import (
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/abluns/ai-backpack/internal/toolmode"
)

// sourceRule 定义一条备份规则：来源相对主目录的路径、快照内路径、
// 所属的备份子项（Part，见 sources.go），以及规则自带的目录/文件例外。
// 目录规则一律递归遍历。
type sourceRule struct {
	src              string
	dst              string
	part             string
	keepRootDirNames []string // 规则根目录直属子目录中，不受 excludedNames 排除的目录名
	excludeDirNames  []string // 仅在该规则内额外跳过的目录名
	excludeFileNames []string // 仅在该规则内额外跳过的文件名
}

// memoryNames 是白名单目录树下自动纳入的记忆类文件名。
var memoryNames = map[string]bool{
	"AGENTS.md":   true,
	"CLAUDE.md":   true,
	"MEMORY.md":   true,
	"SOUL.md":     true,
	"USER.md":     true,
	"IDENTITY.md": true,
}

// excludedNames 是任何层级都跳过的目录名。
var excludedNames = map[string]bool{
	"node_modules":  true,
	".git":          true,
	"cache":         true,
	"logs":          true,
	"sessions":      true,
	"backups":       true,
	"skill-backups": true,
	"blobs":         true,
	// 插件市场下载缓存（含各平台二进制），恢复时可按已安装清单重新下载。
	"marketplaces": true,
	// Python 字节码缓存，下次运行自动重建。
	"__pycache__": true,
	// 团队收件箱是成员间的对话记录，属于会话内容而非配置。
	"inboxes": true,
	// 插件与扩展是各 IDE 的用户安装行为，由工具自己管理，不进备份。
	// 按目录名全局排除，新增工具不必再手工补规则。
	"plugin":     true,
	"plugins":    true,
	"extensions": true,
}

// excludedFiles 是明确跳过的文件名。
var excludedFiles = map[string]bool{
	"history.jsonl":    true,
	"stats-cache.json": true,
	// 会话索引：指向已被排除的会话 .jsonl，换机后无用，还会带出项目路径与首个提问。
	"sessions-index.json": true,
	// 插件市场目录缓存，几百 KB 的纯缓存。
	"plugin-catalog-cache.json": true,
	// 插件使用情况的扫描时间戳，每次扫描都改写，会让内容指纹永远变化。
	".last_inuse_sweep": true,
	// 插件与扩展的清单文件同样不进快照：它们是各 IDE 的安装状态，
	// 含本机绝对路径与更新时间，换机后指向无效位置且会让内容指纹无谓变化。
	"installed_plugins.json":  true,
	"known_marketplaces.json": true,
	"configured-plugins.json": true,
	// 引导流程完成状态，纯运行状态且带时间戳。
	"workspace-state.json": true,
}

// assetExts 是技能目录里的纯资源文件后缀。技能需要它们离线可用，
// 但它们占技能体积的绝大部分，允许用户单独跳过。
var assetExts = map[string]bool{
	".ttf": true, ".otf": true, ".woff": true, ".woff2": true, ".eot": true,
	".png": true, ".jpg": true, ".jpeg": true, ".gif": true, ".webp": true,
}

// junkSuffixes 是编辑器/工具留下的临时与备份文件后缀，任何位置都不备份。
// 例：config.json.bak、settings.json.old、opencode.json.tmp、CLAUDE.md~
var junkSuffixes = []string{
	".bak", ".bak1", ".bak2", ".old", ".orig", ".tmp", ".swp", ".swo", ".part", "~",
}

// isJunkFile 判断文件是否是备份/临时残留，这类文件不属于配置。
func isJunkFile(name string) bool {
	lower := strings.ToLower(name)
	for _, suf := range junkSuffixes {
		if strings.HasSuffix(lower, suf) {
			return true
		}
	}
	return false
}

// isStateFile 判断文件是否为数据库、会话记录等运行状态，这类内容不属于配置。
func isStateFile(name string) bool {
	lower := strings.ToLower(name)
	for _, suf := range []string{
		".db", ".db-wal", ".db-shm", ".db-journal",
		".sqlite", ".sqlite-wal", ".sqlite-shm", ".sqlite-journal",
		".jsonl",
	} {
		if strings.HasSuffix(lower, suf) {
			return true
		}
	}
	return false
}

// skipSkillAsset 报告技能目录里的素材文件是否该跳过：未勾选「技能素材」时不收。
func skipSkillAsset(skipAssets bool, part, name string) bool {
	return skipAssets && part == partAgentsSkills && assetExts[strings.ToLower(filepath.Ext(name))]
}

// isLockFile 报告 name 是否是紧挨数据文件的进程锁（providers.json.lock）。
// 这类锁只随运行中的进程存在，下次启动会重建，不属于配置；而源码里
// 的 Gemfile.lock、Cargo.lock 没有同名的带扩展名数据文件，仍要保留。
func isLockFile(path, name string) bool {
	lower := strings.ToLower(name)
	if !strings.HasSuffix(lower, ".lock") {
		return false
	}
	base := name[:len(name)-len(".lock")]
	switch strings.ToLower(filepath.Ext(base)) {
	case ".json", ".yml", ".yaml":
	default:
		return false
	}
	_, err := os.Lstat(filepath.Join(filepath.Dir(path), base))
	return err == nil
}

// isSpecialEntry 报告遍历条目是否为链接、junction 等非常规条目。
// Windows 的目录 junction 在 Go 1.23+ 中标记为 ModeIrregular 而不是 ModeSymlink，
// 只判断 ModeSymlink 会把 junction 当成普通文件，读取时报 Incorrect function。
func isSpecialEntry(d fs.DirEntry) bool {
	return !d.IsDir() && d.Type()&fs.ModeType != 0
}

// isSpecialMode 是 isSpecialEntry 的 Lstat 版本，用于白名单入口本身。
func isSpecialMode(m fs.FileMode) bool {
	return m&fs.ModeType != 0 && !m.IsDir()
}

// 子项 ID：collect 与 sources 共用同一组值。
const (
	partAgentsSkills = "agents.skills"
	partSSH          = "ssh.config"

	// Codex 与 OpenCode 的子项 ID 由规则与来源元信息共用，避免字符串漂移。
	partCodexConfig      = "codex.config"
	partCodexRules       = "codex.rules"
	partCodexAgents      = "codex.agents"
	partCodexMemory      = "codex.memory"
	partOpenCodeConfig   = "opencode.config"
	partOpenCodeRules    = "opencode.rules"
	partOpenCodeCommands = "opencode.commands"
	partOpenCodeThemes   = "opencode.themes"

	// Magpie 的目录与子项 ID 同样由规则与来源元信息共用，避免字符串漂移。
	magpieDir           = ".config/magpie"
	partMagpieProviders = "magpie.providers"
	partMagpieSettings  = "magpie.settings"
	partMagpieKeys      = "magpie.keys"
	partMagpieLibrary   = "magpie.library"
	partMagpieMemory    = "magpie.memory"
	partMagpiePlugins   = "magpie.plugins"
	partMagpieLogins    = "magpie.logins"
	partMagpieSync      = "magpie.sync"
)

// rules 是显式白名单。src 相对用户主目录，dst 是快照内路径，part 是所属备份子项。
var rules = []sourceRule{
	{src: ".agents/skills", dst: "agents/skills", part: partAgentsSkills},

	// Claude Code：官方用户级目录内容。
	{src: ".claude/CLAUDE.md", dst: "claude/CLAUDE.md", part: "claude.config"},
	{src: ".claude/settings.json", dst: "claude/settings.json", part: "claude.config"},
	{src: ".claude/keybindings.json", dst: "claude/keybindings.json", part: "claude.config"},
	{src: ".claude/.credentials.json", dst: "claude/.credentials.json", part: "claude.config"},
	{src: ".claude/rules", dst: "claude/rules", part: "claude.config"},
	// hooks 脚本被 settings.json 的 hooks 段引用，丢了会留下指向空路径的配置。
	{src: ".claude/hooks", dst: "claude/hooks", part: "claude.config"},
	{src: ".claude/agent-memory", dst: "claude/agent-memory", part: "claude.memory"},
	{src: ".claude/agents", dst: "claude/agents", part: "claude.commands"},
	{src: ".claude/commands", dst: "claude/commands", part: "claude.commands"},
	{src: ".claude/output-styles", dst: "claude/output-styles", part: "claude.commands"},
	{src: ".claude/themes", dst: "claude/themes", part: "claude.commands"},
	{src: ".claude/skills", dst: "claude/skills", part: "claude.commands"},
	{src: ".claude/workflows", dst: "claude/workflows", part: "claude.commands"},

	// Codex：CODEX_HOME（默认 ~/.codex）。
	{src: ".codex/config.toml", dst: "codex/config.toml", part: partCodexConfig},
	{src: ".codex/auth.json", dst: "codex/auth.json", part: partCodexConfig},
	{src: ".codex/hooks.json", dst: "codex/hooks.json", part: partCodexConfig},
	{src: ".codex/AGENTS.md", dst: "codex/AGENTS.md", part: partCodexRules},
	{src: ".codex/AGENTS.override.md", dst: "codex/AGENTS.override.md", part: partCodexRules},
	{src: ".codex/rules", dst: "codex/rules", part: partCodexRules},
	{src: ".codex/agents", dst: "codex/agents", part: partCodexAgents},
	{src: ".codex/prompts", dst: "codex/prompts", part: partCodexAgents},
	// 本地记忆可能是 memories/（v1）或 memories_v2/（新装默认）。
	{src: ".codex/memories", dst: "codex/memories", part: partCodexMemory},
	{src: ".codex/memories_v2", dst: "codex/memories_v2", part: partCodexMemory},

	// Hermes：配置、凭据、技能、定时任务与长期记忆。
	{src: ".hermes/config.yaml", dst: "hermes/config.yaml", part: "hermes.config"},
	{src: ".hermes/.env", dst: "hermes/.env", part: "hermes.config"},
	{src: ".hermes/auth.json", dst: "hermes/auth.json", part: "hermes.config"},
	{src: ".hermes/SOUL.md", dst: "hermes/SOUL.md", part: "hermes.config"},
	{src: ".hermes/skills", dst: "hermes/skills", part: "hermes.config"},
	{src: ".hermes/cron", dst: "hermes/cron", part: "hermes.config"},
	{src: ".hermes/profiles", dst: "hermes/profiles", part: "hermes.config"},
	{src: ".hermes/memories", dst: "hermes/memories", part: "hermes.memory"},

	// OpenCode：~/.config/opencode/（OPENCODE_CONFIG_DIR 可改写）。
	{src: ".config/opencode/opencode.json", dst: "opencode/opencode.json", part: partOpenCodeConfig},
	{src: ".config/opencode/opencode.jsonc", dst: "opencode/opencode.jsonc", part: partOpenCodeConfig},
	{src: ".config/opencode/cli.json", dst: "opencode/cli.json", part: partOpenCodeConfig},
	{src: ".config/opencode/service.json", dst: "opencode/service.json", part: partOpenCodeConfig},
	{src: ".config/opencode/AGENTS.md", dst: "opencode/AGENTS.md", part: partOpenCodeRules},
	// 单数与复数两种目录名都被官方发现逻辑读取。
	{src: ".config/opencode/agent", dst: "opencode/agent", part: partOpenCodeRules},
	{src: ".config/opencode/agents", dst: "opencode/agents", part: partOpenCodeRules},
	{src: ".config/opencode/command", dst: "opencode/command", part: partOpenCodeCommands},
	{src: ".config/opencode/commands", dst: "opencode/commands", part: partOpenCodeCommands},
	{src: ".config/opencode/mode", dst: "opencode/mode", part: partOpenCodeCommands},
	{src: ".config/opencode/modes", dst: "opencode/modes", part: partOpenCodeCommands},
	{src: ".config/opencode/skill", dst: "opencode/skill", part: partOpenCodeCommands},
	{src: ".config/opencode/skills", dst: "opencode/skills", part: partOpenCodeCommands},
	{src: ".config/opencode/themes", dst: "opencode/themes", part: partOpenCodeThemes},

	// ZCode：~/.zcode/（storage.dir 默认值）。
	{src: ".zcode/AGENTS.md", dst: "zcode/AGENTS.md", part: "zcode.config"},
	{src: ".zcode/cli/config.json", dst: "zcode/cli/config.json", part: "zcode.config"},
	{src: ".zcode/v2/config.json", dst: "zcode/v2/config.json", part: "zcode.config"},
	{src: ".zcode/v2/provider_config.json", dst: "zcode/v2/provider_config.json", part: "zcode.config"},
	{src: ".zcode/v2/credentials.json", dst: "zcode/v2/credentials.json", part: "zcode.config"},
	{src: ".zcode/skills", dst: "zcode/skills", part: "zcode.config"},

	// WorkBuddy：~/.workbuddy/ 的用户级配置、记忆与扩展。
	{src: ".workbuddy/mcp.json", dst: "workbuddy/mcp.json", part: "workbuddy.config"},
	{src: ".workbuddy/.mcp.json", dst: "workbuddy/mcp.json", part: "workbuddy.config"},
	{src: ".workbuddy/settings.json", dst: "workbuddy/settings.json", part: "workbuddy.config"},
	{src: ".workbuddy/skills", dst: "workbuddy/skills", part: "workbuddy.config"},
	{src: ".workbuddy/experts", dst: "workbuddy/experts", part: "workbuddy.config"},
	// 团队只收配置（teams/<名>/config.json），成员间对话记录由全局排除规则跳过。
	{src: ".workbuddy/teams", dst: "workbuddy/teams", part: "workbuddy.config"},
	{src: ".workbuddy/automations", dst: "workbuddy/automations", part: "workbuddy.config"},
	{src: ".workbuddy/SOUL.md", dst: "workbuddy/SOUL.md", part: "workbuddy.memory"},
	{src: ".workbuddy/MEMORY.md", dst: "workbuddy/MEMORY.md", part: "workbuddy.memory"},
	{src: ".workbuddy/USER.md", dst: "workbuddy/USER.md", part: "workbuddy.memory"},
	{src: ".workbuddy/IDENTITY.md", dst: "workbuddy/IDENTITY.md", part: "workbuddy.memory"},
	{src: ".workbuddy/AGENTS.md", dst: "workbuddy/AGENTS.md", part: "workbuddy.memory"},
	{src: ".workbuddy/memory", dst: "workbuddy/memory", part: "workbuddy.memory"},

	// Copilot CLI：~/.copilot/ 的用户可编辑配置与扩展。
	{src: ".copilot/settings.json", dst: "copilot/settings.json", part: "copilot.config"},
	{src: ".copilot/config.json", dst: "copilot/config.json", part: "copilot.config"},
	{src: ".copilot/copilot-instructions.md", dst: "copilot/copilot-instructions.md", part: "copilot.config"},
	{src: ".copilot/lsp-config.json", dst: "copilot/lsp-config.json", part: "copilot.config"},
	{src: ".copilot/mcp-config.json", dst: "copilot/mcp-config.json", part: "copilot.config"},
	{src: ".copilot/providers.json", dst: "copilot/providers.json", part: "copilot.config"},
	{src: ".copilot/instructions", dst: "copilot/instructions", part: "copilot.config"},
	{src: ".copilot/agents", dst: "copilot/agents", part: "copilot.config"},
	{src: ".copilot/skills", dst: "copilot/skills", part: "copilot.config"},
	{src: ".copilot/hooks", dst: "copilot/hooks", part: "copilot.config"},

	// CodeBuddy：~/.codebuddy/ 的设置、规则、技能与插件。
	{src: ".codebuddy/settings.json", dst: "codebuddy/settings.json", part: "codebuddy.config"},
	{src: ".codebuddy/settings.local.json", dst: "codebuddy/settings.local.json", part: "codebuddy.config"},
	{src: ".codebuddy/CODEBUDDY.md", dst: "codebuddy/CODEBUDDY.md", part: "codebuddy.config"},
	{src: ".codebuddy/mcp.json", dst: "codebuddy/mcp.json", part: "codebuddy.config"},
	{src: ".codebuddy/statusline-command.sh", dst: "codebuddy/statusline-command.sh", part: "codebuddy.config"},
	{src: ".codebuddy/agents", dst: "codebuddy/agents", part: "codebuddy.config"},
	{src: ".codebuddy/rules", dst: "codebuddy/rules", part: "codebuddy.config"},
	{src: ".codebuddy/skills", dst: "codebuddy/skills", part: "codebuddy.config"},
	{src: ".codebuddy/channels", dst: "codebuddy/channels", part: "codebuddy.config"},

	{src: ".claude.json", dst: "claude.json", part: "claude.config"},
	{src: ".mcp.json", dst: "mcp.json", part: "misc.global"},
	{src: ".gitconfig", dst: "gitconfig", part: "misc.global"},
	{src: ".npmrc", dst: "npmrc", part: "misc.global"},
	{src: ".config/git/config", dst: "git/config", part: "misc.global"},
	{src: ".config/git/ignore", dst: "git/ignore", part: "misc.global"},

	// CC Switch：数据库由 ccswitch.Export 单独导出；这里只收设备设置、登录凭据与技能主副本。
	{src: ".cc-switch/settings.json", dst: "cc-switch/settings.json", part: "ccswitch.config"},
	{src: ".cc-switch/codex-login-stash.json", dst: "cc-switch/codex-login-stash.json", part: "ccswitch.config"},
	{src: ".cc-switch/copilot_auth.json", dst: "cc-switch/copilot_auth.json", part: "ccswitch.config"},
	{src: ".cc-switch/codex_oauth_auth.json", dst: "cc-switch/codex_oauth_auth.json", part: "ccswitch.config"},
	{src: ".cc-switch/xai_oauth_auth.json", dst: "cc-switch/xai_oauth_auth.json", part: "ccswitch.config"},
	{src: ".cc-switch/skills", dst: "cc-switch/skills", part: "ccswitch.config"},

	{src: "AppData/Roaming/Code/User/settings.json", dst: "vscode/settings.json", part: "vscode.config"},
	{src: "AppData/Roaming/Code/User/keybindings.json", dst: "vscode/keybindings.json", part: "vscode.config"},
	{src: "AppData/Roaming/Code/User/mcp.json", dst: "vscode/mcp.json", part: "vscode.config"},
	{src: "AppData/Roaming/Code/User/snippets", dst: "vscode/snippets", part: "vscode.config"},

	// VS Code Insiders 是独立安装，用户目录与稳定版分开。
	{src: "AppData/Roaming/Code - Insiders/User/settings.json", dst: "vscode-insiders/settings.json", part: "vscode.config"},
	{src: "AppData/Roaming/Code - Insiders/User/keybindings.json", dst: "vscode-insiders/keybindings.json", part: "vscode.config"},
	{src: "AppData/Roaming/Code - Insiders/User/mcp.json", dst: "vscode-insiders/mcp.json", part: "vscode.config"},
	{src: "AppData/Roaming/Code - Insiders/User/snippets", dst: "vscode-insiders/snippets", part: "vscode.config"},

	// Claude Desktop（桌面版）的 MCP 配置与 Claude Code 是两套文件。
	{src: "AppData/Roaming/Claude/claude_desktop_config.json", dst: "claude-desktop/claude_desktop_config.json", part: "claudedesktop.config"},

	// Grok Build TUI（原 Cursor CLI，2026-12 更名）：用户级配置在 ~/.grok/。
	{src: ".grok/config.toml", dst: "grok/config.toml", part: "grok.config"},
	{src: ".grok/pager.toml", dst: "grok/pager.toml", part: "grok.config"},
	{src: ".grok/sandbox.toml", dst: "grok/sandbox.toml", part: "grok.config"},
	{src: ".grok/auth.json", dst: "grok/auth.json", part: "grok.config"},
	{src: ".grok/lsp.json", dst: "grok/lsp.json", part: "grok.config"},
	{src: ".grok/trusted_folders.toml", dst: "grok/trusted_folders.toml", part: "grok.config"},
	{src: ".grok/rules", dst: "grok/rules", part: "grok.config"},
	{src: ".grok/memory", dst: "grok/memory", part: "grok.config"},
	{src: ".grok/skills", dst: "grok/skills", part: "grok.config"},
	{src: ".grok/agents", dst: "grok/agents", part: "grok.config"},
	{src: ".grok/personas", dst: "grok/personas", part: "grok.config"},
	{src: ".grok/roles", dst: "grok/roles", part: "grok.config"},
	{src: ".grok/workflows", dst: "grok/workflows", part: "grok.config"},
	{src: ".grok/hooks", dst: "grok/hooks", part: "grok.config"},

	// Gemini CLI：~/.gemini/。
	{src: ".gemini/settings.json", dst: "gemini/settings.json", part: "gemini.config"},
	{src: ".gemini/GEMINI.md", dst: "gemini/GEMINI.md", part: "gemini.config"},
	{src: ".gemini/.env", dst: "gemini/.env", part: "gemini.config"},
	{src: ".gemini/trustedFolders.json", dst: "gemini/trustedFolders.json", part: "gemini.config"},
	{src: ".gemini/oauth_creds.json", dst: "gemini/oauth_creds.json", part: "gemini.config"},
	{src: ".gemini/gemini-credentials.json", dst: "gemini/gemini-credentials.json", part: "gemini.config"},
	{src: ".gemini/commands", dst: "gemini/commands", part: "gemini.config"},
	{src: ".gemini/skills", dst: "gemini/skills", part: "gemini.config"},
	{src: ".gemini/agents", dst: "gemini/agents", part: "gemini.config"},
	{src: ".gemini/policies", dst: "gemini/policies", part: "gemini.config"},

	// Antigravity 与 Gemini CLI 共用 ~/.gemini/ 但文件互不重叠；
	// 会话与缓存（history/、antigravity/、cache/、state.json）不属于配置，不收。
	{src: ".gemini/antigravity-cli/settings.json", dst: "antigravity/antigravity-cli/settings.json", part: "agy.config"},
	{src: ".gemini/antigravity-cli/keybindings.json", dst: "antigravity/antigravity-cli/keybindings.json", part: "agy.config"},
	{src: ".gemini/antigravity-cli/skills", dst: "antigravity/antigravity-cli/skills", part: "agy.config"},
	{src: ".gemini/config/mcp_config.json", dst: "antigravity/config/mcp_config.json", part: "agy.config"},
	{src: ".gemini/config/hooks.json", dst: "antigravity/config/hooks.json", part: "agy.config"},
	{src: ".gemini/config/skills.json", dst: "antigravity/config/skills.json", part: "agy.config"},
	{src: ".gemini/config/rules.json", dst: "antigravity/config/rules.json", part: "agy.config"},
	{src: ".gemini/config/agents.json", dst: "antigravity/config/agents.json", part: "agy.config"},
	{src: ".gemini/config/rules", dst: "antigravity/config/rules", part: "agy.config"},
	{src: ".gemini/config/skills", dst: "antigravity/config/skills", part: "agy.config"},
	{src: ".gemini/config/agents", dst: "antigravity/config/agents", part: "agy.config"},
	{src: ".gemini/AGENTS.md", dst: "antigravity/AGENTS.md", part: "agy.config"},

	// Qoder CLI CN：用户级目录 ~/.qoder-cn（可用 QODERCN_CONFIG_DIR 改写）。
	{src: ".qoder-cn/settings.json", dst: "qoder/settings.json", part: "qoder.config"},
	{src: ".qoder-cn/AGENTS.md", dst: "qoder/AGENTS.md", part: "qoder.config"},
	{src: ".qoder-cn/rules", dst: "qoder/rules", part: "qoder.config"},
	{src: ".qoder-cn/commands", dst: "qoder/commands", part: "qoder.extensions"},
	{src: ".qoder-cn/agents", dst: "qoder/agents", part: "qoder.extensions"},
	{src: ".qoder-cn/skills", dst: "qoder/skills", part: "qoder.extensions"},
	{src: ".qoder-cn/output-styles", dst: "qoder/output-styles", part: "qoder.extensions"},
	{src: ".qoder-cn/workflows", dst: "qoder/workflows", part: "qoder.extensions"},
	{src: ".qoder-cn/memory", dst: "qoder/memory", part: "qoder.memory"},

	// OpenClaw：全局配置、凭据、Agent 工作区与技能；
	// agents/ 内的 SQLite 与会话、logs 由排除规则跳过，不整目录备份。
	{src: ".openclaw/openclaw.json", dst: "openclaw/openclaw.json", part: "openclaw.config"},
	{src: ".openclaw/secrets.json", dst: "openclaw/secrets.json", part: "openclaw.config"},
	{src: ".openclaw/credentials", dst: "openclaw/credentials", part: "openclaw.config"},
	{src: ".openclaw/workspace", dst: "openclaw/workspace", part: "openclaw.config"},
	{src: ".openclaw/skills", dst: "openclaw/skills", part: "openclaw.config"},

	// Pi：agent 目录（PI_CODING_AGENT_DIR 可改写）。
	{src: ".pi/agent/settings.json", dst: "pi/settings.json", part: "pi.config"},
	{src: ".pi/agent/keybindings.json", dst: "pi/keybindings.json", part: "pi.config"},
	{src: ".pi/agent/mcp.json", dst: "pi/mcp.json", part: "pi.config"},
	{src: ".pi/agent/models.json", dst: "pi/models.json", part: "pi.config"},
	{src: ".pi/agent/auth.json", dst: "pi/auth.json", part: "pi.config"},
	{src: ".pi/agent/AGENTS.md", dst: "pi/AGENTS.md", part: "pi.config"},
	{src: ".pi/agent/AGENTS.override.md", dst: "pi/AGENTS.override.md", part: "pi.config"},
	{src: ".pi/agent/CLAUDE.md", dst: "pi/CLAUDE.md", part: "pi.config"},
	{src: ".pi/agent/SYSTEM.md", dst: "pi/SYSTEM.md", part: "pi.config"},
	{src: ".pi/agent/APPEND_SYSTEM.md", dst: "pi/APPEND_SYSTEM.md", part: "pi.config"},
	{src: ".pi/agent/skills", dst: "pi/skills", part: "pi.config"},
	{src: ".pi/agent/prompts", dst: "pi/prompts", part: "pi.config"},
	{src: ".pi/agent/themes", dst: "pi/themes", part: "pi.config"},

	// Oh My Pi：用户级目录 ~/.omp/agent（含 profile 时为 ~/.omp/profiles/<名>/agent）。
	{src: ".omp/agent/config.yml", dst: "omp/config.yml", part: "omp.config"},
	{src: ".omp/agent/config.yaml", dst: "omp/config.yaml", part: "omp.config"},
	{src: ".omp/agent/models.yml", dst: "omp/models.yml", part: "omp.config"},
	{src: ".omp/agent/models.yaml", dst: "omp/models.yaml", part: "omp.config"},
	{src: ".omp/agent/mcp.json", dst: "omp/mcp.json", part: "omp.config"},
	{src: ".omp/agent/.mcp.json", dst: "omp/mcp.json", part: "omp.config"},
	{src: ".omp/agent/AGENTS.md", dst: "omp/AGENTS.md", part: "omp.rules"},
	{src: ".omp/agent/SYSTEM.md", dst: "omp/SYSTEM.md", part: "omp.rules"},
	{src: ".omp/agent/RULES.md", dst: "omp/RULES.md", part: "omp.rules"},
	{src: ".omp/agent/commands", dst: "omp/commands", part: "omp.rules"},
	{src: ".omp/agent/prompts", dst: "omp/prompts", part: "omp.rules"},
	{src: ".omp/agent/rules", dst: "omp/rules", part: "omp.rules"},
	{src: ".omp/agent/hooks", dst: "omp/hooks", part: "omp.rules"},
	{src: ".omp/agent/tools", dst: "omp/tools", part: "omp.rules"},
	{src: ".omp/agent/agents", dst: "omp/agents", part: "omp.rules"},
	{src: ".omp/agent/instructions", dst: "omp/instructions", part: "omp.rules"},
	{src: ".omp/agent/skills", dst: "omp/skills", part: "omp.rules"},
	// omp 的 profile 是独立目录（~/.omp/profiles/<名>/agent），与默认 profile 分开。
	{src: ".omp/profiles", dst: "omp-profiles", part: "omp.config"},

	// DSH Harness：harness home（DSH_HOME 可改写）。
	{src: ".dsh/.credentials.yaml", dst: "dsh/credentials.yaml", part: "dsh.config"},
	{src: ".dsh/settings.yaml", dst: "dsh/settings.yaml", part: "dsh.config"},
	{src: ".dsh/.env", dst: "dsh/.env", part: "dsh.config"},
	{src: ".dsh/AGENTS.md", dst: "dsh/AGENTS.md", part: "dsh.config"},
	{src: ".dsh/skills", dst: "dsh/skills", part: "dsh.config"},
	{src: ".dsh/profiles", dst: "dsh/profiles", part: "dsh.config"},

	// Magpie：~/.config/magpie/。只收配置、凭据与记忆；用量、额度、图标、
	// 请求日志、MCP 工具元数据缓存（mcp-hub-servers.json）、自动备份文件与其他运行状态都不进快照。
	{src: magpieDir + "/providers.json", dst: "magpie/providers.json", part: partMagpieProviders},
	{src: magpieDir + "/settings.json", dst: "magpie/settings.json", part: partMagpieSettings},
	{src: magpieDir + "/profiles.json", dst: "magpie/profiles.json", part: partMagpieSettings},
	// 网关密钥与按账号分组的密钥，官方备份同样纳入。
	{src: magpieDir + "/caller-keys.json", dst: "magpie/caller-keys.json", part: partMagpieKeys},
	{src: magpieDir + "/account-groups.json", dst: "magpie/account-groups.json", part: partMagpieKeys},
	{src: magpieDir + "/library.json", dst: "magpie/library.json", part: partMagpieLibrary},
	// 资源库目录里有指令正文、技能与用户导入的资源库插件；
	// 顶层 plugins 是资源库内容，覆盖全局对 IDE 安装类 plugins 目录的排除；
	// .downloads / .installing / plugin-native.json 是 Magpie 资源库的运行缓存与状态，不进备份。
	{src: magpieDir + "/library", dst: "magpie/library", part: partMagpieLibrary,
		keepRootDirNames: []string{"plugins"},
		excludeDirNames:  []string{".downloads", ".installing"},
		excludeFileNames: []string{"plugin-native.json"}},
	// 记忆是所有 Agent 共用的事实与索引，官方备份同样携带。
	{src: magpieDir + "/memory", dst: "magpie/memory", part: partMagpieMemory},
	{src: magpieDir + "/plugins.json", dst: "magpie/plugins.json", part: partMagpiePlugins},
	{src: magpieDir + "/plugins.yml", dst: "magpie/plugins.yml", part: partMagpiePlugins},
	{src: magpieDir + "/logins.json", dst: "magpie/logins.json", part: partMagpieLogins},
	{src: magpieDir + "/plugin-auth.json", dst: "magpie/plugin-auth.json", part: partMagpieLogins},
	{src: magpieDir + "/sync.json", dst: "magpie/sync.json", part: partMagpieSync},
	{src: magpieDir + "/autobackup.json", dst: "magpie/autobackup.json", part: partMagpieSync},

	// SSH：整目录递归，私钥、公钥、config 与 known_hosts 一并纳入。
	{src: ".ssh", dst: "ssh", part: partSSH},
}

// CollectedFile 是一个待备份文件：来源绝对路径与快照内相对路径。
type CollectedFile struct {
	Abs  string
	Snap string
}

// CollectResult 是收集结果：待打包的文件。
type CollectResult struct {
	Files []CollectedFile
}

// Collect 遍历白名单，返回所有存在文件。排除项与未安装的 IDE 条目静默忽略。
// 等价于 CollectSelected(home, nil)。
func Collect(home string) ([]CollectedFile, error) {
	res, err := CollectSelected(home, nil)
	if err != nil {
		return nil, err
	}
	return res.Files, nil
}

// CollectWithMode 按技能管理模式遍历白名单收集文件。
func CollectWithMode(home string, mode toolmode.Mode) ([]CollectedFile, error) {
	res, err := CollectSelectedWithMode(home, nil, mode)
	if err != nil {
		return nil, err
	}
	return res.Files, nil
}

// CollectSelected 按 selection（part ID -> 是否纳入）过滤白名单后收集文件。
// selection 为 nil 或缺 key 时该子项纳入；显式 false 才排除。
// 默认按通用模式收集。
func CollectSelected(home string, selection map[string]bool) (*CollectResult, error) {
	return CollectSelectedWithMode(home, selection, toolmode.ModeNone)
}

// CollectSelectedWithMode 按技能管理模式收集文件并应用子项选择。
// 链接、junction 等非常规条目一律跳过，不再记录或恢复。
func CollectSelectedWithMode(home string, selection map[string]bool, mode toolmode.Mode) (*CollectResult, error) {
	mode = toolmode.Normalize(mode)
	if err := conflictError(mode); err != nil {
		return nil, err
	}
	c := &collector{
		home:      home,
		selection: selection,
		mode:      mode,
		// 技能内的字体/图片体积最大，未勾选「技能资源」时跳过。
		skipAssets: !Selected(selection, "agents.assets"),
		seen:       make(map[string]bool),
	}
	for _, collect := range []func() error{c.fromRules, c.memoryFallback, c.personalDirs} {
		if err := collect(); err != nil {
			return nil, err
		}
	}
	sort.Slice(c.files, func(i, j int) bool { return c.files[i].Snap < c.files[j].Snap })
	return &CollectResult{Files: c.files}, nil
}

// collector 承载一次收集过程的共享状态：主目录、选择、模式、去重集合与产出。
type collector struct {
	home       string
	selection  map[string]bool
	mode       toolmode.Mode
	skipAssets bool
	seen       map[string]bool
	files      []CollectedFile
}

func (c *collector) addFile(abs, snap string) {
	if c.seen[snap] {
		return
	}
	c.seen[snap] = true
	c.files = append(c.files, CollectedFile{Abs: abs, Snap: snap})
}

// conflictError 让直接调用收集器时也能拦截双装冲突，与界面和服务层保持一致。
func conflictError(mode toolmode.Mode) error {
	if toolmode.Normalize(mode) == toolmode.ModeConflict {
		return toolmode.ErrConflict
	}
	return nil
}

// skip 报告遍历到的文件名是否属于不该进入快照的内容。
func (c *collector) skip(name, part string) bool {
	if excludedFiles[name] || isJunkFile(name) || isStateFile(name) {
		return true
	}
	if excludedNames[name] {
		return true
	}
	return skipSkillAsset(c.skipAssets, part, name)
}

// excludedPath 报告相对主目录的路径是否有任何一段命中排除目录名。
// 用于白名单入口本身：即使有人写了 {src: ".x/plugins"}，也不会整体收进快照。
func excludedPath(rel string) bool {
	for _, seg := range strings.Split(filepath.ToSlash(rel), "/") {
		if excludedNames[seg] {
			return true
		}
	}
	return false
}

// fromRules 按白名单逐条收集。
func (c *collector) fromRules() error {
	for _, rule := range rules {
		if !Selected(c.selection, rule.part) || excludedPartInMode(c.mode, rule.part) {
			continue
		}
		if excludedPath(rule.src) {
			continue
		}
		src := filepath.Join(c.home, filepath.FromSlash(rule.src))
		info, err := os.Lstat(src)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return err
		}
		// 链接、junction 等非常规条目一律跳过：不收集、不跟随、不读取内容。
		if isSpecialMode(info.Mode()) {
			continue
		}
		if !info.IsDir() {
			c.addFile(src, rule.dst)
			continue
		}
		if err := c.walkDir(src, rule); err != nil {
			return err
		}
	}
	return nil
}

// walkDir 递归收集 root 下的普通文件，快照路径以 rule.dst 为前缀。
func (c *collector) walkDir(root string, rule sourceRule) error {
	return filepath.WalkDir(root, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if path == root {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		name := d.Name()
		if d.IsDir() {
			if rule.skipsDir(rel, name) {
				return filepath.SkipDir
			}
			return nil
		}
		if isLockFile(path, name) {
			return nil
		}
		if rule.skipsFile(name) || c.skip(name, rule.part) {
			return nil
		}
		snap := rule.dst + "/" + filepath.ToSlash(rel)
		// 链接（含 Windows 目录 junction）不收集也不跟随，避免把链接当普通文件误读。
		if isSpecialEntry(d) {
			return nil
		}
		c.addFile(path, snap)
		return nil
	})
}

// skipsDir 报告规则遍历中的目录是否应整体跳过；相对根路径的顶层保留目录可覆盖全局排除名单。
func (r sourceRule) skipsDir(rel, name string) bool {
	if strings.HasSuffix(name, ".lock") || slices.Contains(r.excludeDirNames, name) {
		return true
	}
	if !excludedNames[name] {
		return false
	}
	return !(rel == name && slices.Contains(r.keepRootDirNames, name))
}

// skipsFile 报告文件名是否属于该规则额外排除的文件。
func (r sourceRule) skipsFile(name string) bool {
	return slices.Contains(r.excludeFileNames, name)
}

// personalDirs 把 .workbuddy/user-*-personal 目录下的文件纳入快照（workbuddy.memory 子项）。
func (c *collector) personalDirs() error {
	if !Selected(c.selection, "workbuddy.memory") {
		return nil
	}
	matches, err := filepath.Glob(filepath.Join(c.home, ".workbuddy", "user-*-personal"))
	if err != nil {
		return err
	}
	for _, dir := range matches {
		info, err := os.Stat(dir)
		if err != nil || !info.IsDir() {
			continue
		}
		err = filepath.WalkDir(dir, func(path string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if d.IsDir() {
				// 与 fromRules、memoryFallback 一致：命中排除目录名时整棵子树跳过，
				// 否则 plugins/ 之类只靠文件名判断是拦不住的。
				if excludedNames[d.Name()] {
					return filepath.SkipDir
				}
				return nil
			}
			if c.skip(d.Name(), "workbuddy.memory") {
				return nil
			}
			rel, err := filepath.Rel(dir, path)
			if err != nil {
				return err
			}
			snap := "workbuddy/personal/" + filepath.ToSlash(rel)
			if isSpecialEntry(d) {
				return nil
			}
			c.addFile(path, snap)
			return nil
		})
		if err != nil {
			return err
		}
	}
	return nil
}

// memoryFallbackDirs 是只靠"记忆目录遍历"补充文件的父目录及其所属子项。
// 这些目录下只收 memory/、memories/ 目录内容与记忆类文件名，不收会话记录等状态文件。
// snapPrefix 非空时按该快照路径前缀落盘（用于目录名与显示名不一致的来源，如 .qoder-cn）。
var memoryFallbackDirs = []struct {
	path       string
	part       string
	snapPrefix string
}{
	{".claude/projects", "claude.memory", ""},
	{".zcode/cli/memories", "zcode.memory", ""},
	{".qoder-cn/projects", "qoder.memory", "qoder/projects"},
	{".agents/skills", partAgentsSkills, ""},
}

// memoryFallback 在白名单涉及的父目录树下补入记忆类文件：
// 任意层级的记忆类文件名（MEMORY.md 等），以及 memory/、memories/ 目录下的全部文件。
// 只认这两类，避免把会话记录、todo、统计缓存这类非配置带进快照。
// 每个父目录归属一个 part，随选择过滤。
func (c *collector) memoryFallback() error {
	for _, pd := range memoryFallbackDirs {
		if !Selected(c.selection, pd.part) || excludedPartInMode(c.mode, pd.part) {
			continue
		}
		root := filepath.Join(c.home, filepath.FromSlash(pd.path))
		if _, err := os.Stat(root); err != nil {
			continue
		}
		err := filepath.WalkDir(root, func(path string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if d.IsDir() {
				if excludedNames[d.Name()] {
					return filepath.SkipDir
				}
				return nil
			}
			if excludedFiles[d.Name()] || isJunkFile(d.Name()) || isStateFile(d.Name()) {
				return nil
			}
			if !memoryNames[d.Name()] && !inMemoryDir(root, path) {
				return nil
			}
			if skipSkillAsset(c.skipAssets, pd.part, d.Name()) {
				return nil
			}
			var snap string
			if pd.snapPrefix != "" {
				rel, err := filepath.Rel(root, path)
				if err != nil {
					return err
				}
				snap = pd.snapPrefix + "/" + filepath.ToSlash(rel)
			} else {
				var err error
				snap, err = snapshotPath(c.home, path)
				if err != nil {
					return err
				}
			}
			if isSpecialEntry(d) {
				return nil
			}
			c.addFile(path, snap)
			return nil
		})
		if err != nil {
			return err
		}
	}
	return nil
}

// inMemoryDir 报告 path 是否位于 root 之下某个 memory/ | memories/ 目录内。
func inMemoryDir(root, path string) bool {
	rel, err := filepath.Rel(root, filepath.Dir(path))
	if err != nil {
		return false
	}
	for _, seg := range strings.Split(filepath.ToSlash(rel), "/") {
		if seg == "memory" || seg == "memories" || seg == "agent-memory" {
			return true
		}
	}
	return false
}
