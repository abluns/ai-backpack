package tests

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/abluns/ai-backpack/internal/backup"
)

// write 在临时 home 下写一个文件。
func writeFile(t *testing.T, home, rel, body string) {
	t.Helper()
	p := filepath.Join(home, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// 会话索引、todo 这类状态文件不该进快照；memory/ 下的任意文件名都要进。
func TestCollectOnlyMemoryUnderProjects(t *testing.T) {
	home := t.TempDir()
	writeFile(t, home, ".claude/projects/p1/memory/MEMORY.md", "memory")
	writeFile(t, home, ".claude/projects/p1/memory/api-design.md", "decision")
	writeFile(t, home, ".claude/projects/p1/sessions-index.json", `{"entries":[]}`)
	writeFile(t, home, ".claude/projects/p1/prompt.txt", "text")
	writeFile(t, home, ".claude/projects/p1/todos/1.json", `{}`)
	writeFile(t, home, ".zcode/cli/memories/projects/x/memory/mcp-setup.md", "z")

	files, err := backup.Collect(home)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, f := range files {
		got[f.Snap] = true
	}
	for _, want := range []string{
		"claude/projects/p1/memory/MEMORY.md",
		"claude/projects/p1/memory/api-design.md",
		"zcode/cli/memories/projects/x/memory/mcp-setup.md",
	} {
		if !got[want] {
			t.Errorf("缺少 %s", want)
		}
	}
	for _, unwanted := range []string{
		"claude/projects/p1/sessions-index.json",
		"claude/projects/p1/prompt.txt",
		"claude/projects/p1/todos/1.json",
	} {
		if got[unwanted] {
			t.Errorf("不应备份 %s", unwanted)
		}
	}
}

// 技能资源（字体、图片）可以单独取消勾选，其余技能文件仍保留。
func TestSkillAssetsToggle(t *testing.T) {
	home := t.TempDir()
	writeFile(t, home, ".agents/skills/ui/SKILL.md", "skill")
	writeFile(t, home, ".agents/skills/ui/fonts/a.ttf", "font-bytes")
	writeFile(t, home, ".agents/skills/ui/preview.PNG", "img-bytes")

	all, err := backup.Collect(home)
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 3 {
		t.Fatalf("全量收集 %d 个，期望 3: %+v", len(all), all)
	}

	noAssets, err := backup.CollectSelected(home, map[string]bool{"agents.assets": false})
	if err != nil {
		t.Fatal(err)
	}
	if len(noAssets.Files) != 1 || noAssets.Files[0].Snap != "agents/skills/ui/SKILL.md" {
		t.Fatalf("跳过资源后应只剩 SKILL.md: %+v", noAssets.Files)
	}
}

// ~/.claude.json 备份时只保留配置，机器身份与统计不进快照。
func TestClaudeJSONSanitized(t *testing.T) {
	home := t.TempDir()
	raw := `{
	  "machineID": "machine-1",
	  "userID": "user-1",
	  "numStartups": 42,
	  "installMethod": "npm",
	  "mcpServers": {"context7": {"url": "https://mcp.context7.com/mcp"}},
	  "projects": {
	    "d:/work": {"mcpServers": {"memory": {"command": "cmd"}}, "allowedTools": ["Bash"], "lastCost": 1.23, "history": [{"display": "hi"}]},
	    "d:/empty": {"lastCost": 0.5}
	  }
	}`
	writeFile(t, home, ".claude.json", raw)

	snap, err := backup.Build(home, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	zr := mustZip(t, snap.Data)
	data := readZipFile(t, zr, "claude.json")
	var got map[string]any
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatalf("快照内 claude.json 不是合法 JSON: %v", err)
	}
	if _, ok := got["machineID"]; ok {
		t.Error("machineID 不应进快照")
	}
	if _, ok := got["numStartups"]; ok {
		t.Error("启动统计不应进快照")
	}
	if _, ok := got["mcpServers"]; !ok {
		t.Error("mcpServers 应保留")
	}
	projects, _ := got["projects"].(map[string]any)
	if projects == nil {
		t.Fatal("projects 应保留")
	}
	if _, ok := projects["d:/empty"]; ok {
		t.Error("没有配置项的项目不应保留")
	}
	entry, _ := projects["d:/work"].(map[string]any)
	if entry == nil {
		t.Fatal("d:/work 应保留")
	}
	if _, ok := entry["history"]; ok {
		t.Error("会话历史不应进快照")
	}
	if _, ok := entry["mcpServers"]; !ok {
		t.Error("项目级 mcpServers 应保留")
	}
}

// assertSnapsRoundTrip 断言快照条目都已收集，且能映射回本机路径。
func assertSnapsRoundTrip(t *testing.T, home string, got map[string]bool, want map[string]string) {
	t.Helper()
	for snap, rel := range want {
		if !got[snap] {
			t.Errorf("缺少 %s", snap)
			continue
		}
		target, ok := backup.LocalPath(home, snap)
		if !ok {
			t.Errorf("LocalPath(%s) 被拒绝", snap)
			continue
		}
		if target != filepath.Join(home, filepath.FromSlash(rel)) {
			t.Errorf("LocalPath(%s) = %q, 期望 %q", snap, target, rel)
		}
	}
}

// 新增来源要能收集，也要能映射回本机路径。
func TestNewSourcesRoundTrip(t *testing.T) {
	home := t.TempDir()
	writeFile(t, home, ".claude/agents/reviewer.md", "agent")
	writeFile(t, home, ".claude/keybindings.json", `{"bindings":[]}`)
	writeFile(t, home, ".config/opencode/agents/build.md", "agent")
	writeFile(t, home, ".omp/profiles/dev/agent/config.yml", "model: x\n")
	writeFile(t, home, "AppData/Roaming/Code - Insiders/User/mcp.json", `{"servers":{}}`)
	writeFile(t, home, "AppData/Roaming/Claude/claude_desktop_config.json", `{"mcpServers":{}}`)

	files, err := backup.Collect(home)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, f := range files {
		got[f.Snap] = true
	}
	want := map[string]string{
		"claude/agents/reviewer.md":                 ".claude/agents/reviewer.md",
		"claude/keybindings.json":                   ".claude/keybindings.json",
		"opencode/agents/build.md":                  ".config/opencode/agents/build.md",
		"omp-profiles/dev/agent/config.yml":         ".omp/profiles/dev/agent/config.yml",
		"vscode-insiders/mcp.json":                  "AppData/Roaming/Code - Insiders/User/mcp.json",
		"claude-desktop/claude_desktop_config.json": "AppData/Roaming/Claude/claude_desktop_config.json",
	}
	assertSnapsRoundTrip(t, home, got, want)
	if got["claude/plugins/installed_plugins.json"] || got["claude/plugins/plugin-catalog-cache.json"] {
		t.Error("插件目录内的文件不应备份")
	}
}

// 编辑器/工具留下的备份与临时文件不属于配置，任何位置都不备份。
func TestJunkFilesExcluded(t *testing.T) {
	home := t.TempDir()
	junk := []string{
		".claude/settings.json.bak",
		".claude/settings.json.old",
		".mcp.json.bak",
		".codex/config.toml.orig",
		".agents/skills/ui/SKILL.md~",
		".workbuddy/mcp.json.tmp",
		".claude/CLAUDE.md.bak",
	}
	for _, rel := range junk {
		writeFile(t, home, rel, "junk")
	}
	// 有效配置不是备份文件，必须保留。
	writeFile(t, home, ".claude/settings.json", `{}`)
	writeFile(t, home, ".claude/keybindings.json", `{}`)
	writeFile(t, home, ".claude/CLAUDE.md", "rules")

	files, err := backup.Collect(home)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, f := range files {
		got[f.Snap] = true
	}
	for _, want := range []string{"claude/settings.json", "claude/keybindings.json", "claude/CLAUDE.md"} {
		if !got[want] {
			t.Errorf("有效配置缺失: %s", want)
		}
	}
	// 直接按快照路径后缀断言，避免路径映射算错时漏检。
	for snap := range got {
		if isJunk(snap) {
			t.Errorf("垃圾文件被备份: %s", snap)
		}
	}
}

func isJunk(snap string) bool {
	for _, suf := range []string{".bak", ".old", ".orig", ".tmp", "~"} {
		if strings.HasSuffix(snap, suf) {
			return true
		}
	}
	return false
}

// SSH 目录整目录备份，并能映射回本机路径。
func TestSSHDirectory(t *testing.T) {
	home := t.TempDir()
	for rel, body := range map[string]string{
		".ssh/config":         "Host github.com",
		".ssh/id_ed25519":     "PRIVATE KEY",
		".ssh/id_ed25519.pub": "ssh-ed25519 AAAA",
		".ssh/known_hosts":    "github.com ssh-ed25519",
	} {
		writeFile(t, home, rel, body)
	}

	all, err := backup.Collect(home)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, f := range all {
		got[f.Snap] = true
	}
	want := map[string]string{
		"ssh/config":         ".ssh/config",
		"ssh/id_ed25519":     ".ssh/id_ed25519",
		"ssh/id_ed25519.pub": ".ssh/id_ed25519.pub",
		"ssh/known_hosts":    ".ssh/known_hosts",
	}
	assertSnapsRoundTrip(t, home, got, want)

	// 来源发现：本机存在时应标记为 found。
	var sshFound bool
	for _, s := range backup.DiscoverSources(home) {
		if s.ID != "ssh" {
			continue
		}
		sshFound = true
		if !s.Found {
			t.Error("本机存在 .ssh，来源应标记为 found")
		}
		if len(s.Parts) != 1 {
			t.Errorf("ssh 来源应有 1 个子项，实际 %d", len(s.Parts))
		}
	}
	if !sshFound {
		t.Error("DiscoverSources 缺少 ssh 来源")
	}
}

// 内容指纹只随内容变化：条目顺序不同不影响结果，内容变了就不同。
func TestFingerprintStable(t *testing.T) {
	a := []backup.Entry{{Path: "a", SHA256: "1"}, {Path: "b", SHA256: "2"}}
	b := []backup.Entry{{Path: "b", SHA256: "2"}, {Path: "a", SHA256: "1"}}
	if backup.Fingerprint(a) != backup.Fingerprint(b) {
		t.Fatal("顺序不同应得到相同指纹")
	}
	c := []backup.Entry{{Path: "a", SHA256: "1"}, {Path: "b", SHA256: "3"}}
	if backup.Fingerprint(a) == backup.Fingerprint(c) {
		t.Fatal("内容变化应改变指纹")
	}
	if backup.Fingerprint(a) != backup.Fingerprint(append(a, backup.Entry{Path: "manifest.json", SHA256: "x"})) {
		t.Fatal("manifest.json 不应参与指纹")
	}
}

// Magpie 只收配置、凭据与记忆：供应商、设置、密钥、资源库、记忆、插件、
// 登录与同步设置。目录规则内的锁文件、运行状态、缓存与被排除目录仍跳过。
func TestMagpieSource(t *testing.T) {
	home := t.TempDir()
	for rel, body := range map[string]string{
		".config/magpie/providers.json":                                  `{"providers":[]}`,
		".config/magpie/settings.json":                                   `{"theme":"system"}`,
		".config/magpie/profiles.json":                                   `{}`,
		".config/magpie/caller-keys.json":                                `[]`,
		".config/magpie/account-groups.json":                             `[]`,
		".config/magpie/library.json":                                    `{"mcp":[]}`,
		".config/magpie/library/instructions.md":                         "# instructions\n",
		".config/magpie/library/plugin-native.json":                      `{}`,
		".config/magpie/library/skills/ui/SKILL.md":                      "# skill\n",
		".config/magpie/library/skills/ui/plugins/nested.txt":            "nested plugins\n",
		".config/magpie/library/plugins/wiki/.claude-plugin/plugin.json": `{"name":"wiki"}`,
		".config/magpie/library/plugins/wiki/skills/read/SKILL.md":       "# read\n",
		".config/magpie/library/skills/ui/Cargo.lock":                    "version = 4\n",
		".config/magpie/library/skills/ui/Gemfile":                       "source 'https://rubygems.org'\n",
		".config/magpie/library/skills/ui/Gemfile.lock":                  "GEM\n",
		".config/magpie/memory/index.json":                               `{"memories":[]}`,
		".config/magpie/memory/m_cf39b0f3a448.md":                        "# memory\n",
		".config/magpie/memory/meta.json":                                `{}`,
		".config/magpie/plugins.json":                                    `{"plugins":[]}`,
		".config/magpie/plugins.yml":                                     "preset: all\n",
		".config/magpie/plugin-auth.json":                                `{}`,
		".config/magpie/logins.json":                                     `[]`,
		".config/magpie/sync.json":                                       `{"url":"https://dav.example.com"}`,
		".config/magpie/autobackup.json":                                 `{"hours":6}`,
		// 以下都位于目录规则内，用于验证遍历时的排除逻辑。
		".config/magpie/library/plugin-native.json.lock":             "",
		".config/magpie/memory/meta.json.lock":                       "",
		".config/magpie/memory/meta.json.bak":                        `{}`,
		".config/magpie/library/usage.jsonl":                         "{}\n",
		".config/magpie/library/cache/index.json":                    `{}`,
		".config/magpie/library/sessions/s.json":                     `{}`,
		".config/magpie/library/backups/old.json":                    `{}`,
		".config/magpie/library/plugins/node_modules/pkg/index.js":   "module.exports = 1\n",
		".config/magpie/library/.downloads/magpie-skill-1/SKILL.md":  "# cached\n",
		".config/magpie/library/.installing/magpie-skill-2/SKILL.md": "# staging\n",
		".config/magpie/mcp-hub-servers.json":                        `{}`,
	} {
		writeFile(t, home, rel, body)
	}

	collected, err := backup.Collect(home)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, f := range collected {
		got[f.Snap] = true
	}

	want := map[string]string{
		"magpie/providers.json":                                  ".config/magpie/providers.json",
		"magpie/settings.json":                                   ".config/magpie/settings.json",
		"magpie/profiles.json":                                   ".config/magpie/profiles.json",
		"magpie/caller-keys.json":                                ".config/magpie/caller-keys.json",
		"magpie/account-groups.json":                             ".config/magpie/account-groups.json",
		"magpie/library.json":                                    ".config/magpie/library.json",
		"magpie/library/instructions.md":                         ".config/magpie/library/instructions.md",
		"magpie/library/skills/ui/SKILL.md":                      ".config/magpie/library/skills/ui/SKILL.md",
		"magpie/library/plugins/wiki/.claude-plugin/plugin.json": ".config/magpie/library/plugins/wiki/.claude-plugin/plugin.json",
		"magpie/library/plugins/wiki/skills/read/SKILL.md":       ".config/magpie/library/plugins/wiki/skills/read/SKILL.md",
		"magpie/library/skills/ui/Cargo.lock":                    ".config/magpie/library/skills/ui/Cargo.lock",
		"magpie/library/skills/ui/Gemfile.lock":                  ".config/magpie/library/skills/ui/Gemfile.lock",
		"magpie/memory/index.json":                               ".config/magpie/memory/index.json",
		"magpie/memory/m_cf39b0f3a448.md":                        ".config/magpie/memory/m_cf39b0f3a448.md",
		"magpie/memory/meta.json":                                ".config/magpie/memory/meta.json",
		"magpie/plugins.json":                                    ".config/magpie/plugins.json",
		"magpie/plugins.yml":                                     ".config/magpie/plugins.yml",
		"magpie/plugin-auth.json":                                ".config/magpie/plugin-auth.json",
		"magpie/logins.json":                                     ".config/magpie/logins.json",
		"magpie/sync.json":                                       ".config/magpie/sync.json",
		"magpie/autobackup.json":                                 ".config/magpie/autobackup.json",
	}
	assertSnapsRoundTrip(t, home, got, want)

	for _, snap := range []string{
		"magpie/library/plugin-native.json",
		"magpie/library/plugin-native.json.lock",
		"magpie/memory/meta.json.lock",
		"magpie/memory/meta.json.bak",
		"magpie/library/usage.jsonl",
		"magpie/library/cache/index.json",
		"magpie/library/sessions/s.json",
		"magpie/library/backups/old.json",
		"magpie/library/plugins/node_modules/pkg/index.js",
		"magpie/library/skills/ui/plugins/nested.txt",
		"magpie/library/.downloads/magpie-skill-1/SKILL.md",
		"magpie/library/.installing/magpie-skill-2/SKILL.md",
		"magpie/mcp-hub-servers.json",
	} {
		if got[snap] {
			t.Errorf("不应备份 %s", snap)
		}
	}

	// 来源发现：Magpie 存在时应标记为 found，八个子项都可勾选。
	byID := map[string]backup.SourceInfo{}
	for _, s := range backup.DiscoverSources(home) {
		byID[s.ID] = s
	}
	magpie, ok := byID["magpie"]
	if !ok {
		t.Fatal("DiscoverSources 缺少 magpie 来源")
	}
	if !magpie.Found {
		t.Error("本机存在 .config/magpie，来源应标记为 found")
	}
	wantParts := []string{
		"magpie.providers",
		"magpie.settings",
		"magpie.keys",
		"magpie.library",
		"magpie.memory",
		"magpie.plugins",
		"magpie.logins",
		"magpie.sync",
	}
	if len(magpie.Parts) != len(wantParts) {
		t.Fatalf("magpie parts = %d, 期望 %d", len(magpie.Parts), len(wantParts))
	}
	foundParts := map[string]bool{}
	for _, p := range magpie.Parts {
		foundParts[p.ID] = true
		if !p.Found {
			t.Errorf("magpie part %s 应检测到", p.ID)
		}
	}
	for _, id := range wantParts {
		if !foundParts[id] {
			t.Errorf("magpie 缺少子项 %s", id)
		}
	}

	// 取消供应商与密钥子项后，设置、配置档等其余内容仍保留。
	filtered, err := backup.CollectSelected(home, map[string]bool{
		"magpie.providers": false,
		"magpie.keys":      false,
	})
	if err != nil {
		t.Fatal(err)
	}
	filteredSnaps := map[string]bool{}
	for _, f := range filtered.Files {
		filteredSnaps[f.Snap] = true
	}
	if filteredSnaps["magpie/providers.json"] {
		t.Error("取消 magpie.providers 后仍收集到 providers.json")
	}
	if filteredSnaps["magpie/caller-keys.json"] || filteredSnaps["magpie/account-groups.json"] {
		t.Error("取消 magpie.keys 后仍收集到密钥或账号分组")
	}
	if !filteredSnaps["magpie/settings.json"] || !filteredSnaps["magpie/profiles.json"] {
		t.Error("取消供应商与密钥后，设置与配置档应保留")
	}
}

// TestReadmeSourceOrder 确认 README 备份来源表与界面来源顺序一致。
func TestReadmeSourceOrder(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "README.md"))
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(string(data), "\n")
	start := -1
	for i, line := range lines {
		if strings.TrimSpace(line) == "| 来源 | 备份内容 |" {
			start = i + 2
			break
		}
	}
	if start < 0 {
		t.Fatal("README 缺少备份来源表")
	}
	var rows []string
	for _, line := range lines[start:] {
		if !strings.HasPrefix(strings.TrimSpace(line), "|") {
			break
		}
		parts := strings.Split(line, "|")
		if len(parts) < 2 {
			break
		}
		rows = append(rows, strings.TrimSpace(parts[1]))
	}
	infos := backup.DiscoverSources(t.TempDir())
	if len(rows) != len(infos) {
		t.Fatalf("README 来源表 %d 行，期望 %d 行", len(rows), len(infos))
	}
	for i, info := range infos {
		want := strings.ReplaceAll(strings.ReplaceAll(info.Title, " (", "（"), ")", "）")
		got := strings.ReplaceAll(rows[i], "`", "")
		if !strings.HasPrefix(got, want) {
			t.Errorf("README 来源表第 %d 行 = %q，期望以 %q 开头", i+1, rows[i], want)
		}
	}
}

