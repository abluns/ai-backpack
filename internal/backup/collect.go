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
}

// rules 是显式白名单。src 相对用户主目录，dst 是快照内路径，part 是所属备份子项。
var rules = []sourceRule{
	{src: ".agents/skills", dst: "agents/skills", recursive: true, part: "agents.skills"},

	{src: ".claude/CLAUDE.md", dst: "claude/CLAUDE.md", part: "claude.config"},
	{src: ".claude/settings.json", dst: "claude/settings.json", part: "claude.config"},
	// settings.json-aiping / -longcat 等按服务商留存的多套配置。
	{src: ".claude", dst: "claude", prefix: "settings.json", part: "claude.config"},
	{src: ".claude/config.json", dst: "claude/config.json", part: "claude.config"},
	{src: ".claude/commands", dst: "claude/commands", recursive: true, part: "claude.commands"},
	{src: ".claude/output-styles", dst: "claude/output-styles", recursive: true, part: "claude.commands"},
	{src: ".claude/projects", dst: "claude/projects", recursive: true, part: "claude.memory"},

	{src: ".codex/AGENTS.md", dst: "codex/AGENTS.md", part: "codex.config"},
	{src: ".codex/config.toml", dst: "codex/config.toml", part: "codex.config"},
	{src: ".codex/auth.json", dst: "codex/auth.json", part: "codex.config"},

	{src: ".hermes/config.yaml", dst: "hermes/config.yaml", part: "hermes.config"},
	{src: ".hermes/memories", dst: "hermes/memories", recursive: true, part: "hermes.memory"},

	{src: ".config/opencode/AGENTS.md", dst: "opencode/AGENTS.md", part: "opencode.config"},
	{src: ".config/opencode/opencode.json", dst: "opencode/opencode.json", part: "opencode.config"},
	{src: ".config/opencode/cli.json", dst: "opencode/cli.json", part: "opencode.config"},
	{src: ".config/opencode/service.json", dst: "opencode/service.json", part: "opencode.config"},
	{src: ".config/opencode/plugins", dst: "opencode/plugins", recursive: true, part: "opencode.plugins"},

	{src: ".zcode/AGENTS.md", dst: "zcode/AGENTS.md", part: "zcode.config"},
	{src: ".zcode/cli/config.json", dst: "zcode/cli/config.json", part: "zcode.config"},
	{src: ".zcode/cli/memories", dst: "zcode/cli/memories", recursive: true, part: "zcode.memory"},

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

	{src: ".cursor/mcp.json", dst: "cursor/mcp.json", part: "cursor.config"},
	{src: ".cursor/cli-config.json", dst: "cursor/cli-config.json", part: "cursor.config"},

	{src: ".codeium/windsurf/mcp_config.json", dst: "windsurf/mcp_config.json", part: "windsurf.config"},
	{src: ".windsurf/mcp_config.json", dst: "windsurf-legacy/mcp_config.json", part: "windsurf.config"},

	{src: ".gemini/settings.json", dst: "gemini/settings.json", part: "gemini.config"},
	{src: ".gemini/GEMINI.md", dst: "gemini/GEMINI.md", part: "gemini.config"},

	{src: ".qwen/settings.json", dst: "qwen/settings.json", part: "qwen.config"},
	{src: ".qwen/QWEN.md", dst: "qwen/QWEN.md", part: "qwen.config"},

	{src: ".kiro/settings/mcp.json", dst: "kiro/mcp.json", part: "kiro.config"},
	{src: ".kiro/steering", dst: "kiro/steering", recursive: true, part: "kiro.config"},

	{src: ".config/zed/settings.json", dst: "zed/settings.json", part: "zed.config"},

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
				if e.IsDir() || !strings.HasPrefix(e.Name(), rule.prefix) {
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
			if excludedFiles[name] || strings.HasSuffix(name, ".db") ||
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
			if excludedFiles[name] || strings.HasSuffix(name, ".db") {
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

// collectMemoryFallback 在白名单涉及的父目录树下补入记忆类文件。
// 每个父目录归属一个 part，随选择过滤。
func collectMemoryFallback(home string, selection map[string]bool, seen map[string]bool) ([]CollectedFile, error) {
	var out []CollectedFile
	parentDirs := []struct {
		path string
		part string
	}{
		{".claude/projects", "claude.memory"},
		{".zcode/cli/memories", "zcode.memory"},
		{".agents/skills", "agents.skills"},
	}
	for _, pd := range parentDirs {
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
			if !memoryNames[d.Name()] {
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
