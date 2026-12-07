package backup

import (
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// sourceRule 定义一条备份规则：来源相对主目录的路径、快照内路径、是否递归，
// 以及所属的备份子项（Part，见 sources.go）。
// prefix 非空时，src 是一个目录，收集该目录下文件名以 prefix 开头的普通文件
// （用于 settings.json-aiping 这类同前缀的多套配置）。
type sourceRule struct {
	src       string
	dst       string
	recursive bool
	part      string
	prefix    string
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
}

// excludedFiles 是明确跳过的文件名。
var excludedFiles = map[string]bool{
	"history.jsonl":    true,
	"stats-cache.json": true,
	// 会话索引：指向已被排除的会话 .jsonl，换机后无用，还会带出项目路径与首个提问。
	"sessions-index.json": true,
	// 插件市场目录缓存，几百 KB 的纯缓存。
	"plugin-catalog-cache.json": true,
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

// partAgentsSkills 是技能实体子项 ID，collect 与 sources 共用同一个值。
const partAgentsSkills = "agents.skills"

// skipSkillAsset 报告技能目录里的素材文件是否该跳过：未勾选「技能素材」时不收。
func skipSkillAsset(skipAssets bool, part, name string) bool {
	return skipAssets && part == partAgentsSkills && assetExts[strings.ToLower(filepath.Ext(name))]
}

// rules 是显式白名单。src 相对用户主目录，dst 是快照内路径，part 是所属备份子项。
var rules = []sourceRule{
	{src: ".agents/skills", dst: "agents/skills", recursive: true, part: partAgentsSkills},

	{src: ".claude/CLAUDE.md", dst: "claude/CLAUDE.md", part: "claude.config"},
	{src: ".claude/settings.json", dst: "claude/settings.json", part: "claude.config"},
	// settings.json-aiping / -longcat 等按服务商留存的多套配置。
	{src: ".claude", dst: "claude", prefix: "settings.json", part: "claude.config"},
	{src: ".claude/settings.local.json", dst: "claude/settings.local.json", part: "claude.config"},
	{src: ".claude/config.json", dst: "claude/config.json", part: "claude.config"},
	// 插件清单很小，但决定恢复后能直接看到装了哪些插件（插件实体需重新下载）。
	{src: ".claude/plugins/installed_plugins.json", dst: "claude/plugins/installed_plugins.json", part: "claude.config"},
	{src: ".claude/plugins/known_marketplaces.json", dst: "claude/plugins/known_marketplaces.json", part: "claude.config"},
	{src: ".claude/hooks", dst: "claude/hooks", recursive: true, part: "claude.config"},
	{src: ".claude/agents", dst: "claude/agents", recursive: true, part: "claude.commands"},
	{src: ".claude/commands", dst: "claude/commands", recursive: true, part: "claude.commands"},
	{src: ".claude/output-styles", dst: "claude/output-styles", recursive: true, part: "claude.commands"},

	{src: ".codex/AGENTS.md", dst: "codex/AGENTS.md", part: "codex.config"},
	{src: ".codex/config.toml", dst: "codex/config.toml", part: "codex.config"},
	{src: ".codex/auth.json", dst: "codex/auth.json", part: "codex.config"},

	{src: ".hermes/config.yaml", dst: "hermes/config.yaml", part: "hermes.config"},
	{src: ".hermes/memories", dst: "hermes/memories", recursive: true, part: "hermes.memory"},

	{src: ".config/opencode/AGENTS.md", dst: "opencode/AGENTS.md", part: "opencode.config"},
	{src: ".config/opencode/opencode.json", dst: "opencode/opencode.json", part: "opencode.config"},
	{src: ".config/opencode/opencode.jsonc", dst: "opencode/opencode.jsonc", part: "opencode.config"},
	{src: ".config/opencode/cli.json", dst: "opencode/cli.json", part: "opencode.config"},
	{src: ".config/opencode/service.json", dst: "opencode/service.json", part: "opencode.config"},
	{src: ".config/opencode/agents", dst: "opencode/agents", recursive: true, part: "opencode.config"},
	{src: ".config/opencode/commands", dst: "opencode/commands", recursive: true, part: "opencode.config"},
	{src: ".config/opencode/themes", dst: "opencode/themes", recursive: true, part: "opencode.config"},
	{src: ".config/opencode/plugins", dst: "opencode/plugins", recursive: true, part: "opencode.plugins"},

	{src: ".zcode/AGENTS.md", dst: "zcode/AGENTS.md", part: "zcode.config"},
	{src: ".zcode/cli/config.json", dst: "zcode/cli/config.json", part: "zcode.config"},

	{src: ".workbuddy/mcp.json", dst: "workbuddy/mcp.json", part: "workbuddy.config"},
	{src: ".workbuddy/SOUL.md", dst: "workbuddy/SOUL.md", part: "workbuddy.memory"},
	{src: ".workbuddy/MEMORY.md", dst: "workbuddy/MEMORY.md", part: "workbuddy.memory"},
	{src: ".workbuddy/USER.md", dst: "workbuddy/USER.md", part: "workbuddy.memory"},
	{src: ".workbuddy/IDENTITY.md", dst: "workbuddy/IDENTITY.md", part: "workbuddy.memory"},
	{src: ".workbuddy/memory", dst: "workbuddy/memory", recursive: true, part: "workbuddy.memory"},

	{src: ".copilot/config.json", dst: "copilot/config.json", part: "copilot.config"},
	{src: ".copilot/mcp-config.json", dst: "copilot/mcp-config.json", part: "copilot.config"},
	{src: ".codebuddy/.mcp.json", dst: "codebuddy/mcp.json", part: "codebuddy.config"},

	{src: ".claude.json", dst: "claude.json", part: "claude.config"},
	{src: ".mcp.json", dst: "mcp.json", part: "misc.global"},
	{src: ".gitconfig", dst: "gitconfig", part: "misc.global"},
	{src: ".npmrc", dst: "npmrc", part: "misc.global"},
	{src: ".config/git/config", dst: "git/config", part: "misc.global"},
	{src: ".config/git/ignore", dst: "git/ignore", part: "misc.global"},
	{src: ".cc-switch/settings.json", dst: "cc-switch/settings.json", part: "ccswitch.config"},
	{src: ".cc-switch/workbuddy_accounts.json", dst: "cc-switch/workbuddy_accounts.json", part: "ccswitch.config"},

	{src: "AppData/Roaming/Code/User/settings.json", dst: "vscode/settings.json", part: "vscode.config"},
	{src: "AppData/Roaming/Code/User/keybindings.json", dst: "vscode/keybindings.json", part: "vscode.config"},
	{src: "AppData/Roaming/Code/User/mcp.json", dst: "vscode/mcp.json", part: "vscode.config"},
	{src: "AppData/Roaming/Code/User/snippets", dst: "vscode/snippets", recursive: true, part: "vscode.config"},

	// VS Code Insiders 是独立安装，用户目录与稳定版分开。
	{src: "AppData/Roaming/Code - Insiders/User/settings.json", dst: "vscode-insiders/settings.json", part: "vscode.config"},
	{src: "AppData/Roaming/Code - Insiders/User/keybindings.json", dst: "vscode-insiders/keybindings.json", part: "vscode.config"},
	{src: "AppData/Roaming/Code - Insiders/User/mcp.json", dst: "vscode-insiders/mcp.json", part: "vscode.config"},
	{src: "AppData/Roaming/Code - Insiders/User/snippets", dst: "vscode-insiders/snippets", recursive: true, part: "vscode.config"},

	// Claude Desktop（桌面版）的 MCP 配置与 Claude Code 是两套文件。
	{src: "AppData/Roaming/Claude/claude_desktop_config.json", dst: "claude-desktop/claude_desktop_config.json", part: "claude.config"},

	// Grok Build TUI（原 Cursor CLI，2026-12 更名）：用户级配置在 ~/.grok/，技能走 Skills 技能库。
	{src: ".grok/config.toml", dst: "grok/config.toml", part: "grok.config"},
	{src: ".grok/rules", dst: "grok/rules", recursive: true, part: "grok.config"},
	{src: ".grok/workflows", dst: "grok/workflows", recursive: true, part: "grok.config"},
	{src: ".grok/hooks", dst: "grok/hooks", recursive: true, part: "grok.config"},
	{src: ".grok/agents", dst: "grok/agents", recursive: true, part: "grok.config"},
	{src: ".grok/personas", dst: "grok/personas", recursive: true, part: "grok.config"},
	{src: ".grok/roles", dst: "grok/roles", recursive: true, part: "grok.config"},
	{src: ".grok/lsp.json", dst: "grok/lsp.json", part: "grok.config"},
	{src: ".grok/sandbox.toml", dst: "grok/sandbox.toml", part: "grok.config"},

	{src: ".gemini/settings.json", dst: "gemini/settings.json", part: "gemini.config"},
	{src: ".gemini/GEMINI.md", dst: "gemini/GEMINI.md", part: "gemini.config"},

	// Antigravity 与 Gemini CLI 共用 ~/.gemini/ 但文件互不重叠；
	// 会话与缓存（history/、antigravity/、cache/、state.json）不属于配置，不收。
	{src: ".gemini/antigravity-cli/settings.json", dst: "antigravity/antigravity-cli/settings.json", part: "agy.config"},
	{src: ".gemini/antigravity-cli/keybindings.json", dst: "antigravity/antigravity-cli/keybindings.json", part: "agy.config"},
	{src: ".gemini/config/config.json", dst: "antigravity/config/config.json", part: "agy.config"},
	{src: ".gemini/config/trustedFolders.json", dst: "antigravity/config/trustedFolders.json", part: "agy.config"},
	{src: ".gemini/config/mcp_config.json", dst: "antigravity/config/mcp_config.json", part: "agy.config"},
	{src: ".gemini/config/hooks.json", dst: "antigravity/config/hooks.json", part: "agy.config"},
	{src: ".gemini/config/rules", dst: "antigravity/config/rules", recursive: true, part: "agy.config"},
	{src: ".gemini/config/skills", dst: "antigravity/config/skills", recursive: true, part: "agy.config"},
	{src: ".gemini/oauth_creds.json", dst: "antigravity/oauth_creds.json", part: "agy.config"},

	{src: ".qwen/settings.json", dst: "qwen/settings.json", part: "qwen.config"},
	{src: ".qwen/QWEN.md", dst: "qwen/QWEN.md", part: "qwen.config"},

	// OpenClaw：全局配置、凭据与 Agent 专属配置；会话 *.jsonl 与 logs 由全局排除规则跳过。
	{src: ".openclaw/openclaw.json", dst: "openclaw/openclaw.json", part: "openclaw.config"},
	{src: ".openclaw/credentials", dst: "openclaw/credentials", recursive: true, part: "openclaw.config"},
	{src: ".openclaw/agents", dst: "openclaw/agents", recursive: true, part: "openclaw.config"},
	{src: ".openclaw/skills", dst: "openclaw/skills", recursive: true, part: "openclaw.config"},

	{src: ".pi/agent/mcp.json", dst: "pi/mcp.json", part: "pi.config"},

	// Oh My Pi：用户级目录 ~/.omp/agent（含 profile 时为 ~/.omp/profiles/<名>/agent）。
	{src: ".omp/agent/config.yml", dst: "omp/config.yml", part: "omp.config"},
	{src: ".omp/agent/config.yaml", dst: "omp/config.yaml", part: "omp.config"},
	{src: ".omp/agent/mcp.json", dst: "omp/mcp.json", part: "omp.config"},
	{src: ".omp/agent/AGENTS.md", dst: "omp/AGENTS.md", part: "omp.rules"},
	{src: ".omp/agent/SYSTEM.md", dst: "omp/SYSTEM.md", part: "omp.rules"},
	{src: ".omp/agent/RULES.md", dst: "omp/RULES.md", part: "omp.rules"},
	{src: ".omp/agent/commands", dst: "omp/commands", recursive: true, part: "omp.rules"},
	{src: ".omp/agent/prompts", dst: "omp/prompts", recursive: true, part: "omp.rules"},
	{src: ".omp/agent/rules", dst: "omp/rules", recursive: true, part: "omp.rules"},
	{src: ".omp/agent/hooks", dst: "omp/hooks", recursive: true, part: "omp.rules"},
	{src: ".omp/agent/tools", dst: "omp/tools", recursive: true, part: "omp.rules"},
	{src: ".omp/agent/agents", dst: "omp/agents", recursive: true, part: "omp.rules"},
	{src: ".omp/agent/extensions", dst: "omp/extensions", recursive: true, part: "omp.config"},
	// omp 的 profile 是独立目录（~/.omp/profiles/<名>/agent），与默认 profile 分开。
	{src: ".omp/profiles", dst: "omp-profiles", recursive: true, part: "omp.config"},

	{src: ".dsh/.credentials.yaml", dst: "dsh/credentials.yaml", part: "dsh.config"},
	{src: ".dsh/profiles", dst: "dsh/profiles", recursive: true, part: "dsh.config"},

	{src: ".zcode/v2/config.json", dst: "zcode/v2/config.json", part: "zcode.config"},
	{src: ".zcode/v2/credentials.json", dst: "zcode/v2/credentials.json", part: "zcode.config"},
}

// CollectedFile 是一个待备份文件：来源绝对路径与快照内相对路径。
type CollectedFile struct {
	Abs  string
	Snap string
}

// Collect 遍历白名单，返回所有存在文件。跳过链接、排除项；未安装的 IDE 条目静默忽略。
// 等价于 CollectSelected(home, nil)（全部子项纳入）。
func Collect(home string) ([]CollectedFile, error) {
	return CollectSelected(home, nil)
}

// CollectSelected 按 selection（part ID -> 是否纳入）过滤白名单后收集文件。
// selection 为 nil 或缺 key 时该子项纳入；显式 false 才排除。
func CollectSelected(home string, selection map[string]bool) ([]CollectedFile, error) {
	var out []CollectedFile
	seen := make(map[string]bool)
	// 技能内的字体/图片体积最大，未勾选「技能资源」时跳过。
	skipAssets := !selected(selection, "agents.assets")

	for _, rule := range rules {
		if !selected(selection, rule.part) {
			continue
		}
		src := filepath.Join(home, filepath.FromSlash(rule.src))
		info, err := os.Lstat(src)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return nil, err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			continue
		}
		// 前缀规则：收集该目录下文件名以 prefix 开头的普通文件。
		if rule.prefix != "" && info.IsDir() {
			entries, err := os.ReadDir(src)
			if err != nil {
				return nil, err
			}
			for _, e := range entries {
				if e.IsDir() || !strings.HasPrefix(e.Name(), rule.prefix) || isJunkFile(e.Name()) {
					continue
				}
				snap := rule.dst + "/" + e.Name()
				if seen[snap] {
					continue
				}
				seen[snap] = true
				out = append(out, CollectedFile{Abs: filepath.Join(src, e.Name()), Snap: snap})
			}
			continue
		}
		if !info.IsDir() {
			if !seen[rule.dst] {
				seen[rule.dst] = true
				out = append(out, CollectedFile{Abs: src, Snap: rule.dst})
			}
			continue
		}

		err = filepath.WalkDir(src, func(path string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if path == src {
				return nil
			}
			if d.Type()&os.ModeSymlink != 0 {
				if d.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
			name := d.Name()
			if d.IsDir() {
				if excludedNames[name] || strings.HasSuffix(name, ".lock") {
					return filepath.SkipDir
				}
				return nil
			}
			if excludedFiles[name] || isJunkFile(name) || strings.HasSuffix(name, ".db") ||
				strings.HasSuffix(name, ".db-wal") || strings.HasSuffix(name, ".db-shm") ||
				strings.HasSuffix(name, ".jsonl") {
				return nil
			}
			if _, ok := excludedNames[name]; ok {
				return nil
			}
			if !rule.recursive && !memoryNames[name] {
				return nil
			}
			if skipSkillAsset(skipAssets, rule.part, name) {
				return nil
			}

			rel, err := filepath.Rel(src, path)
			if err != nil {
				return err
			}
			snap := rule.dst + "/" + filepath.ToSlash(rel)
			if !seen[snap] {
				seen[snap] = true
				out = append(out, CollectedFile{Abs: path, Snap: snap})
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}

	// 白名单目录树下的记忆文件兜底：扫描已纳入的父目录，补入遗漏的记忆类文件。
	memoryFiles, err := collectMemoryFallback(home, selection, seen)
	if err != nil {
		return nil, err
	}
	out = append(out, memoryFiles...)
	// WorkBuddy 个人目录（user-*-personal）整目录纳入。
	personal, err := collectPersonalDirs(home, selection, seen)
	if err != nil {
		return nil, err
	}
	out = append(out, personal...)

	sort.Slice(out, func(i, j int) bool { return out[i].Snap < out[j].Snap })
	return out, nil
}

// collectPersonalDirs 把 .workbuddy/user-*-personal 目录下的文件纳入快照（workbuddy.memory 子项）。
func collectPersonalDirs(home string, selection map[string]bool, seen map[string]bool) ([]CollectedFile, error) {
	if !selected(selection, "workbuddy.memory") {
		return nil, nil
	}
	var out []CollectedFile
	base := filepath.Join(home, ".workbuddy")
	matches, err := filepath.Glob(filepath.Join(base, "user-*-personal"))
	if err != nil {
		return nil, err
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
			if d.Type()&os.ModeSymlink != 0 {
				if d.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
			if d.IsDir() {
				return nil
			}
			name := d.Name()
			if excludedFiles[name] || isJunkFile(name) || strings.HasSuffix(name, ".db") {
				return nil
			}
			rel, err := filepath.Rel(dir, path)
			if err != nil {
				return err
			}
			snap := "workbuddy/personal/" + filepath.ToSlash(rel)
			if !seen[snap] {
				seen[snap] = true
				out = append(out, CollectedFile{Abs: path, Snap: snap})
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

// memoryFallbackDirs 是只靠"记忆目录遍历"补充文件的父目录及其所属子项。
// 这些目录下只收 memory/、memories/ 目录内容与记忆类文件名，不收会话记录等状态文件。
var memoryFallbackDirs = []struct {
	path string
	part string
}{
	{".claude/projects", "claude.memory"},
	{".zcode/cli/memories", "zcode.memory"},
	{".agents/skills", partAgentsSkills},
}

// collectMemoryFallback 在白名单涉及的父目录树下补入记忆类文件：
// 任意层级的记忆类文件名（MEMORY.md 等），以及 memory/、memories/ 目录下的全部文件。
// 只认这两类，避免把会话记录、todo、统计缓存这类非配置带进快照。
// 每个父目录归属一个 part，随选择过滤。
func collectMemoryFallback(home string, selection map[string]bool, seen map[string]bool) ([]CollectedFile, error) {
	var out []CollectedFile
	skipAssets := !selected(selection, "agents.assets")
	for _, pd := range memoryFallbackDirs {
		if !selected(selection, pd.part) {
			continue
		}
		root := filepath.Join(home, filepath.FromSlash(pd.path))
		if _, err := os.Stat(root); err != nil {
			continue
		}
		err := filepath.WalkDir(root, func(path string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if d.Type()&os.ModeSymlink != 0 {
				if d.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
			if d.IsDir() {
				if excludedNames[d.Name()] {
					return filepath.SkipDir
				}
				return nil
			}
			if excludedFiles[d.Name()] || isJunkFile(d.Name()) || strings.HasSuffix(d.Name(), ".jsonl") {
				return nil
			}
			if !memoryNames[d.Name()] && !inMemoryDir(root, path) {
				return nil
			}
			if skipSkillAsset(skipAssets, pd.part, d.Name()) {
				return nil
			}
			snap, err := snapshotPath(home, path)
			if err != nil {
				return err
			}
			if !seen[snap] {
				seen[snap] = true
				out = append(out, CollectedFile{Abs: path, Snap: snap})
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

// inMemoryDir 报告 path 是否位于 root 之下某个 memory/ | memories/ 目录内。
func inMemoryDir(root, path string) bool {
	rel, err := filepath.Rel(root, filepath.Dir(path))
	if err != nil {
		return false
	}
	for _, seg := range strings.Split(filepath.ToSlash(rel), "/") {
		if seg == "memory" || seg == "memories" {
			return true
		}
	}
	return false
}
