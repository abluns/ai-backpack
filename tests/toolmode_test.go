package tests

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/abluns/ai-backpack/internal/appservice"
	"github.com/abluns/ai-backpack/internal/backup"
	"github.com/abluns/ai-backpack/internal/ccswitch"
	"github.com/abluns/ai-backpack/internal/config"
	"github.com/abluns/ai-backpack/internal/restore"
	"github.com/abluns/ai-backpack/internal/toolmode"
)

func TestToolModeFromInstalled(t *testing.T) {
	cases := []struct {
		ccSwitch, magpie bool
		want             toolmode.Mode
		conflict         bool
	}{
		{false, false, toolmode.ModeNone, false},
		{true, false, toolmode.ModeCCSwitch, false},
		{false, true, toolmode.ModeMagpie, false},
		{true, true, toolmode.ModeConflict, true},
	}
	for _, c := range cases {
		st := toolmode.FromInstalled(c.ccSwitch, c.magpie)
		if got := st.Mode(); got != c.want {
			t.Errorf("FromInstalled(%v, %v).Mode() = %q，期望 %q", c.ccSwitch, c.magpie, got, c.want)
		}
		if st.Conflict() != c.conflict {
			t.Errorf("FromInstalled(%v, %v).Conflict() = %v，期望 %v", c.ccSwitch, c.magpie, st.Conflict(), c.conflict)
		}
	}
}

func TestToolModeLabelsAndHints(t *testing.T) {
	if toolmode.Normalize("unknown") != toolmode.ModeNone || toolmode.Normalize("") != toolmode.ModeNone {
		t.Fatal("未知模式应归一为通用模式")
	}
	if toolmode.ModeConflict.Label() != "安装冲突" || toolmode.ModeCCSwitch.Label() != "CC Switch 模式" ||
		toolmode.ModeMagpie.Label() != "Magpie 模式" || toolmode.ModeNone.Label() != "通用模式" {
		t.Fatal("模式名称不符合预期")
	}
	if !strings.Contains(toolmode.ModeCCSwitch.RestoreHint(), "CC Switch") {
		t.Errorf("CC Switch 模式恢复提示缺少界面引导: %q", toolmode.ModeCCSwitch.RestoreHint())
	}
	if !strings.Contains(toolmode.ModeMagpie.RestoreHint(), "Magpie") {
		t.Errorf("Magpie 模式恢复提示缺少界面引导: %q", toolmode.ModeMagpie.RestoreHint())
	}
	if toolmode.ModeNone.RestoreHint() != "" {
		t.Errorf("通用模式不应有额外恢复提示: %q", toolmode.ModeNone.RestoreHint())
	}
	if toolmode.ModeNone.UsesCCSwitch() != true || toolmode.ModeCCSwitch.UsesCCSwitch() != true || toolmode.ModeMagpie.UsesCCSwitch() {
		t.Error("UsesCCSwitch 应仅在 Magpie 模式（及冲突拦截）之外为 true")
	}
	if !toolmode.ModeMagpie.SkipsRestorePath("agents/skills/a/SKILL.md") ||
		!toolmode.ModeMagpie.SkipsRestorePath("cc-switch/skills/a/SKILL.md") ||
		toolmode.ModeMagpie.SkipsRestorePath("claude/CLAUDE.md") ||
		toolmode.ModeCCSwitch.SkipsRestorePath("agents/skills/a/SKILL.md") {
		t.Error("SkipsRestorePath 模式策略不正确")
	}
	if len(toolmode.ModeMagpie.RestoreRules()) != 4 || len(toolmode.ModeCCSwitch.RestoreRules()) != 5 ||
		len(toolmode.ModeNone.RestoreRules()) != 5 {
		t.Error("RestoreRules 数量不符合预期")
	}
	if !strings.Contains(toolmode.ConflictMessage(), "卸载") {
		t.Errorf("冲突提示应要求卸载其中一个: %q", toolmode.ConflictMessage())
	}
	if !errors.Is(toolmode.ErrConflict, toolmode.ErrConflict) {
		t.Fatal("ErrConflict 应为可判定错误")
	}
}

