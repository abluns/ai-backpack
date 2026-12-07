package backup

import (
	"encoding/json"
)

// claudeJSONKeep 是 ~/.claude.json 里值得带到新机器的配置项。
// 这个文件同时存着 machineID、userID、启动次数、各项目成本统计等机器状态，
// 整份搬过去等于把旧机器的身份和统计一起复制，所以备份时只留配置。
var claudeJSONKeep = []string{"mcpServers"}

// claudeProjectKeep 是 projects.<路径> 下保留的字段（MCP 与信任的工具白名单）。
var claudeProjectKeep = []string{
	"mcpServers",
	"allowedTools",
	"enabledMcpjsonServers",
	"disabledMcpjsonServers",
}

// sanitizeClaudeJSON 只保留 ~/.claude.json 的配置部分，丢弃机器身份与统计。
// 解析失败时原样返回，宁可多带状态也不丢配置。
func sanitizeClaudeJSON(data []byte) ([]byte, error) {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return data, nil
	}
	out := make(map[string]json.RawMessage, len(claudeJSONKeep)+1)
	for _, k := range claudeJSONKeep {
		if v, ok := raw[k]; ok {
			out[k] = v
		}
	}
	if projects, ok := sanitizedProjects(raw["projects"]); ok {
		out["projects"] = projects
	}
	return json.MarshalIndent(out, "", "  ")
}

// sanitizedProjects 逐个项目裁剪字段；没有任何项目适合保留时返回 false。
func sanitizedProjects(data json.RawMessage) (json.RawMessage, bool) {
	if len(data) == 0 {
		return nil, false
	}
	var projects map[string]map[string]json.RawMessage
	if err := json.Unmarshal(data, &projects); err != nil {
		return nil, false
	}
	kept := make(map[string]map[string]json.RawMessage)
	for path, fields := range projects {
		trimmed := make(map[string]json.RawMessage)
		for _, k := range claudeProjectKeep {
			if v, ok := fields[k]; ok {
				trimmed[k] = v
			}
		}
		if len(trimmed) > 0 {
			kept[path] = trimmed
		}
	}
	if len(kept) == 0 {
		return nil, false
	}
	b, err := json.Marshal(kept)
	if err != nil {
		return nil, false
	}
	return b, true
}