// TestMagpieRuntimeExclusionsScopedToLibrary 确认 Magpie 资源库缓存排除不会误伤其他来源。
func TestMagpieRuntimeExclusionsScopedToLibrary(t *testing.T) {
	home := t.TempDir()
	writeFile(t, home, ".claude/skills/demo/.downloads/keep.md", "keep download\n")
	writeFile(t, home, ".claude/skills/demo/plugin-native.json", `{}`)

	files, err := backup.Collect(home)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, f := range files {
		got[f.Snap] = true
	}
	for _, snap := range []string{
		"claude/skills/demo/.downloads/keep.md",
		"claude/skills/demo/plugin-native.json",
	} {
		if !got[snap] {
			t.Errorf("Magpie 专用排除不应跳过其他来源的 %s", snap)
		}
	}
}

// TestSourceOrder 确认高频且多子项的来源排在前面，Magpie 不落在列表末尾。
func TestSourceOrder(t *testing.T) {
	infos := backup.DiscoverSources(t.TempDir())
	want := []string{
		"claude", "codex", "opencode", "magpie", "ccswitch", "agents", "workbuddy",
		"qoder", "hermes", "zcode", "omp", "gemini", "grok", "copilot", "codebuddy",
		"claudedesktop", "vscode", "agy", "pi", "dsh", "openclaw", "misc", "ssh",
	}
	if len(infos) != len(want) {
		t.Fatalf("来源数 = %d，期望 %d", len(infos), len(want))
	}
	for i, id := range want {
		if infos[i].ID != id {
			t.Errorf("来源第 %d 位 = %s，期望 %s", i+1, infos[i].ID, id)
		}
	}
}

func mustZip(t *testing.T, data []byte) *zip.Reader {
	t.Helper()
	r, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func readZipFile(t *testing.T, zr *zip.Reader, name string) []byte {
	t.Helper()
	for _, f := range zr.File {
		if f.Name != name {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		defer rc.Close()
		var buf bytes.Buffer
		if _, err := buf.ReadFrom(rc); err != nil {
			t.Fatal(err)
		}
		return buf.Bytes()
	}
	t.Fatalf("快照缺少 %s", name)
	return nil
}
