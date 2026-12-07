package tests

import (
	"archive/zip"
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/abluns/ai-backpack/internal/backup"
)

func makeFakeHome(t *testing.T, home string) {
	t.Helper()
	files := map[string]string{
		".agents/skills/code-review/SKILL.md":     "skill v2",
		".agents/skills/tdd/SKILL.md":             "tdd skill",
		".claude/CLAUDE.md":                       "claude rules",
		".claude/settings.json":                   `{"theme":"dark"}`,
		".claude/commands/commit.md":              "commit cmd",
		".claude/projects/proj1/memory/MEMORY.md": "project memory",
		".claude/projects/proj1/memory/detail.md": "detail memory",
		".claude/projects/proj1/session.jsonl":    "should be excluded",
		".claude/skills/code-review":              "LINK TARGET",
		".codex/AGENTS.md":                        "codex rules",
		".config/opencode/opencode.json":          `{}`,
		".config/opencode/plugins/rtk.ts":         "plugin",
		".mcp.json":                               `{"mcp":1}`,
		".cc-switch/settings.json":                `{}`,
		".workbuddy/SOUL.md":                      "soul",
		".workbuddy/user-abc-personal/MEMORY.md":  "personal memory",
		".hermes/memories/MEMORY.md":              "hermes memory",
	}
	for rel, content := range files {
		p := filepath.Join(home, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// 制造一个软链接（Windows 上失败则跳过，非致命）。
	_ = os.Symlink(filepath.Join(home, ".agents", "skills"), filepath.Join(home, ".claude", "skills-link"))
}

func TestCollectRules(t *testing.T) {
	home := t.TempDir()
	makeFakeHome(t, home)

	files, err := backup.Collect(home)
	if err != nil {
		t.Fatalf("Collect: %v", err)
	}
	got := make(map[string]bool)
	for _, f := range files {
		got[f.Snap] = true
	}

	want := []string{
		"agents/skills/code-review/SKILL.md",
		"agents/skills/tdd/SKILL.md",
		"claude/CLAUDE.md",
		"claude/commands/commit.md",
		"claude/projects/proj1/memory/MEMORY.md",
		"claude/projects/proj1/memory/detail.md",
		"codex/AGENTS.md",
		"opencode/opencode.json",
		"opencode/plugins/rtk.ts",
		"mcp.json",
		"cc-switch/settings.json",
		"workbuddy/SOUL.md",
		"workbuddy/personal/MEMORY.md",
		"hermes/memories/MEMORY.md",
	}
	for _, p := range want {
		if !got[p] {
			t.Errorf("缺少备份项 %s", p)
		}
	}

	excluded := []string{
		"claude/projects/proj1/session.jsonl",
	}
	for _, p := range excluded {
		if got[p] {
			t.Errorf("不应备份 %s", p)
		}
	}
	for snap := range got {
		if bytes.Contains([]byte(snap), []byte("skills-link")) {
			t.Errorf("链接被备份: %s", snap)
		}
	}
}

func TestBuildSnapshotWithExtras(t *testing.T) {
	home := t.TempDir()
	makeFakeHome(t, home)

	snap, err := backup.Build(home, "", []backup.ExtraFile{
		{Snap: "cc-switch/config-tables.json", Data: []byte(`{"version":1}`)},
	})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	if snap.Files == 0 {
		t.Fatal("快照为空")
	}

	zr, err := zip.NewReader(bytes.NewReader(snap.Data), int64(len(snap.Data)))
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, f := range zr.File {
		if f.Name == "cc-switch/config-tables.json" {
			found = true
		}
	}
	if !found {
		t.Fatal("额外文件未进入快照")
	}
}

func TestBuildEncrypted(t *testing.T) {
	home := t.TempDir()
	makeFakeHome(t, home)

	snap, err := backup.Build(home, "secret", nil)
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Ext(snap.Filename) != ".enc" {
		t.Fatalf("加密快照后缀 = %s", filepath.Ext(snap.Filename))
	}
	if bytes.Contains(snap.Data[:32], []byte("PK")) {
		t.Fatal("加密快照头部仍是明文 zip")
	}
}

func TestLocalPathMapping(t *testing.T) {
	home := `C:\Users\NewUser`
	cases := map[string]string{
		"agents/skills/tdd/SKILL.md":   filepath.Join(home, ".agents", "skills", "tdd", "SKILL.md"),
		"claude/CLAUDE.md":             filepath.Join(home, ".claude", "CLAUDE.md"),
		"opencode/opencode.json":       filepath.Join(home, ".config", "opencode", "opencode.json"),
		"mcp.json":                     filepath.Join(home, ".mcp.json"),
		"cc-switch/settings.json":      filepath.Join(home, ".cc-switch", "settings.json"),
		"workbuddy/personal/MEMORY.md": filepath.Join(home, ".workbuddy", "personal", "MEMORY.md"),
		"grok/config.toml":             filepath.Join(home, ".grok", "config.toml"),
		"gemini/settings.json":         filepath.Join(home, ".gemini", "settings.json"),
		"qwen/QWEN.md":                 filepath.Join(home, ".qwen", "QWEN.md"),
		"openclaw/openclaw.json":       filepath.Join(home, ".openclaw", "openclaw.json"),
		// Antigravity 的配置落在 ~/.gemini/ 下（与 Gemini CLI 共目录）。
		"antigravity/config/mcp_config.json":        filepath.Join(home, ".gemini", "config", "mcp_config.json"),
		"antigravity/antigravity-cli/settings.json": filepath.Join(home, ".gemini", "antigravity-cli", "settings.json"),
		// Zed 已不再备份，但旧快照里的 zed/ 仍应还原到原位置。
		"zed/settings.json":      filepath.Join(home, ".config", "zed", "settings.json"),
		"pi/mcp.json":            filepath.Join(home, ".pi", "agent", "mcp.json"),
		"omp/config.yml":         filepath.Join(home, ".omp", "agent", "config.yml"),
		"omp/commands/review.md": filepath.Join(home, ".omp", "agent", "commands", "review.md"),
		"dsh/credentials.yaml":   filepath.Join(home, ".dsh", ".credentials.yaml"),
		"vscode/settings.json":   filepath.Join(home, "AppData", "Roaming", "Code", "User", "settings.json"),
	}
	for snap, want := range cases {
		got, ok := backup.LocalPath(home, snap)
		if !ok {
			t.Fatalf("backup.LocalPath(%s) 拒绝", snap)
		}
		if got != want {
			t.Errorf("backup.LocalPath(%s) = %q, 期望 %q", snap, got, want)
		}
	}
	if _, ok := backup.LocalPath(home, "../evil"); ok {
		t.Fatal("越界路径未被拒绝")
	}
	// 快照里出现白名单之外的前缀时，不能落到主目录的任意位置。
	for _, snap := range []string{".ssh/authorized_keys", "AppData/Local/x", "unknown/file"} {
		if got, ok := backup.LocalPath(home, snap); ok {
			t.Fatalf("未知前缀 %s 未被拒绝，映射到 %q", snap, got)
		}
	}
}

func TestCollectSelected(t *testing.T) {
	home := t.TempDir()
	makeFakeHome(t, home)

	// 只选 claude.config 与 agents.skills，其余全部排除。
	files, err := backup.CollectSelected(home, map[string]bool{
		"agents.skills":    true,
		"claude.config":    true,
		"claude.commands":  false,
		"claude.memory":    false,
		"codex.config":     false,
		"hermes.config":    false,
		"hermes.memory":    false,
		"opencode.config":  false,
		"opencode.plugins": false,
		"zcode.config":     false,
		"zcode.memory":     false,
		"workbuddy.config": false,
		"workbuddy.memory": false,
		"copilot.config":   false,
		"codebuddy.config": false,
		"ccswitch.config":  false,
		"misc.global":      false,
	})
	if err != nil {
		t.Fatalf("CollectSelected: %v", err)
	}
	got := make(map[string]bool)
	for _, f := range files {
		got[f.Snap] = true
	}

	want := []string{
		"agents/skills/code-review/SKILL.md",
		"agents/skills/tdd/SKILL.md",
		"claude/CLAUDE.md",
		"claude/settings.json",
	}
	if len(got) != len(want) {
		t.Fatalf("收集数 = %d, 期望 %d: %v", len(got), len(want), got)
	}
	for _, w := range want {
		if !got[w] {
			t.Errorf("缺少 %s", w)
		}
	}
	for snap := range got {
		if strings.HasPrefix(snap, "claude/projects") || strings.HasPrefix(snap, "claude/commands") ||
			strings.HasPrefix(snap, "codex/") || strings.HasPrefix(snap, "mcp.json") {
			t.Errorf("被排除的子项不应出现: %s", snap)
		}
	}

	// nil selection 等价于 Collect（全量）。
	all, err := backup.CollectSelected(home, nil)
	if err != nil {
		t.Fatalf("CollectSelected(nil): %v", err)
	}
	full, err := backup.Collect(home)
	if err != nil {
		t.Fatalf("Collect: %v", err)
	}
	if len(all) != len(full) {
		t.Fatalf("nil selection 收集数 %d != 全量 %d", len(all), len(full))
	}
}

func TestDiscoverSources(t *testing.T) {
	home := t.TempDir()
	makeFakeHome(t, home)

	infos := backup.DiscoverSources(home)
	byID := make(map[string]backup.SourceInfo)
	for _, s := range infos {
		byID[s.ID] = s
	}
	if !byID["agents"].Found {
		t.Error("agents 应检测到")
	}
	if !byID["hermes"].Found {
		t.Error("hermes 应检测到")
	}
	for _, s := range infos {
		if s.ID == "copilot" && s.Found {
			t.Error("copilot 本机未安装，不应检测到")
		}
	}
	// claude 的三个子项都应检测到
	cl := byID["claude"]
	if len(cl.Parts) != 3 {
		t.Fatalf("claude parts = %d, 期望 3", len(cl.Parts))
	}
	for _, p := range cl.Parts {
		if !p.Found {
			t.Errorf("claude part %s 应检测到", p.ID)
		}
	}
	// 技能资源子项跟随技能目录出现，且可单独取消勾选。
	ag := byID["agents"]
	if len(ag.Parts) != 2 {
		t.Fatalf("agents parts = %d, 期望 2（技能文件 + 技能资源）", len(ag.Parts))
	}
	for _, p := range ag.Parts {
		if p.ID == "agents.assets" && !p.Found {
			t.Error("技能资源子项应随技能目录出现")
		}
	}
}

func TestCommonIDESources(t *testing.T) {
	home := t.TempDir()
	files := map[string]string{
		".grok/config.toml":                          "model = \"grok-4.7\"\n",
		".openclaw/openclaw.json":                    `{}`,
		".gemini/settings.json":                      `{}`,
		".gemini/antigravity-cli/settings.json":      `{}`,
		".gemini/config/mcp_config.json":             `{}`,
		".qwen/settings.json":                        `{}`,
		".pi/agent/mcp.json":                         `{}`,
		".omp/agent/config.yml":                      "model: x\n",
		".omp/agent/mcp.json":                        `{}`,
		".omp/agent/commands/review.md":              "review",
		".dsh/.credentials.yaml":                     "version: 1\n",
		".dsh/profiles/desktop/cordis.patch.yml":     "a: 1\n",
		"AppData/Roaming/Code/User/settings.json":    `{}`,
		"AppData/Roaming/Code/User/snippets/go.json": `{}`,
	}
	for rel, body := range files {
		p := filepath.Join(home, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	infos := backup.DiscoverSources(home)
	byID := make(map[string]backup.SourceInfo)
	for _, s := range infos {
		byID[s.ID] = s
	}
	for _, id := range []string{"grok", "openclaw", "gemini", "agy", "qwen", "pi", "omp", "dsh", "vscode"} {
		s, ok := byID[id]
		if !ok {
			t.Fatalf("缺少来源 %s", id)
		}
		if !s.Found {
			t.Errorf("%s 应检测到", id)
		}
		if len(s.Parts) == 0 {
			t.Errorf("%s 应有可勾选子项", id)
		}
	}

	collected, err := backup.CollectSelected(home, nil)
	if err != nil {
		t.Fatal(err)
	}
	got := make(map[string]bool)
	for _, f := range collected {
		got[f.Snap] = true
	}
	want := []string{
		"grok/config.toml",
		"openclaw/openclaw.json",
		"gemini/settings.json",
		"antigravity/antigravity-cli/settings.json",
		"antigravity/config/mcp_config.json",
		"qwen/settings.json",
		"omp/config.yml",
		"omp/mcp.json",
		"omp/commands/review.md",
		"pi/mcp.json",
		"dsh/credentials.yaml",
		"dsh/profiles/desktop/cordis.patch.yml",
		"vscode/settings.json",
		"vscode/snippets/go.json",
	}
	for _, w := range want {
		if !got[w] {
			t.Errorf("缺少收集项 %s（实际: %v）", w, got)
		}
	}

	// 快照路径必须能映射回原位置（新来源的还原对称性）。
	for _, snap := range want {
		abs, ok := backup.LocalPath(home, snap)
		if !ok {
			t.Fatalf("LocalPath(%s) 拒绝", snap)
		}
		if _, err := os.Stat(abs); err != nil {
			t.Errorf("LocalPath(%s) = %q，原文件不存在: %v", snap, abs, err)
		}
	}
}

func TestClaudeVariantsAndGitConfig(t *testing.T) {
	home := t.TempDir()
	files := map[string]string{
		".claude/CLAUDE.md":                "global",
		".claude/settings.json":            `{"a":1}`,
		".claude/settings.json-aiping":     `{"b":2}`,
		".claude/settings.json-openrouter": `{"c":3}`,
		".claude/config.json":              `{"d":4}`,
		".claude/statusline-command.sh":    "ignored",
		".config/git/ignore":               "*.log\n",
	}
	for rel, body := range files {
		p := filepath.Join(home, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	got, err := backup.CollectSelected(home, nil)
	if err != nil {
		t.Fatal(err)
	}
	snaps := make(map[string]bool)
	for _, f := range got {
		snaps[f.Snap] = true
	}
	want := []string{
		"claude/CLAUDE.md",
		"claude/settings.json",
		"claude/settings.json-aiping",
		"claude/settings.json-openrouter",
		"claude/config.json",
		"git/ignore",
	}
	for _, w := range want {
		if !snaps[w] {
			t.Errorf("缺少 %s（实际: %v）", w, snaps)
		}
	}
	if snaps["claude/statusline-command.sh"] {
		t.Error("前缀规则不应收集 settings.json 之外的文件")
	}

	// 反向映射必须回到原位置。
	for _, snap := range want {
		abs, ok := backup.LocalPath(home, snap)
		if !ok {
			t.Fatalf("LocalPath(%s) 拒绝", snap)
		}
		if _, err := os.Stat(abs); err != nil {
			t.Errorf("LocalPath(%s) = %q，原文件不存在", snap, abs)
		}
	}

	// 取消 claude.config 后，变体与 config.json 都不应再收集。
	sel := map[string]bool{}
	infos := backup.DiscoverSources(home)
	for _, s := range infos {
		for _, p := range s.Parts {
			sel[p.ID] = p.ID != "claude.config"
		}
	}
	filtered, err := backup.CollectSelected(home, sel)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range filtered {
		if strings.HasPrefix(f.Snap, "claude/") && f.Snap != "claude/projects" {
			t.Errorf("取消 claude.config 后仍收集到 %s", f.Snap)
		}
	}
}

func TestSelectedSemantics(t *testing.T) {
	// nil 视为全部纳入。
	if !backup.Selected(nil, "claude.config") {
		t.Error("nil selection 应视为选中")
	}
	// 缺 key 视为纳入（升级后新增子项默认备份）。
	sel := map[string]bool{"claude.config": false}
	if !backup.Selected(sel, "vscode.config") {
		t.Error("缺 key 的子项应视为选中")
	}
	// 显式 false 才排除，显式 true 纳入。
	if backup.Selected(sel, "claude.config") {
		t.Error("显式 false 应排除")
	}
	sel["claude.config"] = true
	if !backup.Selected(sel, "claude.config") {
		t.Error("显式 true 应纳入")
	}
}

func TestManifestHostnameAndPeek(t *testing.T) {
	home := t.TempDir()
	makeFakeHome(t, home)

	sel := map[string]bool{"misc.global": false}
	snap, err := backup.BuildSelected(home, "", sel, nil)
	if err != nil {
		t.Fatalf("BuildSelected: %v", err)
	}
	info, err := backup.PeekInfo(snap.Data)
	if err != nil {
		t.Fatalf("PeekInfo: %v", err)
	}
	if info.Device == "" {
		t.Error("manifest 应记录设备名（hostname）")
	}
	if info.CreatedAt == "" {
		t.Error("manifest 应记录备份时间")
	}
	if info.Files == 0 {
		t.Error("manifest 应包含文件条目")
	}
	// selection 只排除了 misc.global：不应出现在 selection 列表
	for _, p := range info.Selection {
		if p == "misc.global" {
			t.Error("被排除的 misc.global 不应出现在 selection 里")
		}
	}
	if info.Selection == nil {
		t.Error("带 selection 构建时 manifest 应记录 selection")
	}

	// 全量构建（nil selection）时 Selection 应为空。
	snapAll, err := backup.Build(home, "", nil)
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	infoAll, err := backup.PeekInfo(snapAll.Data)
	if err != nil {
		t.Fatalf("PeekInfo(all): %v", err)
	}
	if infoAll.Selection != nil {
		t.Errorf("全量构建 Selection 应为空, got %v", infoAll.Selection)
	}
}
