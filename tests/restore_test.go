package tests

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/abluns/ai-config-backup/internal/backup"
	"github.com/abluns/ai-config-backup/internal/restore"
)

func buildSnapshot(t *testing.T, home string) []byte {
	t.Helper()
	snap, err := backup.Build(home, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	return snap.Data
}

func makeHome(t *testing.T, files map[string]string) string {
	t.Helper()
	home := t.TempDir()
	for rel, content := range files {
		p := filepath.Join(home, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return home
}

func TestRestoreToFreshHome(t *testing.T) {
	oldHome := makeHome(t, map[string]string{
		".agents/skills/code-review/SKILL.md":  "new skill",
		".claude/CLAUDE.md":                    "rules",
		".claude/projects/p1/memory/MEMORY.md": "memory",
		".mcp.json":                            "{}",
	})
	data := buildSnapshot(t, oldHome)

	newHome := t.TempDir()
	result, err := restore.Restore(context.Background(), data, newHome, nil)
	if err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if result.Written < 4 {
		t.Fatalf("写入数 = %d, 期望至少 4: %+v", result.Written, result)
	}
	if result.Failed > 0 {
		t.Fatalf("失败 %d: %v", result.Failed, result.Errors)
	}

	for rel, want := range map[string]string{
		".agents/skills/code-review/SKILL.md":  "new skill",
		".claude/CLAUDE.md":                    "rules",
		".claude/projects/p1/memory/MEMORY.md": "memory",
		".mcp.json":                            "{}",
	} {
		got, err := os.ReadFile(filepath.Join(newHome, filepath.FromSlash(rel)))
		if err != nil {
			t.Fatalf("缺少 %s: %v", rel, err)
		}
		if string(got) != want {
			t.Errorf("%s = %q, 期望 %q", rel, got, want)
		}
	}
}

func TestRestoreFileLevelMerge(t *testing.T) {
	oldHome := makeHome(t, map[string]string{
		".agents/skills/tdd/SKILL.md": "skill v2",
		".claude/CLAUDE.md":           "old rules",
		".claude/commands/c1.md":      "command",
	})
	data := buildSnapshot(t, oldHome)

	// 新电脑：CLAUDE.md 已有不同内容，commands 目录已存在但缺文件。
	newHome := makeHome(t, map[string]string{
		".claude/CLAUDE.md":  "new local rules",
		".claude/ide/1.lock": "lock",
	})
	if err := os.MkdirAll(filepath.Join(newHome, ".claude", "commands"), 0o755); err != nil {
		t.Fatal(err)
	}

	result, err := restore.Restore(context.Background(), data, newHome, nil)
	if err != nil {
		t.Fatal(err)
	}
	if result.Failed > 0 {
		t.Fatalf("失败: %v", result.Errors)
	}

	// 非 skills 的同名文件跳过，保留本机内容。
	got, _ := os.ReadFile(filepath.Join(newHome, ".claude", "CLAUDE.md"))
	if string(got) != "new local rules" {
		t.Fatalf("同名文件被覆盖: %q", got)
	}
	// 目录已存在但缺文件，应补入。
	got, err = os.ReadFile(filepath.Join(newHome, ".claude", "commands", "c1.md"))
	if err != nil || string(got) != "command" {
		t.Fatalf("缺失文件未补入: %q, err=%v", got, err)
	}
	// skills 差异应覆盖。
	got, _ = os.ReadFile(filepath.Join(newHome, ".agents", "skills", "tdd", "SKILL.md"))
	if string(got) != "skill v2" {
		t.Fatalf("skills 未覆盖: %q", got)
	}
}

func TestRestoreCancelledBeforeStart(t *testing.T) {
	oldHome := makeHome(t, map[string]string{
		".agents/skills/tdd/SKILL.md": "v2",
		".claude/CLAUDE.md":           "rules",
	})
	data := buildSnapshot(t, oldHome)

	newHome := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	result, err := restore.Restore(ctx, data, newHome, nil)
	if !errors.Is(err, restore.ErrCancelled) {
		t.Fatalf("err = %v, 期望 ErrCancelled", err)
	}
	if result == nil || result.Written != 0 || result.Overwritten != 0 {
		t.Fatalf("取消后不应写入任何文件: %+v", result)
	}
	if _, err := os.Stat(filepath.Join(newHome, ".claude")); !os.IsNotExist(err) {
		t.Fatalf(".claude 不应被创建: %v", err)
	}
}

func TestRestoreCancelledAfterFirstEntry(t *testing.T) {
	oldHome := makeHome(t, map[string]string{
		".claude/CLAUDE.md": "rules",
		".mcp.json":         "{}",
	})
	data := buildSnapshot(t, oldHome)

	newHome := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	result, err := restore.Restore(ctx, data, newHome, func(done, total int) {
		if done == 1 {
			cancel()
		}
	})
	if !errors.Is(err, restore.ErrCancelled) {
		t.Fatalf("err = %v, 期望 ErrCancelled", err)
	}
	if result == nil || result.Written != 1 {
		t.Fatalf("应保留取消前的 1 个文件: %+v", result)
	}
}

func TestRestoreSkillsOverwrite(t *testing.T) {
	oldHome := makeHome(t, map[string]string{
		".agents/skills/tdd/SKILL.md": "v2",
		".agents/skills/tdd/extra.md": "extra",
	})
	data := buildSnapshot(t, oldHome)

	newHome := makeHome(t, map[string]string{
		".agents/skills/tdd/SKILL.md": "v1 old",
		".agents/skills/tdd/extra.md": "extra",
		".agents/skills/LOCAL.md":     "local only",
	})
	result, err := restore.Restore(context.Background(), data, newHome, nil)
	if err != nil {
		t.Fatal(err)
	}
	if result.Overwritten != 1 {
		t.Fatalf("覆盖数 = %d, 期望 1: %+v", result.Overwritten, result)
	}
	got, _ := os.ReadFile(filepath.Join(newHome, ".agents", "skills", "tdd", "SKILL.md"))
	if string(got) != "v2" {
		t.Fatalf("skills 内容 = %q", got)
	}

	// 安全网：覆盖前的整个 skills 目录被原样备份到带后缀的平级目录。
	if result.SkillsBackup == "" {
		t.Fatal("未生成 skills 备份路径")
	}
	if filepath.Base(result.SkillsBackup) == "skills" || filepath.Dir(result.SkillsBackup) != filepath.Join(newHome, ".agents") {
		t.Fatalf("备份目录位置错误: %s", result.SkillsBackup)
	}
	backupFile := filepath.Join(result.SkillsBackup, "tdd", "SKILL.md")
	backupData, err := os.ReadFile(backupFile)
	if err != nil {
		t.Fatalf("备份文件缺失: %v", err)
	}
	if string(backupData) != "v1 old" {
		t.Fatalf("备份内容 = %q, 期望覆盖前内容", backupData)
	}
	localOnly := filepath.Join(result.SkillsBackup, "LOCAL.md")
	if _, err := os.Stat(localOnly); err != nil {
		t.Fatalf("本机独有文件未备份: %v", err)
	}

	// 备份目录不会被下次备份收集（与 skills 平级，非其子目录）。
	collected, err := backup.Collect(newHome)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range collected {
		if strings.Contains(f.Snap, "skills-backup") {
			t.Fatalf("备份目录被误收集: %s", f.Snap)
		}
	}
}

// CC Switch 的配置表导出文件不是普通配置文件：恢复时只写回数据库，
// 不能把明文 JSON 落到 ~/.cc-switch/ 下。
func TestRestoreDoesNotWriteCCSwitchTablesFile(t *testing.T) {
	oldHome := makeHome(t, map[string]string{
		".claude/CLAUDE.md": "rules",
	})
	snap, err := backup.Build(oldHome, "", []backup.ExtraFile{
		{Snap: "cc-switch/config-tables.json", Data: []byte(`{"version":1,"tables":[]}`)},
	})
	if err != nil {
		t.Fatal(err)
	}

	newHome := t.TempDir()
	result, err := restore.Restore(context.Background(), snap.Data, newHome, nil)
	if err != nil {
		t.Fatal(err)
	}
	if result.Failed > 0 {
		t.Fatalf("失败: %v", result.Errors)
	}
	if _, err := os.Stat(filepath.Join(newHome, ".cc-switch", "config-tables.json")); !os.IsNotExist(err) {
		t.Fatalf("配置表导出文件被当成普通文件写盘: %v", err)
	}
	if _, err := os.Stat(filepath.Join(newHome, ".claude", "CLAUDE.md")); err != nil {
		t.Fatalf("普通配置未恢复: %v", err)
	}
}
