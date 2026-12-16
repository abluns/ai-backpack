package backup

import (
	"os"
	"path/filepath"

	"github.com/abluns/ai-backpack/internal/toolmode"
)

// 本包把白名单组织为"来源（Source）→ 子项（Part）"两级结构：
// 来源是用户能理解的一个 IDE/工具，子项是该来源内可单独取舍的一类内容。
// CollectSelected 按 part ID 过滤；selection 为 nil 或缺 key 时视为选中，
// 用户取消勾选才显式存 false。

// PartInfo 是来源下的一个可勾选子项。
type PartInfo struct {
	ID    string
	Title string
	Found bool // 本机检测到对应路径
}

// SourceInfo 是一个可备份来源，供界面渲染多选框。
type SourceInfo struct {
	ID    string
	Title string
	Desc  string
	Found bool
	Parts []PartInfo
}

// sourceMeta 是来源的界面元信息；part 标题与之配套。
type sourceMeta struct {
	id            string
	title         string
	desc          string
	parts         map[string]string // part ID -> 标题
	excludedModes []toolmode.Mode   // 这些技能管理模式下不展示也不收集该来源
}

// sources 是来源元信息，顺序即界面显示顺序：高频工具优先，
// 多子项来源紧随其后，其余单子项来源按常用程度排列。
var sources = []sourceMeta{
	{
		id: "claude", title: "Claude Code (~/.claude)", desc: "全局配置、规则、命令、技能与项目记忆",
		parts: map[string]string{
			"claude.config":   "配置与凭据（CLAUDE.md、settings.json、rules、hooks）",
			"claude.commands": "命令与资源（agents、commands、themes、skills、workflows）",
			"claude.memory":   "项目记忆（projects/*/memory、agent-memory）",
		},
	},
	{
		id: "codex", title: "Codex (~/.codex)", desc: "配置、规则、代理、提示词、凭据与记忆",
		parts: map[string]string{
			partCodexConfig: "配置与凭据（config.toml、auth.json、hooks.json）",
			partCodexRules:  "规则与指令（AGENTS.md、AGENTS.override.md、rules）",
			partCodexAgents: "代理与提示词（agents、prompts）",
			partCodexMemory: "本地记忆（memories、memories_v2）",
		},
	},
	{
		id: "opencode", title: "OpenCode (~/.config/opencode)", desc: "配置、代理、命令、技能与主题",
		parts: map[string]string{
			partOpenCodeConfig:   "配置与客户端（opencode.json、opencode.jsonc、cli.json、service.json）",
			partOpenCodeRules:    "指令与代理（AGENTS.md、agent、agents）",
			partOpenCodeCommands: "命令、模式与技能（command、commands、mode、modes、skill、skills）",
			partOpenCodeThemes:   "主题（themes）",
		},
	},
	{
		id: "magpie", title: "Magpie (~/.config/magpie)", desc: "供应商、设置、资源库、记忆与插件",
		parts: map[string]string{
			partMagpieProviders: "供应商与路由组（providers.json，含 API Key）",
			partMagpieSettings:  "应用设置与配置档（settings.json、profiles.json）",
			partMagpieKeys:      "网关密钥与账号分组（caller-keys.json、account-groups.json）",
			partMagpieLibrary:   "资源库（library.json、指令与技能）",
			partMagpieMemory:    "记忆（memory/ 的事实与索引）",
			partMagpiePlugins:   "插件（plugins.json、plugins.yml）",
			partMagpieLogins:    "登录凭据（logins.json、plugin-auth.json）",
			partMagpieSync:      "同步与自动备份（sync.json、autobackup.json）",
		},
	},
	{
		id: "ccswitch", title: "CC Switch (~/.cc-switch)", desc: "设备设置、登录凭据、技能与配置表",
		parts:         map[string]string{"ccswitch.config": "配置与凭据（settings.json、登录凭据、skills；配置表单独导出）"},
		excludedModes: []toolmode.Mode{toolmode.ModeMagpie},
	},
	{
		id: "agents", title: "Skills 技能库 (~/.agents/skills)", desc: "跨工具共享的技能文件",
		parts: map[string]string{
			partAgentsSkills: "技能文件（SKILL.md）",
			"agents.assets":  "技能素材（字体与图片）",
		},
		excludedModes: []toolmode.Mode{toolmode.ModeMagpie},
	},
	{
		id: "workbuddy", title: "WorkBuddy (~/.workbuddy)", desc: "设置、MCP、记忆、技能与团队",
		parts: map[string]string{
			"workbuddy.config": "设置与文件（settings.json、mcp.json、skills、experts、teams、automations）",
			"workbuddy.memory": "记忆与个人目录（SOUL.md、MEMORY.md、user-*-personal）",
		},
	},
	{
		id: "qoder", title: "Qoder CLI (~/.qoder-cn)", desc: "全局配置、规则、命令、技能与记忆",
		parts: map[string]string{
			"qoder.config":     "配置与规则（settings.json、AGENTS.md、rules）",
			"qoder.extensions": "命令与资源（commands、agents、skills、output-styles、workflows）",
			"qoder.memory":     "项目记忆（projects/*/memory）",
		},
	},
	{
		id: "hermes", title: "Hermes (~/.hermes)", desc: "配置、凭据、技能、定时任务与长期记忆",
		parts: map[string]string{
			"hermes.config": "配置与文件（config.yaml、.env、auth.json、skills、cron、profiles）",
			"hermes.memory": "长期记忆（memories）",
		},
	},
	{
		id: "zcode", title: "ZCode (~/.zcode)", desc: "CLI 与 provider 配置、技能与项目记忆",
		parts: map[string]string{
			"zcode.config": "配置与技能（cli/config.json、v2/config.json、provider_config.json、credentials.json、skills）",
			"zcode.memory": "项目记忆（cli/memories）",
		},
	},
	{
		id: "omp", title: "Oh My Pi (~/.omp/agent)", desc: "配置、MCP、规则、技能与 profile",
		parts: map[string]string{
			"omp.config": "配置与文件（config.yml、models.yml、mcp.json、profiles）",
			"omp.rules":  "规则与命令（AGENTS.md、RULES.md、commands、prompts、rules、skills）",
		},
	},
	{
		id: "gemini", title: "Gemini CLI (~/.gemini)", desc: "配置、环境变量、策略与凭据",
		parts: map[string]string{"gemini.config": "配置与文件（settings.json、GEMINI.md、.env、commands、skills、agents、policies）"},
	},
	{
		id: "grok", title: "Grok Build (~/.grok)", desc: "配置、凭据、规则、技能与工作流",
		parts: map[string]string{"grok.config": "配置与文件（config.toml、pager.toml、sandbox.toml、auth.json、rules、skills、agents、hooks）"},
	},
	{
		id: "copilot", title: "Copilot CLI (~/.copilot)", desc: "设置、指令、MCP 与技能",
		parts: map[string]string{"copilot.config": "配置与文件（settings.json、instructions、skills）"},
	},
	{
		id: "codebuddy", title: "CodeBuddy (~/.codebuddy)", desc: "设置、指令、规则、MCP 与技能",
		parts: map[string]string{"codebuddy.config": "配置与文件（settings.json、CODEBUDDY.md、rules、skills）"},
	},
	{
		id: "claudedesktop", title: "Claude Desktop (~/AppData/Roaming/Claude)", desc: "桌面版 MCP 配置",
		parts: map[string]string{"claudedesktop.config": "MCP 配置（claude_desktop_config.json）"},
	},
	{
		id: "vscode", title: "VS Code (~/AppData/Roaming/Code/User)", desc: "用户设置、快捷键、代码片段与 MCP",
		parts: map[string]string{"vscode.config": "用户设置与片段（settings.json、keybindings.json、mcp.json、snippets）"},
	},
	{
		id: "agy", title: "Antigravity (~/.gemini)", desc: "CLI 与全局配置、规则、技能与凭据",
		parts: map[string]string{"agy.config": "配置与文件（antigravity-cli、config、AGENTS.md、skills）"},
	},
	{
		id: "pi", title: "Pi (~/.pi/agent)", desc: "配置、凭据、规则与技能",
		parts: map[string]string{"pi.config": "配置与文件（settings.json、auth.json、AGENTS.md、skills、prompts、themes）"},
	},
	{
		id: "dsh", title: "DSH Harness (~/.dsh)", desc: "设置、profile、技能与凭据",
		parts: map[string]string{"dsh.config": "配置与凭证（settings.yaml、.env、.credentials.yaml、profiles、skills）"},
	},
	{
		id: "openclaw", title: "OpenClaw (~/.openclaw)", desc: "配置、凭据、工作区与技能",
		parts: map[string]string{"openclaw.config": "配置与工作区（openclaw.json、secrets.json、credentials、workspace、skills）"},
	},
	{
		id: "misc", title: "全局工具 (~/.mcp.json)", desc: "MCP、Git 与 npm 的全局配置",
		parts: map[string]string{"misc.global": "全局配置（.mcp.json、.gitconfig、.npmrc、git/config）"},
	},
	{
		id: "ssh", title: "SSH (~/.ssh)", desc: "SSH 配置、私钥、公钥与已知主机",
		parts: map[string]string{partSSH: "SSH 目录（config、私钥、known_hosts 等）"},
	},
}