func TestToolModeDetectEnvOverride(t *testing.T) {
	cases := map[string]toolmode.Mode{
		"none":     toolmode.ModeNone,
		"ccswitch": toolmode.ModeCCSwitch,
		"magpie":   toolmode.ModeMagpie,
		"conflict": toolmode.ModeConflict,
		"both":     toolmode.ModeConflict,
	}
	for raw, want := range cases {
		t.Run(raw, func(t *testing.T) {
			t.Setenv(toolmode.ModeEnvVar, raw)
			if got := toolmode.Detect().Mode(); got != want {
				t.Errorf("Detect().Mode() = %q，期望 %q", got, want)
			}
			got, err := toolmode.DetectMode()
			if got != want {
				t.Errorf("DetectMode() mode = %q，期望 %q", got, want)
			}
			if want == toolmode.ModeConflict {
				if !errors.Is(err, toolmode.ErrConflict) {
					t.Errorf("DetectMode() 冲突应返回 ErrConflict，实际 %v", err)
				}
			} else if err != nil {
				t.Errorf("DetectMode() 不应返回错误: %v", err)
			}
		})
	}
}

func TestMagpieModeDiscoverSourcesExcludesAgentsAndCCSwitch(t *testing.T) {
	home := t.TempDir()
	writeFile(t, home, ".agents/skills/a/SKILL.md", "skill")
	writeFile(t, home, ".cc-switch/settings.json", `{}`)
	writeFile(t, home, ".config/magpie/library/skills/ui/SKILL.md", "ui")

	generic := map[string]bool{}
	for _, s := range backup.DiscoverSourcesWithMode(home, toolmode.ModeNone) {
		generic[s.ID] = true
	}
	if !generic["agents"] || !generic["ccswitch"] {
		t.Fatalf("通用模式应展示 agents 与 ccswitch 来源: %v", generic)
	}

	magpie := map[string]bool{}
	for _, s := range backup.DiscoverSourcesWithMode(home, toolmode.ModeMagpie) {
		magpie[s.ID] = true
		if s.ID == "agents" || s.ID == "ccswitch" {
			t.Errorf("Magpie 模式不应展示来源 %s", s.ID)
		}
	}
	if !magpie["magpie"] {
		t.Error("Magpie 模式应展示 magpie 来源")
	}
}

func TestMagpieModeCollectExcludesAgentsAndCCSwitch(t *testing.T) {
	home := t.TempDir()
	writeFile(t, home, ".agents/skills/a/SKILL.md", "skill")
	writeFile(t, home, ".agents/skills/a/logo.png", "png")
	writeFile(t, home, ".cc-switch/settings.json", `{}`)
	writeFile(t, home, ".cc-switch/skills/a/SKILL.md", "skill")
	writeFile(t, home, ".claude/CLAUDE.md", "rules")
	writeFile(t, home, ".config/magpie/library/skills/ui/SKILL.md", "ui")

	files, err := backup.CollectWithMode(home, toolmode.ModeMagpie)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, f := range files {
		got[f.Snap] = true
	}
	for snap := range got {
		if strings.HasPrefix(snap, "agents/") || strings.HasPrefix(snap, "cc-switch/") {
			t.Errorf("Magpie 模式不应收集 %s", snap)
		}
	}
	if !got["magpie/library/skills/ui/SKILL.md"] {
		t.Error("Magpie 模式应收集 Magpie 资源库技能")
	}
	if !got["claude/CLAUDE.md"] {
		t.Error("Magpie 模式仍应收集其他工具配置")
	}
}

