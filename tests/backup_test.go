package tests

import (
	"archive/zip"
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/abluns/ai-backpack/internal/backup"
	"github.com/abluns/ai-backpack/internal/restore"
)

func makeFakeHome(t *testing.T, home string) {
	t.Helper()
	files := map[string]string{
		".agents/skills/code-review/SKILL.md":               "skill v2",
		".agents/skills/tdd/SKILL.md":                       "tdd skill",
		".claude/CLAUDE.md":                                 "claude rules",
		".claude/settings.json":                             `{"theme":"dark"}`,
		".claude/commands/commit.md":                        "commit cmd",
		".claude/projects/proj1/memory/MEMORY.md":           "project memory",
		".claude/projects/proj1/memory/detail.md":           "detail memory",
		".claude/projects/proj1/session.jsonl":              "should be excluded",
		".claude/skills/code-review":                        "LINK TARGET",
		".codex/AGENTS.md":                                  "codex rules",
		".config/opencode/opencode.json":                    `{}`,
		".mcp.json":                                         `{"mcp":1}`,
		".cc-switch/settings.json":                          `{}`,
		".workbuddy/SOUL.md":                                "soul",
		".workbuddy/plugins/installed_plugins.json":         `{"plugins":{"a@m":[]}}`,
		".workbuddy/plugins/marketplaces/demo/bin/tool.exe": "marketplace binary",
		".workbuddy/user-abc-personal/MEMORY.md":            "personal memory",
		".hermes/memories/MEMORY.md":                        "hermes memory",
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
		"workbuddy/plugins/marketplaces/demo/bin/tool.exe",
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

func TestCollectSkipsWindowsJunction(t *testing.T) {
	home, _ := makeJunctionHome(t)

	files, err := backup.Collect(home)
	if err != nil {
		t.Fatalf("Collect: %v", err)
	}
	found := false
	for _, f := range files {
		if strings.HasPrefix(f.Snap, "claude/skills/") {
			t.Errorf("junction 内容被当作普通文件: %s", f.Snap)
		}
		if f.Snap == "agents/skills/ask-matt/SKILL.md" {
			found = true
		}
	}
	if !found {
		t.Error("缺少真实技能文件 agents/skills/ask-matt/SKILL.md")
	}
}

// makeJunctionHome 造一个「技能真身 + 目录 junction」的主目录，返回 junction 路径。
func makeJunctionHome(t *testing.T) (home, link string) {
	t.Helper()
	home = t.TempDir()
	target := filepath.Join(home, ".agents", "skills", "ask-matt")
	if err := os.MkdirAll(target, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(target, "SKILL.md"), []byte("skill"), 0o644); err != nil {
		t.Fatal(err)
	}
	linkDir := filepath.Join(home, ".claude", "skills")
	if err := os.MkdirAll(linkDir, 0o755); err != nil {
		t.Fatal(err)
	}
	link = filepath.Join(linkDir, "ask-matt")
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", link, target).CombinedOutput(); err != nil {
		t.Skipf("无法创建 junction: %v (%s)", err, out)
	}
	return home, link
}

// 收集时只忽略 junction 条目不读取其内容，不再把链接记入清单。
func TestCollectSkipsJunctionEntry(t *testing.T) {
	home, _ := makeJunctionHome(t)

	res, err := backup.CollectSelected(home, nil)
	if err != nil {
		t.Fatalf("CollectSelected: %v", err)
	}
	for _, f := range res.Files {
		if strings.HasPrefix(f.Snap, "claude/skills/ask-matt") {
			t.Errorf("junction 不应被当作普通文件或链接收集: %s", f.Snap)
		}
	}
}

// 恢复不再重建目录链接：快照里只恢复真实技能文件，不自动生成 .claude/skills 链接。
func TestRestoreDoesNotRebuildLinks(t *testing.T) {
	src, _ := makeJunctionHome(t)

	snap, err := backup.Build(src, "", nil)
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	plain, err := restore.OpenSnapshot(snap.Data, "")
	if err != nil {
		t.Fatalf("OpenSnapshot: %v", err)
	}
	dst := t.TempDir()
	res, err := restore.Restore(context.Background(), plain, dst, nil)
	if err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if res.Failed > 0 {
		t.Fatalf("恢复失败: %v", res.Errors)
	}
	link := filepath.Join(dst, ".claude", "skills", "ask-matt")
	if _, err := os.Lstat(link); !os.IsNotExist(err) {
		t.Errorf("恢复不应自动重建目录链接: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(dst, ".agents", "skills", "ask-matt", "SKILL.md"))
	if err != nil || string(data) != "skill" {
		t.Errorf("真实技能文件未恢复: %q %v", data, err)
	}
}

// 本机已有同名条目时保持不动，避免覆盖用户自己的目录。
func TestRestoreKeepsExistingLocalEntry(t *testing.T) {
	src, _ := makeJunctionHome(t)

	snap, err := backup.Build(src, "", nil)
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	plain, err := restore.OpenSnapshot(snap.Data, "")
	if err != nil {
		t.Fatalf("OpenSnapshot: %v", err)
	}
	dst := t.TempDir()
	// 本机已有一个真实的同名目录，恢复不应动它。
	existing := filepath.Join(dst, ".claude", "skills", "ask-matt")
	if err := os.MkdirAll(existing, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(existing, "local.md"), []byte("mine"), 0o644); err != nil {
		t.Fatal(err)
	}

	res, err := restore.Restore(context.Background(), plain, dst, nil)
	if err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if res.Failed > 0 {
		t.Fatalf("恢复失败: %v", res.Errors)
	}
	if _, err := os.Lstat(existing); err != nil {
		t.Fatalf("本机目录被破坏: %v", err)
	}
	if data, err := os.ReadFile(filepath.Join(existing, "local.md")); err != nil || string(data) != "mine" {
		t.Errorf("本机内容被改动: %q %v", data, err)
	}
}

// 插件与扩展属于各 IDE 的安装行为：任何层级的 plugins/plugin/extensions 目录都不进快照，
// 清单文件同样跳过。用例全部放在白名单递归目录内部，确保断言真正生效。
func TestPluginsAndExtensionsNeverBackedUp(t *testing.T) {
	home := t.TempDir()
	files := map[string]string{
		// opencode 的 agents 是递归白名单目录，其内的 plugins 子目录必须被跳过。
		".config/opencode/agents/reviewer.md":            "agent",
		".config/opencode/agents/plugins/x.js":           "plugin",
		".config/opencode/agents/vendor/plugin/deep.js":  "nested plugin dir",
		".config/opencode/agents/vendor/extensions/e.js": "nested ext dir",
		// 技能目录下的 extensions 同理。
		".agents/skills/demo/SKILL.md":        "skill",
		".agents/skills/demo/extensions/y.js": "ext",
		// WorkBuddy 个人目录是独立遍历路径，曾经漏掉目录级排除。
		".workbuddy/user-abc-personal/MEMORY.md":              "memory",
		".workbuddy/user-abc-personal/plugins/z.js":           "plugin",
		".workbuddy/user-abc-personal/installed_plugins.json": `{"plugins":{}}`,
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

	filesOut, err := backup.Collect(home)
	if err != nil {
		t.Fatalf("Collect: %v", err)
	}
	got := make(map[string]bool, len(filesOut))
	for _, f := range filesOut {
		got[f.Snap] = true
	}
	for _, want := range []string{
		"opencode/agents/reviewer.md",
		"agents/skills/demo/SKILL.md",
		"workbuddy/personal/MEMORY.md",
	} {
		if !got[want] {
			t.Errorf("同级正常文件应备份: %s", want)
		}
	}
	for _, unwanted := range []string{
		"opencode/agents/plugins/x.js",
		"opencode/agents/vendor/plugin/deep.js",
		"opencode/agents/vendor/extensions/e.js",
		"agents/skills/demo/extensions/y.js",
		"workbuddy/personal/plugins/z.js",
		"workbuddy/personal/installed_plugins.json",
	} {
		if got[unwanted] {
			t.Errorf("不应备份 %s", unwanted)
		}
	}
}

// 插件市场缓存、扫描时间戳、字节码缓存与含绝对路径的插件清单都不进快照。
func TestExcludedCachesAndState(t *testing.T) {
	home := t.TempDir()
	files := map[string]string{
		".workbuddy/plugins/.last_inuse_sweep":              "1796604629616",
		".workbuddy/plugins/installed_plugins.json":         `{"plugins":{}}`,
		".workbuddy/plugins/known_marketplaces.json":        `{"m":{"installLocation":"C:\\Users\\x"}}`,
		".workbuddy/plugins/configured-plugins.json":        `{"version":1}`,
		".workbuddy/plugins/marketplaces/demo/bin/tool.exe": "binary",
		".workbuddy/teams/dev/config.json":                  `{"name":"dev"}`,
		".workbuddy/teams/dev/inboxes/lead.json":            `[{"text":"chat"}]`,
		".workbuddy/user-abc-personal/workspace-state.json": `{"onboardingCompletedAt":"2026-07-25T13:54:36Z"}`,
		".agents/skills/demo/scripts/__pycache__/core.pyc":  "bytecode",
		".agents/skills/demo/SKILL.md":                      "skill",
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

	collected, err := backup.Collect(home)
	if err != nil {
		t.Fatalf("Collect: %v", err)
	}
	got := make(map[string]bool, len(collected))
	for _, f := range collected {
		got[f.Snap] = true
	}
	for _, want := range []string{
		"workbuddy/teams/dev/config.json",
		"agents/skills/demo/SKILL.md",
	} {
		if !got[want] {
			t.Errorf("缺少备份项 %s", want)
		}
	}
	for _, unwanted := range []string{
		"workbuddy/plugins/.last_inuse_sweep",
		"workbuddy/plugins/installed_plugins.json",
		"workbuddy/plugins/known_marketplaces.json",
		"workbuddy/plugins/configured-plugins.json",
		"workbuddy/teams/dev/inboxes/lead.json",
		"workbuddy/personal/workspace-state.json",
		"workbuddy/plugins/marketplaces/demo/bin/tool.exe",
		"agents/skills/demo/scripts/__pycache__/core.pyc",
	} {
		if got[unwanted] {
			t.Errorf("不应备份 %s", unwanted)
		}
	}
}

// 目标在主目录之外的链接不再记录，也不会在快照里留下该链接条目。
func TestCollectSkipsLinkOutsideHome(t *testing.T) {
	home := t.TempDir()
	outside := filepath.Join(t.TempDir(), "elsewhere")
	if err := os.MkdirAll(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	linkDir := filepath.Join(home, ".claude", "skills")
	if err := os.MkdirAll(linkDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("cmd", "/c", "mklink", "/J",
		filepath.Join(linkDir, "outside"), outside).CombinedOutput(); err != nil {
		t.Skipf("无法创建 junction: %v (%s)", err, out)
	}

	files, err := backup.Collect(home)
	if err != nil {
		t.Fatalf("Collect: %v", err)
	}
	for _, f := range files {
		if strings.HasPrefix(f.Snap, "claude/skills/outside") {
			t.Errorf("主目录外的链接条目不应进快照: %s", f.Snap)
		}
	}
}

// 白名单入口本身是指向主目录外的 junction 时，链接条目整体跳过：
// 不跟随、不读取目标内容，也不记录链接。
func TestSkillsJunctionOutsideHomeSkipped(t *testing.T) {
	home := t.TempDir()
	outside := filepath.Join(t.TempDir(), "skills-real")
	if err := os.MkdirAll(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outside, "SKILL.md"), []byte("skill"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(home, ".agents"), 0o755); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("cmd", "/c", "mklink", "/J",
		filepath.Join(home, ".agents", "skills"), outside).CombinedOutput(); err != nil {
		t.Skipf("无法创建 junction: %v (%s)", err, out)
	}

	files, err := backup.Collect(home)
	if err != nil {
		t.Fatalf("Collect: %v", err)
	}
	for _, f := range files {
		if strings.HasPrefix(f.Snap, "agents/skills/") {
			t.Errorf("指向主目录外的链接入口不应被跟随或收集: %s", f.Snap)
		}
	}
}

// ZCode 的 v2 配置与凭据必须收集：它们是真实存在的用户配置。
func TestZCodeV2ConfigCollected(t *testing.T) {
	home := t.TempDir()
	for _, rel := range []string{
		".zcode/v2/config.json",
		".zcode/v2/provider_config.json",
		".zcode/v2/credentials.json",
	} {
		p := filepath.Join(home, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(`{}`), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	files, err := backup.Collect(home)
	if err != nil {
		t.Fatalf("Collect: %v", err)
	}
	got := make(map[string]bool, len(files))
	for _, f := range files {
		got[f.Snap] = true
	}
	for _, want := range []string{
		"zcode/v2/config.json",
		"zcode/v2/provider_config.json",
		"zcode/v2/credentials.json",
	} {
		if !got[want] {
			t.Errorf("缺少备份项 %s", want)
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
		"agents/skills/tdd/SKILL.md":         filepath.Join(home, ".agents", "skills", "tdd", "SKILL.md"),
		"claude/CLAUDE.md":                   filepath.Join(home, ".claude", "CLAUDE.md"),
		"opencode/opencode.json":             filepath.Join(home, ".config", "opencode", "opencode.json"),
		"mcp.json":                           filepath.Join(home, ".mcp.json"),
		"cc-switch/settings.json":            filepath.Join(home, ".cc-switch", "settings.json"),
		"workbuddy/personal/MEMORY.md":       filepath.Join(home, ".workbuddy", "personal", "MEMORY.md"),
		"grok/config.toml":                   filepath.Join(home, ".grok", "config.toml"),
		"gemini/settings.json":               filepath.Join(home, ".gemini", "settings.json"),
		"qoder/AGENTS.md":                    filepath.Join(home, ".qoder-cn", "AGENTS.md"),
		"qoder/commands/review.md":           filepath.Join(home, ".qoder-cn", "commands", "review.md"),
		"qoder/projects/demo/memory/note.md": filepath.Join(home, ".qoder-cn", "projects", "demo", "memory", "note.md"),
		"openclaw/openclaw.json":             filepath.Join(home, ".openclaw", "openclaw.json"),
		// Antigravity 的配置落在 ~/.gemini/ 下（与 Gemini CLI 共目录）。
		"antigravity/config/mcp_config.json":        filepath.Join(home, ".gemini", "config", "mcp_config.json"),
		"antigravity/antigravity-cli/settings.json": filepath.Join(home, ".gemini", "antigravity-cli", "settings.json"),
		"pi/mcp.json":                   filepath.Join(home, ".pi", "agent", "mcp.json"),
		"pi/skills/review/SKILL.md":     filepath.Join(home, ".pi", "agent", "skills", "review", "SKILL.md"),
		"omp/config.yml":                filepath.Join(home, ".omp", "agent", "config.yml"),
		"omp/commands/review.md":        filepath.Join(home, ".omp", "agent", "commands", "review.md"),
		"omp/skills/tdd/SKILL.md":       filepath.Join(home, ".omp", "agent", "skills", "tdd", "SKILL.md"),
		"dsh/credentials.yaml":          filepath.Join(home, ".dsh", ".credentials.yaml"),
		"dsh/settings.yaml":             filepath.Join(home, ".dsh", "settings.yaml"),
		"dsh/.env":                      filepath.Join(home, ".dsh", ".env"),
		"dsh/skills/review/SKILL.md":    filepath.Join(home, ".dsh", "skills", "review", "SKILL.md"),
		"hermes/.env":                   filepath.Join(home, ".hermes", ".env"),
		"gemini/.env":                   filepath.Join(home, ".gemini", ".env"),
		"openclaw/workspace/AGENTS.md":  filepath.Join(home, ".openclaw", "workspace", "AGENTS.md"),
		"copilot/settings.json":         filepath.Join(home, ".copilot", "settings.json"),
		"codebuddy/settings.json":       filepath.Join(home, ".codebuddy", "settings.json"),
		"zcode/v2/provider_config.json": filepath.Join(home, ".zcode", "v2", "provider_config.json"),
		"cc-switch/skills/x/SKILL.md":   filepath.Join(home, ".cc-switch", "skills", "x", "SKILL.md"),
		"vscode/settings.json":          filepath.Join(home, "AppData", "Roaming", "Code", "User", "settings.json"),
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
		"agents.skills":     true,
		"claude.config":     true,
		"claude.commands":   false,
		"claude.memory":     false,
		"codex.config":      false,
		"codex.rules":       false,
		"codex.agents":      false,
		"codex.memory":      false,
		"hermes.config":     false,
		"hermes.memory":     false,
		"opencode.config":   false,
		"opencode.rules":    false,
		"opencode.commands": false,
		"opencode.themes":   false,
		"zcode.config":      false,
		"zcode.memory":      false,
		"workbuddy.config":  false,
		"workbuddy.memory":  false,
		"copilot.config":    false,
		"codebuddy.config":  false,
		"ccswitch.config":   false,
		"misc.global":       false,
	})
	if err != nil {
		t.Fatalf("CollectSelected: %v", err)
	}
	got := make(map[string]bool)
	for _, f := range files.Files {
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
	if len(all.Files) != len(full) {
		t.Fatalf("nil selection 收集数 %d != 全量 %d", len(all.Files), len(full))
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
	// Codex 与 OpenCode 按官方目录拆分多个子项，可分别勾选。
	wantParts := map[string][]string{
		"codex":    {"codex.config", "codex.rules", "codex.agents", "codex.memory"},
		"opencode": {"opencode.config", "opencode.rules", "opencode.commands", "opencode.themes"},
	}
	for id, wantIDs := range wantParts {
		s := byID[id]
		if len(s.Parts) != len(wantIDs) {
			t.Fatalf("%s parts = %d, 期望 %d", id, len(s.Parts), len(wantIDs))
		}
		for i, wantID := range wantIDs {
			if s.Parts[i].ID != wantID {
				t.Errorf("%s parts[%d] = %s, 期望 %s", id, i, s.Parts[i].ID, wantID)
			}
		}
	}
	foundParts := map[string]bool{
		"codex.rules":     true,
		"opencode.config": true,
	}
	for _, id := range []string{"codex", "opencode"} {
		for _, p := range byID[id].Parts {
			if p.Found != foundParts[p.ID] {
				t.Errorf("%s Found = %v, 期望 %v", p.ID, p.Found, foundParts[p.ID])
			}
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

// Codex 与 OpenCode 拆分后的子项可独立取消勾选，不影响同来源其他子项。
func TestCodexAndOpenCodeSubitemSelection(t *testing.T) {
	home := t.TempDir()
	for rel, body := range map[string]string{
		".codex/config.toml":               "model = \"x\"\n",
		".codex/AGENTS.md":                 "codex rules",
		".codex/agents/reviewer.toml":      "agent",
		".codex/memories/MEMORY.md":        "memory",
		".config/opencode/opencode.json":   `{}`,
		".config/opencode/AGENTS.md":       "opencode rules",
		".config/opencode/commands/x.md":   "cmd",
		".config/opencode/themes/one.json": `{}`,
	} {
		writeFile(t, home, rel, body)
	}

	files, err := backup.CollectSelected(home, map[string]bool{
		"codex.rules":     false,
		"opencode.themes": false,
	})
	if err != nil {
		t.Fatalf("CollectSelected: %v", err)
	}
	got := make(map[string]bool)
	for _, f := range files.Files {
		got[f.Snap] = true
	}
	for _, want := range []string{
		"codex/config.toml",
		"codex/agents/reviewer.toml",
		"codex/memories/MEMORY.md",
		"opencode/opencode.json",
		"opencode/AGENTS.md",
		"opencode/commands/x.md",
	} {
		if !got[want] {
			t.Errorf("缺少 %s", want)
		}
	}
	for _, unwanted := range []string{"codex/AGENTS.md", "opencode/themes/one.json"} {
		if got[unwanted] {
			t.Errorf("取消勾选的子项不应出现: %s", unwanted)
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
		".qoder-cn/settings.json":                    `{}`,
		".qoder-cn/AGENTS.md":                        "qoder rules\n",
		".qoder-cn/rules/testing.md":                 "rule\n",
		".qoder-cn/commands/review.md":               "review",
		".qoder-cn/agents/explorer.md":               "agent\n",
		".qoder-cn/skills/tdd/SKILL.md":              "skill\n",
		".qoder-cn/output-styles/concise.md":         "style\n",
		".qoder-cn/workflows/release.md":             "workflow\n",
		".qoder-cn/memory/MEMORY.md":                 "memory\n",
		".qoder-cn/projects/demo/memory/MEMORY.md":   "project memory\n",
		".qoder-cn/projects/demo/memory/notes.md":    "topic\n",
		".qoder-cn/projects/demo/session.jsonl":      "excluded\n",
		".pi/agent/mcp.json":                         `{}`,
		".omp/agent/config.yml":                      "model: x\n",
		".omp/agent/mcp.json":                        `{}`,
		".omp/agent/commands/review.md":              "review",
		".dsh/.credentials.yaml":                     "version: 1\n",
		".dsh/profiles/desktop/cordis.patch.yml":     "a: 1\n",
		".config/magpie/settings.json":               `{"theme":"system"}`,
		".config/magpie/memory/index.json":           `{"memories":[]}`,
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
	for _, id := range []string{"grok", "openclaw", "gemini", "agy", "qoder", "pi", "omp", "dsh", "magpie", "vscode"} {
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
	for _, f := range collected.Files {
		got[f.Snap] = true
	}
	want := []string{
		"grok/config.toml",
		"openclaw/openclaw.json",
		"gemini/settings.json",
		"antigravity/antigravity-cli/settings.json",
		"antigravity/config/mcp_config.json",
		"qoder/settings.json",
		"qoder/AGENTS.md",
		"qoder/rules/testing.md",
		"qoder/commands/review.md",
		"qoder/agents/explorer.md",
		"qoder/skills/tdd/SKILL.md",
		"qoder/output-styles/concise.md",
		"qoder/workflows/release.md",
		"qoder/memory/MEMORY.md",
		"qoder/projects/demo/memory/MEMORY.md",
		"qoder/projects/demo/memory/notes.md",
		"omp/config.yml",
		"omp/mcp.json",
		"omp/commands/review.md",
		"pi/mcp.json",
		"dsh/credentials.yaml",
		"dsh/profiles/desktop/cordis.patch.yml",
		"magpie/settings.json",
		"magpie/memory/index.json",
		"vscode/settings.json",
		"vscode/snippets/go.json",
	}
	for _, w := range want {
		if !got[w] {
			t.Errorf("缺少收集项 %s（实际: %v）", w, got)
		}
	}
	if got["qoder/projects/demo/session.jsonl"] {
		t.Error("Qoder 会话记录不应进入快照")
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

func TestClaudeOfficialFilesAndGitConfig(t *testing.T) {
	home := t.TempDir()
	files := map[string]string{
		".claude/CLAUDE.md":             "global",
		".claude/settings.json":         `{"a":1}`,
		".claude/keybindings.json":      `{"b":2}`,
		".claude/.credentials.json":     `{"token":"x"}`,
		".claude/rules/testing.md":      "rule",
		".claude/themes/one.json":       `{}`,
		".claude/settings.json-aiping":  `{"legacy":true}`,
		".claude/config.json":           `{"legacy":true}`,
		".claude/statusline-command.sh": "ignored",
		".config/git/ignore":            "*.log\n",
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
	for _, f := range got.Files {
		snaps[f.Snap] = true
	}
	want := []string{
		"claude/CLAUDE.md",
		"claude/settings.json",
		"claude/keybindings.json",
		"claude/.credentials.json",
		"claude/rules/testing.md",
		"claude/themes/one.json",
		"git/ignore",
	}
	for _, w := range want {
		if !snaps[w] {
			t.Errorf("缺少 %s（实际: %v）", w, snaps)
		}
	}
	for _, absent := range []string{
		"claude/settings.json-aiping",
		"claude/config.json",
		"claude/statusline-command.sh",
	} {
		if snaps[absent] {
			t.Errorf("官方目录中不存在的 %s 不应备份", absent)
		}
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

	// 取消 claude.config 后，这些配置都不应再收集。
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
	configSnaps := []string{
		"claude/CLAUDE.md",
		"claude/settings.json",
		"claude/keybindings.json",
		"claude/.credentials.json",
		"claude/rules/testing.md",
	}
	for _, f := range filtered.Files {
		for _, c := range configSnaps {
			if f.Snap == c {
				t.Errorf("取消 claude.config 后仍收集到 %s", f.Snap)
			}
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