// selectionParts 返回被勾选的 part ID 列表（用于写入 manifest）。
// selection 为 nil 表示全量，返回空；mode 下排除的来源不写入列表。
func selectionParts(selection map[string]bool, mode toolmode.Mode) []string {
	if selection == nil {
		return nil
	}
	var out []string
	for _, m := range sources {
		if excludedSourceInMode(mode, m.id) {
			continue
		}
		for id := range m.parts {
			if Selected(selection, id) {
				out = append(out, id)
			}
		}
	}
	return out
}

// Selected 判断某个 part 是否被选中：selection 为 nil、缺 key 或值为 true 都算选中。
func Selected(selection map[string]bool, part string) bool {
	if selection == nil {
		return true
	}
	v, ok := selection[part]
	return !ok || v
}

// DiscoverSources 检测本机各备份来源与子项的存在性，供界面渲染多选框。
// 默认按通用模式检测；检测是只读 stat，不发请求。
func DiscoverSources(home string) []SourceInfo {
	return DiscoverSourcesWithMode(home, toolmode.ModeNone)
}

// DiscoverSourcesWithMode 按技能管理模式检测本机备份来源与子项。
func DiscoverSourcesWithMode(home string, mode toolmode.Mode) []SourceInfo {
	out := make([]SourceInfo, 0, len(sources))
	for _, m := range sources {
		if excludedSourceInMode(mode, m.id) {
			continue
		}
		info := SourceInfo{ID: m.id, Title: m.title, Desc: m.desc, Parts: []PartInfo{}}
		for _, r := range rules {
			if ruleSource(r.part) != m.id || excludedPartInMode(mode, r.part) {
				continue
			}
			found := partFound(home, r.part)
			// part 的 found 状态只填一次；源 found = 任一 part 存在
			if !partListed(info.Parts, r.part) {
				info.Parts = append(info.Parts, PartInfo{ID: r.part, Title: m.parts[r.part], Found: found})
				if found {
					info.Found = true
				}
			}
		}
		// 只靠记忆目录遍历收集的子项（claude.memory 等）没有显式规则，单独补上。
		for _, pd := range memoryFallbackDirs {
			if excludedPartInMode(mode, pd.part) {
				continue
			}
			if _, ok := m.parts[pd.part]; !ok || partListed(info.Parts, pd.part) {
				continue
			}
			found := partFound(home, pd.part)
			info.Parts = append(info.Parts, PartInfo{ID: pd.part, Title: m.parts[pd.part], Found: found})
			if found {
				info.Found = true
			}
		}
		// 只有勾选意义、没有独立路径的子项（技能资源等），存在性跟随关联子项。
		for _, ep := range extraParts {
			if excludedPartInMode(mode, ep.part) || excludedPartInMode(mode, ep.from) {
				continue
			}
			if _, ok := m.parts[ep.part]; !ok || partListed(info.Parts, ep.part) {
				continue
			}
			found := partFound(home, ep.from)
			info.Parts = append(info.Parts, PartInfo{ID: ep.part, Title: m.parts[ep.part], Found: found})
			if found {
				info.Found = true
			}
		}
		out = append(out, info)
	}
	return out
}

// extraParts 是没有独立路径、只有勾选意义的子项：存在性跟随 from 子项。
// 例如「技能内的字体与图片」是否出现，取决于技能目录是否存在。
var extraParts = []struct {
	part string
	from string
}{
	{"agents.assets", partAgentsSkills},
}

func partListed(parts []PartInfo, id string) bool {
	for _, p := range parts {
		if p.ID == id {
			return true
		}
	}
	return false
}

func ruleSource(part string) string {
	for _, m := range sources {
		if _, ok := m.parts[part]; ok {
			return m.id
		}
	}
	return ""
}

// partFound 检测某个 part 的任一规则路径是否存在。
func partFound(home, part string) bool {
	for _, r := range rules {
		if r.part != part {
			continue
		}
		dir := filepath.Join(home, filepath.FromSlash(r.src))
		if _, err := os.Lstat(dir); err == nil {
			return true
		}
	}
	// 只靠记忆目录遍历收集的子项（如 claude.memory）没有显式规则，按父目录是否存在判断。
	for _, pd := range memoryFallbackDirs {
		if pd.part != part {
			continue
		}
		if _, err := os.Lstat(filepath.Join(home, filepath.FromSlash(pd.path))); err == nil {
			return true
		}
	}
	return false
}
