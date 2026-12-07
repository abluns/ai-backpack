package restore

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"

	"github.com/abluns/ai-config-backup/internal/backup"
)

// mergeRule 描述一个既有文件在恢复时怎么做键级合并。
// 只增不改：本机已有的键一律保留，只补入缺失的键。
type mergeRule struct {
	// jsonPaths 是 JSON 里需要合并的键路径，斜杠分隔；`*` 匹配任意一层，
	// 只在该层对象本机已存在时才往里合并（例如 projects/*/mcpServers）。
	jsonPaths []string
	// tomlMCP 表示按 Codex 的 [mcp_servers.<名>] 表块做合并。
	tomlMCP bool
}

// mergeRules 是支持键级合并的快照路径。
// 这些文件都是"多个工具共用一份配置"的形态，文件级跳过会让新机器的配置丢失。
var mergeRules = map[string]mergeRule{
	// mcpServers 形态。
	"mcp.json":                                  {jsonPaths: []string{"mcpServers"}},
	"claude/settings.json":                      {jsonPaths: []string{"mcpServers"}},
	"claude/settings.local.json":                {jsonPaths: []string{"mcpServers"}},
	"claude-desktop/claude_desktop_config.json": {jsonPaths: []string{"mcpServers"}},
	"copilot/mcp-config.json":                   {jsonPaths: []string{"mcpServers"}},
	"codebuddy/mcp.json":                        {jsonPaths: []string{"mcpServers"}},
	"workbuddy/mcp.json":                        {jsonPaths: []string{"mcpServers"}},
	"pi/mcp.json":                               {jsonPaths: []string{"mcpServers"}},
	"cursor/mcp.json":                           {jsonPaths: []string{"mcpServers"}},
	"kiro/mcp.json":                             {jsonPaths: []string{"mcpServers"}},
	"windsurf/mcp_config.json":                  {jsonPaths: []string{"mcpServers"}},
	"windsurf-legacy/mcp_config.json":           {jsonPaths: []string{"mcpServers"}},
	"gemini/settings.json":                      {jsonPaths: []string{"mcpServers"}},
	"qwen/settings.json":                        {jsonPaths: []string{"mcpServers"}},
	// VS Code 用 servers 字段名。
	"vscode/mcp.json":          {jsonPaths: []string{"servers"}},
	"vscode-insiders/mcp.json": {jsonPaths: []string{"servers"}},
	// OpenCode 用 mcp 字段名。
	"opencode/opencode.json":  {jsonPaths: []string{"mcp"}},
	"opencode/opencode.jsonc": {jsonPaths: []string{"mcp"}},
	// Codex 的 MCP 全部在 TOML 的 [mcp_servers.x] 表里。
	"codex/config.toml": {tomlMCP: true},
}

// mergeFile 把 incoming 合并进已存在的文件 existing，返回新增的条目数。
// 没有任何新增时不写文件（也不改格式），返回 0。
func mergeFile(path string, existing, incoming []byte, rule mergeRule) (int, error) {
	switch {
	case rule.tomlMCP:
		return mergeTOML(path, existing, incoming)
	case len(rule.jsonPaths) > 0:
		return mergeJSON(path, existing, incoming, rule.jsonPaths)
	default:
		return 0, nil
	}
}

// mergeJSON 按键路径合并两个 JSON 对象，只补缺失的键。
func mergeJSON(path string, existing, incoming []byte, paths []string) (int, error) {
	var dst, src map[string]any
	if err := json.Unmarshal(existing, &dst); err != nil {
		return 0, fmt.Errorf("本机文件不是合法 JSON，已跳过合并: %w", err)
	}
	if err := json.Unmarshal(incoming, &src); err != nil {
		return 0, fmt.Errorf("快照内文件不是合法 JSON: %w", err)
	}
	added := 0
	for _, p := range paths {
		added += mergeJSONAt(dst, src, strings.Split(p, "/"))
	}
	if added == 0 {
		return 0, nil
	}
	out, err := json.MarshalIndent(dst, "", "  ")
	if err != nil {
		return 0, err
	}
	if err := backup.WriteFileAtomic(path, append(out, '\n'), 0o644); err != nil {
		return 0, err
	}
	return added, nil
}

