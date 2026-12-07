package tests

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/abluns/ai-config-backup/internal/restore"
)

// 已有 MCP 配置的机器：只补入缺失的服务器，本机已有的服务器保持原样。
func TestRestoreMergesMCPJSON(t *testing.T) {
	oldHome := makeHome(t, map[string]string{
		".mcp.json": `{"mcpServers":{"new-one":{"command":"cmd","args":["/c","new.cmd"]}}}`,
	})
	data := buildSnapshot(t, oldHome)

	newHome := makeHome(t, map[string]string{
		".mcp.json": `{"mcpServers":{"local-only":{"command":"cmd"},"shared":{"command":"cmd","args":["/c","local.cmd"]}}}`,
	})
	result, err := restore.Restore(context.Background(), data, newHome, nil)
	if err != nil {
		t.Fatal(err)
	}
	if result.Failed > 0 {
		t.Fatalf("失败: %v", result.Errors)
	}
	if result.MergedItems != 1 || result.MergedFiles != 1 {
		t.Fatalf("合并计数 = %d 个文件 / %d 个条目，期望 1/1: %+v", result.MergedFiles, result.MergedItems, result)
	}

	raw, err := os.ReadFile(filepath.Join(newHome, ".mcp.json"))
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		MCPServers map[string]struct {
			Command string   `json:"command"`
			Args    []string `json:"args"`
		} `json:"mcpServers"`
	}
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("合并后不是合法 JSON: %v", err)
	}
	if _, ok := got.MCPServers["new-one"]; !ok {
		t.Error("缺失的服务器没有补入")
	}
	if _, ok := got.MCPServers["local-only"]; !ok {
		t.Error("本机独有的服务器被删除了")
	}
	if got.MCPServers["shared"].Args[0] != "/c" || got.MCPServers["shared"].Args[1] != "local.cmd" {
		t.Errorf("同名服务器被快照覆盖: %+v", got.MCPServers["shared"])
	}
}

// 目标文件里没有整段 mcpServers 时，整段补入。
func TestRestoreMCPAddsWholeSection(t *testing.T) {
	oldHome := makeHome(t, map[string]string{
		".copilot/mcp-config.json": `{"mcpServers":{"context7":{"url":"https://mcp.context7.com/mcp"}}}`,
	})
	data := buildSnapshot(t, oldHome)

	newHome := makeHome(t, map[string]string{
		".copilot/mcp-config.json": `{"theme":"dark"}`,
	})
	result, err := restore.Restore(context.Background(), data, newHome, nil)
	if err != nil {
		t.Fatal(err)
	}
	if result.MergedItems != 1 {
		t.Fatalf("合并条目 = %d, 期望 1: %+v", result.MergedItems, result)
	}
	raw, _ := os.ReadFile(filepath.Join(newHome, ".copilot", "mcp-config.json"))
	var got map[string]any
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	if got["theme"] != "dark" {
		t.Error("本机其他字段被改动")
	}
	servers, _ := got["mcpServers"].(map[string]any)
	if _, ok := servers["context7"]; !ok {
		t.Error("mcpServers 整段未补入")
	}
}

// VS Code 用 servers 字段，OpenCode 用 mcp 字段。
func TestRestoreMCPUsesToolSpecificKeys(t *testing.T) {
	oldHome := makeHome(t, map[string]string{
		"AppData/Roaming/Code/User/mcp.json": `{"servers":{"ctx":{"type":"http","url":"https://x"}},"inputs":[]}`,
		".config/opencode/opencode.json":     `{"mcp":{"memory":{"type":"local","command":["cmd"]}}}`,
	})
	data := buildSnapshot(t, oldHome)

	newHome := makeHome(t, map[string]string{
		"AppData/Roaming/Code/User/mcp.json": `{"servers":{"local":{"type":"stdio"}},"inputs":[{"id":"a"}]}`,
		".config/opencode/opencode.json":     `{"provider":{"x":{}}}`,
	})
	if _, err := restore.Restore(context.Background(), data, newHome, nil); err != nil {
		t.Fatal(err)
	}

	vs, _ := os.ReadFile(filepath.Join(newHome, "AppData", "Roaming", "Code", "User", "mcp.json"))
	var vsj struct {
		Servers map[string]any `json:"servers"`
		Inputs  []any          `json:"inputs"`
	}
	if err := json.Unmarshal(vs, &vsj); err != nil {
		t.Fatal(err)
	}
	if _, ok := vsj.Servers["ctx"]; !ok {
		t.Error("VS Code servers.ctx 未合并")
	}
	if _, ok := vsj.Servers["local"]; !ok {
		t.Error("VS Code 本机服务器被删除")
	}
	if len(vsj.Inputs) != 1 {
		t.Error("VS Code inputs 被改动")
	}

	oc, _ := os.ReadFile(filepath.Join(newHome, ".config", "opencode", "opencode.json"))
	var ocj struct {
		MCP      map[string]any `json:"mcp"`
		Provider map[string]any `json:"provider"`
	}
	if err := json.Unmarshal(oc, &ocj); err != nil {
		t.Fatal(err)
	}
	if _, ok := ocj.MCP["memory"]; !ok {
		t.Error("OpenCode mcp.memory 未合并")
	}
	if _, ok := ocj.Provider["x"]; !ok {
		t.Error("OpenCode provider 被改动")
	}
}