func TestMagpieModeBackupOmitsAgentsAndCCSwitchData(t *testing.T) {
	home := t.TempDir()
	t.Setenv("USERPROFILE", home)
	t.Setenv("HOME", home)
	t.Setenv("APPDATA", home)
	t.Setenv(toolmode.ModeEnvVar, string(toolmode.ModeMagpie))

	writeFile(t, home, ".agents/skills/a/SKILL.md", "skill")
	writeFile(t, home, ".cc-switch/settings.json", `{}`)
	writeFile(t, home, ".cc-switch/skills/a/SKILL.md", "skill")
	createTestDB(t, filepath.Join(home, ".cc-switch", "cc-switch.db"))
	writeFile(t, home, ".config/magpie/library/skills/ui/SKILL.md", "ui")

	app := appservice.NewApp()
	res, err := app.Backup()
	if err != nil {
		t.Fatalf("Magpie 模式备份失败: %v", err)
	}
	data, err := os.ReadFile(res.Local)
	if err != nil {
		t.Fatal(err)
	}
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	var manifestData []byte
	for _, f := range zr.File {
		if f.Name == "manifest.json" {
			rc, err := f.Open()
			if err != nil {
				t.Fatal(err)
			}
			var buf bytes.Buffer
			_, _ = buf.ReadFrom(rc)
			_ = rc.Close()
			manifestData = buf.Bytes()
		}
	}
	manifest, err := backup.DecodeManifest(manifestData)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range manifest.Entries {
		if strings.HasPrefix(e.Path, "agents/") || strings.HasPrefix(e.Path, "cc-switch/") {
			t.Errorf("Magpie 模式快照不应包含 %s", e.Path)
		}
		if e.Path == "agents/skills/a/SKILL.md" {
			t.Errorf("Magpie 模式不应收集 agents 技能: %s", e.Path)
		}
	}
	if !hasEntry(manifest, "magpie/library/skills/ui/SKILL.md") {
		t.Error("Magpie 模式快照缺少 Magpie 资源库技能")
	}
}

