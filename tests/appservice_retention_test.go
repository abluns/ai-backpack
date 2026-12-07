package tests

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/abluns/ai-config-backup/internal/appservice"
	"github.com/abluns/ai-config-backup/internal/backup"
	"github.com/abluns/ai-config-backup/internal/config"
)

// 内容指纹与上次成功上传一致时才跳过；缺任一项都不跳过。
func TestShouldSkipBackup(t *testing.T) {
	cases := []struct {
		name string
		cfg  config.Config
		fp   string
		want bool
	}{
		{"完全一致", config.Config{LastFingerprint: "abc", LastBackupName: backup.SnapshotPrefix + "1.zip"}, "abc", true},
		{"内容变了", config.Config{LastFingerprint: "abc", LastBackupName: backup.SnapshotPrefix + "1.zip"}, "def", false},
		{"没有快照名", config.Config{LastFingerprint: "abc"}, "abc", false},
		{"从未备份", config.Config{}, "abc", false},
		{"指纹为空", config.Config{LastFingerprint: "", LastBackupName: "x.zip"}, "", false},
	}
	for _, tt := range cases {
		if got := appservice.ShouldSkipBackup(&tt.cfg, tt.fp); got != tt.want {
			t.Errorf("%s: 得到 %v, 期望 %v", tt.name, got, tt.want)
		}
	}
}

// 本地快照按份数从最旧开始清理，本次刚保存的那份永远保留。
// 份数与云端共用，会被归一到 1/3/5/10。
func TestPruneLocalSnapshots(t *testing.T) {
	home := t.TempDir()
	t.Setenv("USERPROFILE", home)
	t.Setenv("HOME", home)
	t.Setenv("APPDATA", home)

	dir := filepath.Join(home, config.AppName, "snapshots")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	names := []string{
		backup.SnapshotPrefix + "20260101-010101.zip",
		backup.SnapshotPrefix + "20260102-010101.zip",
		backup.SnapshotPrefix + "20260103-010101.zip",
		backup.SnapshotPrefix + "20260104-010101.zip",
	}
	for _, n := range names {
		if err := os.WriteFile(filepath.Join(dir, n), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	// 保留 3 份：只删掉最旧的两个。
	appservice.PruneLocalSnapshots(3, names[3])
	left := listSnapshotNames(t, dir)
	if len(left) != 3 || left[0] != names[1] || left[2] != names[3] {
		t.Fatalf("保留 3 份后剩 %v", left)
	}

	// 保留 1 份：只留最新的。
	appservice.PruneLocalSnapshots(1, names[3])
	left = listSnapshotNames(t, dir)
	if len(left) != 1 || left[0] != names[3] {
		t.Fatalf("保留 1 份后剩 %v", left)
	}

	// 0 或负数视为非法份数，直接不清理（按默认值在读取配置时已归一）。
	for _, extra := range []string{
		backup.SnapshotPrefix + "20260105-010101.zip",
		backup.SnapshotPrefix + "20260106-010101.zip",
	} {
		if err := os.WriteFile(filepath.Join(dir, extra), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	appservice.PruneLocalSnapshots(0, names[3])
	if got := len(listSnapshotNames(t, dir)); got != 3 {
		t.Fatalf("非法份数不应删除任何文件，剩 %d 个", got)
	}
}

func listSnapshotNames(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range entries {
		if !e.IsDir() {
			out = append(out, e.Name())
		}
	}
	return out
}