// Codex 的 TOML：只追加缺失的 [mcp_servers.x] 块，已有块一字不改。
func TestRestoreMergesCodexTOML(t *testing.T) {
	oldHome := makeHome(t, map[string]string{
		".codex/config.toml": `[mcp_servers.context7]
url = "https://mcp.context7.com/mcp"

[mcp_servers.playwright]
command = "cmd"
args = ["/c", "playwright-mcp.cmd"]
`,
	})
	data := buildSnapshot(t, oldHome)

	newHome := makeHome(t, map[string]string{
		".codex/config.toml": `model = "gpt-5"

[mcp_servers.playwright]
command = "cmd"
args = ["/c", "my-own-playwright.cmd"]
`,
	})
	result, err := restore.Restore(context.Background(), data, newHome, nil)
	if err != nil {
		t.Fatal(err)
	}
	if result.MergedItems != 1 {
		t.Fatalf("合并条目 = %d, 期望 1: %+v", result.MergedItems, result)
	}
	raw, _ := os.ReadFile(filepath.Join(newHome, ".codex", "config.toml"))
	text := string(raw)
	if !strings.Contains(text, `model = "gpt-5"`) {
		t.Error("本机原有配置丢失")
	}
	if !strings.Contains(text, "my-own-playwright.cmd") {
		t.Error("本机同名 MCP 被覆盖")
	}
	if strings.Count(text, "[mcp_servers.playwright]") != 1 {
		t.Errorf("重复写入了 playwright 块:\n%s", text)
	}
	if !strings.Contains(text, "[mcp_servers.context7]") {
		t.Errorf("缺失的 context7 未补入:\n%s", text)
	}
}

// 全新电脑：MCP 配置按普通文件整份写入，不做合并。
func TestRestoreMCPFreshHome(t *testing.T) {
	oldHome := makeHome(t, map[string]string{
		".mcp.json": `{"mcpServers":{"a":{"command":"cmd"}}}`,
	})
	data := buildSnapshot(t, oldHome)

	newHome := t.TempDir()
	result, err := restore.Restore(context.Background(), data, newHome, nil)
	if err != nil {
		t.Fatal(err)
	}
	if result.Written == 0 || result.MergedItems != 0 {
		t.Fatalf("全新机器应直接写入而不是合并: %+v", result)
	}
	raw, err := os.ReadFile(filepath.Join(newHome, ".mcp.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"a"`) {
		t.Errorf("MCP 配置内容不对: %s", raw)
	}
}

// 非 MCP 的普通配置文件仍然"本机优先"，不合并。
func TestRestoreKeepsNonMCPFiles(t *testing.T) {
	oldHome := makeHome(t, map[string]string{
		".claude/CLAUDE.md": "snapshot rules",
	})
	data := buildSnapshot(t, oldHome)
	newHome := makeHome(t, map[string]string{".claude/CLAUDE.md": "local rules"})

	result, err := restore.Restore(context.Background(), data, newHome, nil)
	if err != nil {
		t.Fatal(err)
	}
	if result.MergedFiles != 0 {
		t.Fatalf("普通文件不该走合并: %+v", result)
	}
	got, _ := os.ReadFile(filepath.Join(newHome, ".claude", "CLAUDE.md"))
	if string(got) != "local rules" {
		t.Fatalf("本机文件被改写: %q", got)
	}
}