func TestMagpieModeRestoreSkipsLegacyCCSwitchSkillsAndTables(t *testing.T) {
	oldHome := makeHome(t, map[string]string{
		".agents/skills/old/SKILL.md":               "old skill",
		".cc-switch/skills/old/SKILL.md":            "cc skill",
		".cc-switch/settings.json":                  `{"lang":"zh"}`,
		".claude/CLAUDE.md":                         "rules",
		".config/magpie/library/skills/ui/SKILL.md": "ui",
	})
	dbPath := filepath.Join(oldHome, ".cc-switch", "cc-switch.db")
	createTestDB(t, dbPath)
	tables, err := ccswitch.Export(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	snap, err := backup.Build(oldHome, "", []backup.ExtraFile{
		{Snap: "cc-switch/config-tables.json", Data: tables},
	})
	if err != nil {
		t.Fatal(err)
	}

	newHome := t.TempDir()
	res, err := restore.RestoreWithMode(context.Background(), snap.Data, newHome, toolmode.ModeMagpie, nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.Failed > 0 {
		t.Fatalf("恢复失败: %v", res.Errors)
	}
	for _, rel := range []string{
		".agents/skills/old/SKILL.md",
		".cc-switch/skills/old/SKILL.md",
		".cc-switch/config-tables.json",
		".cc-switch/cc-switch.db",
	} {
		if _, err := os.Stat(filepath.Join(newHome, filepath.FromSlash(rel))); !os.IsNotExist(err) {
			t.Errorf("Magpie 模式不应恢复 %s: %v", rel, err)
		}
	}
	for _, rel := range []string{".claude/CLAUDE.md", ".config/magpie/library/skills/ui/SKILL.md"} {
		if _, err := os.Stat(filepath.Join(newHome, filepath.FromSlash(rel))); err != nil {
			t.Errorf("应恢复 %s: %v", rel, err)
		}
	}
	if !strings.Contains(res.RestoreHint, "Magpie") {
		t.Errorf("恢复结果提示应引导到 Magpie 同步链接: %q", res.RestoreHint)
	}

	// 旧快照里若残留 links 字段，也不在恢复时创建任何链接。
	legacyZip := makeLegacyLinkSnapshot(t)
	if _, err := restore.RestoreWithMode(context.Background(), legacyZip, t.TempDir(), toolmode.ModeMagpie, nil); err != nil {
		t.Fatalf("旧快照恢复不应因 links 字段失败: %v", err)
	}
}

func TestCCSwitchModeRestoresSkillsWithBackupAndHint(t *testing.T) {
	oldHome := makeHome(t, map[string]string{
		".agents/skills/old/SKILL.md": "v1",
	})
	snap, err := backup.BuildWithMode(oldHome, "", nil, toolmode.ModeCCSwitch)
	if err != nil {
		t.Fatal(err)
	}
	newHome := makeHome(t, map[string]string{
		".agents/skills/old/SKILL.md": "local",
	})
	res, err := restore.RestoreWithMode(context.Background(), snap.Data, newHome, toolmode.ModeCCSwitch, nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.SkillsBackup == "" {
		t.Fatal("CC Switch 模式覆盖技能前应备份原目录")
	}
	data, err := os.ReadFile(filepath.Join(newHome, ".agents", "skills", "old", "SKILL.md"))
	if err != nil || string(data) != "v1" {
		t.Fatalf("CC Switch 模式应覆盖技能内容: %q %v", data, err)
	}
	if !strings.Contains(res.RestoreHint, "CC Switch") {
		t.Errorf("恢复结果提示应引导到 CC Switch 同步链接: %q", res.RestoreHint)
	}
}

func TestConflictBlocksBackupAndRestore(t *testing.T) {
	home := t.TempDir()
	t.Setenv("USERPROFILE", home)
	t.Setenv("HOME", home)
	t.Setenv("APPDATA", home)
	t.Setenv(toolmode.ModeEnvVar, string(toolmode.ModeConflict))

	app := appservice.NewApp()
	if res, err := app.BackupContext(context.Background(), &config.Config{}, nil, nil); !errors.Is(err, toolmode.ErrConflict) || res != nil {
		t.Fatalf("冲突状态应拦截备份: res=%+v err=%v", res, err)
	}
	if res, err := app.RestoreFromData(context.Background(), []byte("x"), nil); !errors.Is(err, toolmode.ErrConflict) || res != nil {
		t.Fatalf("冲突状态应拦截恢复: res=%+v err=%v", res, err)
	}
	if res, err := app.RestoreLocal(context.Background(), "snap.zip", nil); !errors.Is(err, toolmode.ErrConflict) || res != nil {
		t.Fatalf("冲突状态应拦截本地恢复: res=%+v err=%v", res, err)
	}
	if res, err := app.RestoreFromRemote(context.Background(), "snap.zip", nil); !errors.Is(err, toolmode.ErrConflict) || res != nil {
		t.Fatalf("冲突状态应拦截远端恢复: res=%+v err=%v", res, err)
	}
	if res, err := app.PeekLocal("snap.zip"); !errors.Is(err, toolmode.ErrConflict) || res != nil {
		t.Fatalf("冲突状态应拦截本地快照预览: res=%+v err=%v", res, err)
	}
	if info, data, err := app.PeekRemote(context.Background(), "snap.zip", nil); !errors.Is(err, toolmode.ErrConflict) || info != nil || data != nil {
		t.Fatalf("冲突状态应拦截远端快照预览: info=%+v data=%d err=%v", info, len(data), err)
	}
	// 直接调用底层包也应拦截，避免绕过服务层写入数据。
	if _, err := backup.CollectWithMode(home, toolmode.ModeConflict); !errors.Is(err, toolmode.ErrConflict) {
		t.Fatalf("冲突状态应拦截收集: %v", err)
	}
	if _, err := restore.RestoreWithMode(context.Background(), makeLegacyLinkSnapshot(t), home, toolmode.ModeConflict, nil); !errors.Is(err, toolmode.ErrConflict) {
		t.Fatalf("冲突状态应拦截底层恢复: %v", err)
	}
}

func hasEntry(m *backup.Manifest, path string) bool {
	for _, e := range m.Entries {
		if e.Path == path {
			return true
		}
	}
	return false
}

func makeLegacyLinkSnapshot(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, err := zw.Create("manifest.json")
	if err != nil {
		t.Fatal(err)
	}
	_, err = w.Write([]byte(`{"version":1,"links":[{"path":"claude/skills/x","target":".agents/skills/x"}],"entries":[]}`))
	if err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}
