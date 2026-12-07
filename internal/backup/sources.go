package backup

import (
	"os"
	"path/filepath"
	"strings"
)

// 本包把白名单组织为"来源（Source）→ 子项（Part）"两级结构：
// 来源是用户能理解的一个 IDE/工具，子项是该来源内可单独取舍的一类内容。
// CollectSelected 按 part ID 过滤；selection 为 nil 或缺 key 时视为选中（向后兼容，
// 未来新增子项默认纳入，用户取消勾选才显式存 false）。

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
	id    string
	title string
	desc  string
	parts map[string]string // part ID -> 标题
}

// sources 是来源元信息，顺序即界面显示顺序。
var sources = []sourceMeta{
	{
		id: "agents", title: "Skills 技能库", desc: ".agents/skills 技能实体源（唯一真身，各 IDE 里都是链接）",
		parts: map[string]string{
			partAgentsSkills: "技能文件",
			"agents.assets":  "技能内的字体与图片（体积大，可取消勾选）",
		},
	},
	{
		id: "claude", title: "Claude Code", desc: "全局配置、插件、自定义命令与项目记忆",
		parts: map[string]string{
			"claude.config":   "全局配置（CLAUDE.md、settings.json、插件清单、钩子）",
			"claude.commands": "自定义命令、代理与输出样式",
			"claude.memory":   "项目记忆（projects/*/memory）",
		},
	},
	{
		id: "codex", title: "Codex", desc: "AGENTS.md、config.toml 与登录凭证",
		parts: map[string]string{"codex.config": "配置与凭证"},
	},
	{
		id: "hermes", title: "Hermes", desc: "config.yaml 与长期记忆",
		parts: map[string]string{
			"hermes.config": "配置",
			"hermes.memory": "记忆（memories/）",
		},
	},
	{
		id: "opencode", title: "OpenCode", desc: "AGENTS.md、opencode.json 等配置与插件",
		parts: map[string]string{
			"opencode.config":  "配置、代理、命令与主题",
			"opencode.plugins": "插件",
		},
	},
	{
		id: "zcode", title: "ZCode", desc: "CLI 配置与记忆",
		parts: map[string]string{
			"zcode.config": "配置",
			"zcode.memory": "记忆（cli/memories）",
		},
	},
	{
		id: "workbuddy", title: "WorkBuddy", desc: "MCP 配置、SOUL/MEMORY 等与个人目录",
		parts: map[string]string{
			"workbuddy.config": "MCP 配置（mcp.json）",
			"workbuddy.memory": "记忆与个人目录（SOUL.md、MEMORY.md、user-*-personal 等）",
		},
	},
	{
		id: "copilot", title: "Copilot", desc: "config.json 与 MCP 配置",
		parts: map[string]string{"copilot.config": "配置"},
	},
	{
		id: "codebuddy", title: "CodeBuddy", desc: "MCP 配置",
		parts: map[string]string{"codebuddy.config": "MCP 配置"},
	},
	{
		id: "ccswitch", title: "CC Switch", desc: "settings.json 与账号映射（不含会话数据库）",
		parts: map[string]string{"ccswitch.config": "配置"},
	},
	{
		id: "misc", title: "全局工具", desc: ".mcp.json、.gitconfig、.npmrc",
		parts: map[string]string{"misc.global": "全局配置文件"},
	},
	{
		id: "vscode", title: "VS Code", desc: "用户设置、快捷键、代码片段与 MCP 配置（含 Insiders）",
		parts: map[string]string{"vscode.config": "用户设置与片段"},
	},
	{
		id: "grok", title: "Grok Build", desc: "TUI 配置、规则与命令（原 Cursor CLI）",
		parts: map[string]string{"grok.config": "配置、规则与命令"},
	},
	{
		id: "gemini", title: "Gemini CLI", desc: "settings.json 与 GEMINI.md",
		parts: map[string]string{"gemini.config": "配置与记忆"},
	},
	{
		id: "agy", title: "Antigravity", desc: "~/.gemini 下 CLI 配置、全局 MCP、规则与凭据",
		parts: map[string]string{"agy.config": "配置与凭据"},
	},
	{
		id: "qwen", title: "Qwen Code", desc: "settings.json 与 QWEN.md",
		parts: map[string]string{"qwen.config": "配置与记忆"},
	},
	{
		id: "openclaw", title: "OpenClaw", desc: "全局配置、凭据、Agent 配置与技能",
		parts: map[string]string{"openclaw.config": "配置与凭据"},
	},
	{
		id: "pi", title: "Pi", desc: "MCP 配置（技能走 Skills 技能库）",
		parts: map[string]string{"pi.config": "MCP 配置"},
	},
	{
		id: "omp", title: "Oh My Pi", desc: "omp 全局配置、MCP、规则、自定义命令与 profile",
		parts: map[string]string{
			"omp.config": "配置与 MCP",
			"omp.rules":  "规则、命令与提示词",
		},
	},
	{
		id: "dsh", title: "DSH Harness", desc: "profiles 配置与登录凭证",
		parts: map[string]string{"dsh.config": "配置与凭证"},
	},
}

// selectionParts 返回被勾选的 part ID 列表（用于写入 manifest）。
// selection 为 nil 表示全量，返回空。
func selectionParts(selection map[string]bool) []string {
	if selection == nil {
		return nil
	}
	var out []string
	for _, m := range sources {
		for id := range m.parts {
			if selected(selection, id) {
				out = append(out, id)
			}
		}
	}
	return out
}

// selected 判断某个 part 是否被选中：selection 为 nil、缺 key 或值为 true 都算选中。
// 导出给 appservice 使用。
func Selected(selection map[string]bool, part string) bool {
	if selection == nil {
		return true
	}
	v, ok := selection[part]
	return !ok || v
}

// selected 是包内别名。
func selected(selection map[string]bool, part string) bool {
	return Selected(selection, part)
}

// DiscoverSources 检测本机各备份来源与子项的存在性，供界面渲染多选框。
// 检测是只读 stat，不发请求。
func DiscoverSources(home string) []SourceInfo {
	out := make([]SourceInfo, 0, len(sources))
	for _, m := range sources {
		info := SourceInfo{ID: m.id, Title: m.title, Desc: m.desc, Parts: []PartInfo{}}
		for _, r := range rules {
			if ruleSource(r.part) != m.id {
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
		if r.prefix != "" {
			entries, err := os.ReadDir(dir)
			if err != nil {
				continue
			}
			for _, e := range entries {
				if !e.IsDir() && strings.HasPrefix(e.Name(), r.prefix) {
					return true
				}
			}
			continue
		}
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
