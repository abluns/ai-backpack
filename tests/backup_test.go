package tests

import (
	"archive/zip"
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/abluns/ai-config-backup/internal/backup"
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
