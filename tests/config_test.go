package tests

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/abluns/ai-config-backup/internal/config"
)

func TestLoadOrCreateAndSave(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("APPDATA", home)

	cfg, err := config.LoadOrCreate()
	if err != nil {
		t.Fatalf("LoadOrCreate: %v", err)
	}
	if cfg.Theme != "light" {
		t.Fatalf("默认主题 = %q, 期望 light", cfg.Theme)
	}

	cfg.Remote.URL = "https://dav.example.com/dav/"
	cfg.Remote.Username = "abluns"
	cfg.Remote.Password = "app-password"
	if err := config.Save(cfg); err != nil {
		t.Fatalf("Save: %v", err)
	}

	got, err := config.Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if got.Remote.URL != cfg.Remote.URL || got.Remote.Password != cfg.Remote.Password {
		t.Fatalf("读回配置不符: %+v", got.Remote)
	}
}

func TestKeepSnapshotsDefault(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("APPDATA", home)

	cfg, err := config.LoadOrCreate()
	if err != nil {
		t.Fatalf("LoadOrCreate: %v", err)
	}
	if cfg.KeepSnapshots != config.DefaultKeepSnapshots {
		t.Fatalf("默认保留份数 = %d, 期望 %d", cfg.KeepSnapshots, config.DefaultKeepSnapshots)
	}

	// 本地与云端共用一个份数：旧配置里的 0（原「不限」）归一为默认值，
	// 旧版的分档值（2 份、4 份）分别归到 3 份、5 份。
	cases := map[int]int{0: config.DefaultKeepSnapshots, -1: config.DefaultKeepSnapshots, 2: 3, 4: 5, 6: 10, 99: 10, 1: 1}
	for in, want := range cases {
		cfg.KeepSnapshots = in
		if err := config.Save(cfg); err != nil {
			t.Fatalf("Save: %v", err)
		}
		got, err := config.LoadOrCreate()
		if err != nil {
			t.Fatalf("LoadOrCreate: %v", err)
		}
		if got.KeepSnapshots != want {
			t.Fatalf("旧配置 %d 归一为 %d, 期望 %d", in, got.KeepSnapshots, want)
		}
	}
}

// 自动备份间隔同样归一到 1/3/6/12/24/72 小时，旧配置的任意值都能落档。
func TestAutoBackupHoursNormalized(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("APPDATA", home)

	cfg, err := config.LoadOrCreate()
	if err != nil {
		t.Fatalf("LoadOrCreate: %v", err)
	}
	if cfg.AutoBackupHours != config.DefaultAutoBackupHours {
		t.Fatalf("默认间隔 = %d, 期望 %d", cfg.AutoBackupHours, config.DefaultAutoBackupHours)
	}

	cases := map[int]int{0: config.DefaultAutoBackupHours, -1: config.DefaultAutoBackupHours, 2: 3, 5: 6, 13: 24, 48: 72, 100: 72, 1: 1}
	for in, want := range cases {
		cfg.AutoBackupHours = in
		if err := config.Save(cfg); err != nil {
			t.Fatalf("Save: %v", err)
		}
		got, err := config.LoadOrCreate()
		if err != nil {
			t.Fatalf("LoadOrCreate: %v", err)
		}
		if got.AutoBackupHours != want {
			t.Fatalf("旧配置 %d 归一为 %d, 期望 %d", in, got.AutoBackupHours, want)
		}
	}
}

// 下拉文案与解析必须互逆，界面选中什么就存什么。
func TestChoiceRoundTrip(t *testing.T) {
	for _, v := range config.KeepChoices {
		if got := config.ParseKeep(config.KeepLabel(v)); got != v {
			t.Fatalf("份数 %d 往返成 %d", v, got)
		}
	}
	for _, h := range config.AutoBackupHourChoices {
		if got := config.ParseAutoBackupHours(config.AutoBackupHoursLabel(h)); got != h {
			t.Fatalf("间隔 %d 小时往返成 %d", h, got)
		}
	}
}

func TestLoadNotFound(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("APPDATA", home)

	_, err := config.Load()
	if !errors.Is(err, config.ErrNotFound) {
		t.Fatalf("期望 config.ErrNotFound, 得到 %v", err)
	}
}

func TestEffectivePasswordOverride(t *testing.T) {
	cfg := &config.Config{Remote: config.Remote{Password: "file-password"}}
	t.Setenv(config.PasswordEnv, "env-password")
	if got := config.EffectivePassword(cfg); got != "env-password" {
		t.Fatalf("EffectivePassword = %q, 期望 env-password", got)
	}
}

func TestSnapshotsDir(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("APPDATA", home)

	dir, err := config.SnapshotsDir()
	if err != nil {
		t.Fatalf("SnapshotsDir: %v", err)
	}
	want := filepath.Join(home, "ai-config-backup", "snapshots")
	if dir != want {
		t.Fatalf("SnapshotsDir = %q, 期望 %q", dir, want)
	}
	if _, err := os.Stat(dir); err != nil {
		t.Fatalf("目录未创建: %v", err)
	}
}

func TestMigrateFromHome(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("APPDATA", home)

	// 模拟旧版目录：config.json + snapshots/
	old := filepath.Join(home, ".ai-config-backup")
	if err := os.MkdirAll(filepath.Join(old, "snapshots"), 0o700); err != nil {
		t.Fatal(err)
	}
	oldCfg := []byte(`{"remote":{"url":"https://old.example.com/dav/"},"theme":"light"}`)
	if err := os.WriteFile(filepath.Join(old, "config.json"), oldCfg, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(old, "snapshots", "ai-config-x.zip"), []byte("z"), 0o600); err != nil {
		t.Fatal(err)
	}

	config.MigrateFromHome()

	newDir := filepath.Join(home, "ai-config-backup")
	got, err := os.ReadFile(filepath.Join(newDir, "config.json"))
	if err != nil {
		t.Fatalf("迁移后 config.json 缺失: %v", err)
	}
	if string(got) != string(oldCfg) {
		t.Fatal("迁移的配置内容不一致")
	}
	if _, err := os.Stat(filepath.Join(newDir, "snapshots", "ai-config-x.zip")); err != nil {
		t.Fatal("迁移后快照文件缺失")
	}
	// 旧目录应保留不动（兜底）
	if _, err := os.Stat(filepath.Join(old, "config.json")); err != nil {
		t.Fatal("旧目录不应被删除")
	}

	// 新目录已有 config.json 时应跳过迁移（不覆盖）
	fresh := filepath.Join(home, "ai-config-backup", "config.json")
	if err := os.WriteFile(fresh, []byte(`{"theme":"dark"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	config.MigrateFromHome()
	again, _ := os.ReadFile(fresh)
	if string(again) == string(oldCfg) {
		t.Fatal("已迁移后不应被旧配置覆盖")
	}
}