// mergeJSONAt 按一层路径合并；路径用 `*` 时遍历两者都存在的同名子对象。
func mergeJSONAt(dst, src map[string]any, path []string) int {
	if len(path) == 0 {
		return 0
	}
	key := path[0]
	if key == "*" {
		added := 0
		for k, sv := range src {
			sm, ok := sv.(map[string]any)
			if !ok {
				continue
			}
			dm, ok := dst[k].(map[string]any)
			if !ok {
				continue
			}
			added += mergeJSONAt(dm, sm, path[1:])
		}
		return added
	}
	sm, ok := src[key].(map[string]any)
	if !ok {
		return 0
	}
	dv, exists := dst[key]
	if !exists {
		// 本机整段缺失：整段补入，按条目数计。
		dst[key] = sm
		return len(sm)
	}
	dm, ok := dv.(map[string]any)
	if !ok {
		return 0
	}
	if len(path) == 1 {
		added := 0
		for k, v := range sm {
			if _, exists := dm[k]; !exists {
				dm[k] = v
				added++
			}
		}
		return added
	}
	return mergeJSONAt(dm, sm, path[1:])
}

// tomlHeader 匹配 TOML 表头行，如 [mcp_servers.context7]。
var tomlHeader = regexp.MustCompile(`^\s*\[([^\]]+)\]\s*(#.*)?$`)

// mergeTOML 只追加本机缺失的 [mcp_servers.<名>] 表块，不解析、不改写已有内容。
func mergeTOML(path string, existing, incoming []byte) (int, error) {
	existingText := string(existing)
	present := map[string]bool{}
	for _, line := range strings.Split(existingText, "\n") {
		if m := tomlHeader.FindStringSubmatch(line); m != nil {
			if name := mcpServerName(m[1]); name != "" {
				present[name] = true
			}
		}
	}

	type block struct {
		text string
		keep bool
	}
	var blocks []block
	var cur *block
	added := 0
	seenNew := map[string]bool{}
	flush := func() {
		if cur != nil {
			blocks = append(blocks, *cur)
			cur = nil
		}
	}
	for _, line := range strings.Split(string(incoming), "\n") {
		if m := tomlHeader.FindStringSubmatch(line); m != nil {
			flush()
			name := mcpServerName(m[1])
			keep := false
			if name != "" && !present[name] && !seenNew[name] {
				keep = true
				seenNew[name] = true
				added++
			}
			cur = &block{text: line + "\n", keep: keep}
			continue
		}
		if cur != nil {
			cur.text += line + "\n"
		}
	}
	flush()
	if added == 0 {
		return 0, nil
	}

	var b strings.Builder
	b.WriteString(strings.TrimRight(existingText, "\n"))
	for _, blk := range blocks {
		if !blk.keep {
			continue
		}
		b.WriteString("\n\n")
		b.WriteString(strings.TrimRight(blk.text, "\n"))
	}
	b.WriteString("\n")
	if err := backup.WriteFileAtomic(path, []byte(b.String()), 0o644); err != nil {
		return 0, err
	}
	return added, nil
}

// mcpServerName 解析表头里的 MCP 服务器名；不是 mcp_servers 表时返回空。
// 支持 [mcp_servers.x] 与 [mcp_servers.x.env] 两种层级。
func mcpServerName(header string) string {
	const prefix = "mcp_servers."
	if !strings.HasPrefix(header, prefix) {
		return ""
	}
	rest := header[len(prefix):]
	if i := strings.Index(rest, "."); i >= 0 {
		rest = rest[:i]
	}
	return strings.Trim(rest, `"'`)
}
