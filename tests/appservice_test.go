package tests

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/abluns/ai-config-backup/internal/appservice"
	"github.com/abluns/ai-config-backup/internal/config"
)

func TestValidSnapshotName(t *testing.T) {
	valid := []string{
		"ai-config-20261205-150000.zip",
		"ai-config-20261205-150000.zip.enc",
	}
	for _, name := range valid {
		if !appservice.ValidSnapshotName(name) {
			t.Errorf("应合法: %q", name)
		}
	}
	invalid := []string{
		"",
		"readme.txt",
		"ai-config-20261205-150000.zip.exe",
		"../ai-config-20261205-150000.zip",
		"sub/ai-config-20261205-150000.zip",
		"sub\\ai-config-20261205-150000.zip",
		"..\\..\\windows\\system32\\config\\ai-config-x.zip",
	}
	for _, name := range invalid {
		if appservice.ValidSnapshotName(name) {
			t.Errorf("应非法: %q", name)
		}
	}
}

func TestDeleteSnapshotRejectsBadName(t *testing.T) {
	a := appservice.NewApp()
	if _, err := a.DeleteSnapshot("../ai-config-20261205-150000.zip"); err == nil {
		t.Fatal("路径穿越文件名应被拒绝")
	}
}

func TestDeleteSnapshotLocal(t *testing.T) {
	home := t.TempDir()
	t.Setenv("USERPROFILE", home)
	t.Setenv("HOME", home)
	t.Setenv("APPDATA", home)

	dir := filepath.Join(home, "ai-config-backup", "snapshots")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	name := "ai-config-20261205-150000.zip"
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte("zip-bytes"), 0o600); err != nil {
		t.Fatal(err)
	}

	a := appservice.NewApp()
	result, err := a.DeleteSnapshot(name)
	if err != nil {
		t.Fatal(err)
	}
	if result.Local != "deleted" {
		t.Fatalf("本地删除状态 = %q, 结果 %+v", result.Local, result)
	}
	if result.Remote != "skipped" {
		t.Fatalf("未配置远端时应跳过, 得到 %q", result.Remote)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("本地文件仍存在")
	}

	// 再次删除同一文件：不存在不应报错，状态为 absent。
	second, err := a.DeleteSnapshot(name)
	if err != nil {
		t.Fatal(err)
	}
	if second.Local != "absent" {
		t.Fatalf("重复删除状态 = %q", second.Local)
	}
}

func TestValidateRemote(t *testing.T) {
	cases := []struct {
		name string
		cfg  *config.Config
		want bool // 是否应通过
	}{
		{"全空", &config.Config{}, false},
		{"缺地址", &config.Config{Remote: config.Remote{Username: "u", Password: "p"}}, false},
		{"缺账户", &config.Config{Remote: config.Remote{URL: "https://dav.example.com", Password: "p"}}, false},
		{"缺密码", &config.Config{Remote: config.Remote{URL: "https://dav.example.com", Username: "u"}}, false},
		{"完整", &config.Config{Remote: config.Remote{URL: "https://dav.example.com", Username: "u", Password: "p"}}, true},
		{"带端口", &config.Config{Remote: config.Remote{URL: "http://192.168.1.10:5005/dav/", Username: "u", Password: "p"}}, true},
		{"带路径", &config.Config{Remote: config.Remote{URL: "https://dav.example.com/dav/", Username: "u", Password: "p"}}, true},
		{"IPv6 带端口", &config.Config{Remote: config.Remote{URL: "https://[::1]:5006/dav/", Username: "u", Password: "p"}}, true},
		{"局域网主机名", &config.Config{Remote: config.Remote{URL: "https://nas.local:5001/dav/", Username: "u", Password: "p"}}, true},
		{"无 scheme", &config.Config{Remote: config.Remote{URL: "dav.example.com", Username: "u", Password: "p"}}, false},
		{"非法 scheme", &config.Config{Remote: config.Remote{URL: "ftp://dav.example.com", Username: "u", Password: "p"}}, false},
		{"端口越界", &config.Config{Remote: config.Remote{URL: "https://dav.example.com:70000/", Username: "u", Password: "p"}}, false},
		{"端口非数字", &config.Config{Remote: config.Remote{URL: "https://dav.example.com:abc/", Username: "u", Password: "p"}}, false},
		{"缺少主机", &config.Config{Remote: config.Remote{URL: "https:///dav/", Username: "u", Password: "p"}}, false},
	}
	for _, c := range cases {
		err := appservice.ValidateRemote(c.cfg)
		if (err == nil) != c.want {
			t.Errorf("%s: validateRemote err=%v, 期望通过=%v", c.name, err, c.want)
		}
	}
}

func TestBackupRejectsIncompleteRemoteWithoutLocalSnapshot(t *testing.T) {
	home := t.TempDir()
	t.Setenv("USERPROFILE", home)
	t.Setenv("HOME", home)
	t.Setenv("APPDATA", home)
	t.Setenv("AI_BACKUP_WEBDAV_PASSWORD", "")

	a := appservice.NewApp()
	if _, err := a.Backup(); err == nil {
		t.Fatal("WebDAV 未配置时 Backup 应报错")
	}

	dir := filepath.Join(home, "ai-config-backup", "snapshots")
	entries, err := os.ReadDir(dir)
	if err == nil && len(entries) > 0 {
		t.Fatalf("校验失败时不应产生本地快照，实际有 %d 个", len(entries))
	}
}
