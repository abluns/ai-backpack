package tests

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/abluns/ai-backpack/internal/appservice"
	"github.com/abluns/ai-backpack/internal/config"
)

func TestValidSnapshotName(t *testing.T) {
	valid := []string{
		"ai-backpack-20261205-150000.zip",
		"ai-backpack-20261205-150000.zip.enc",
	}
	for _, name := range valid {
		if !appservice.ValidSnapshotName(name) {
			t.Errorf("应合法: %q", name)
		}
	}
	invalid := []string{
		"",
		"readme.txt",
		"ai-backpack-20261205-150000.zip.exe",
		"../ai-backpack-20261205-150000.zip",
		"sub/ai-backpack-20261205-150000.zip",
		"sub\\ai-backpack-20261205-150000.zip",
		"..\\..\\windows\\system32\\config\\ai-backpack-x.zip",
	}
	for _, name := range invalid {
		if appservice.ValidSnapshotName(name) {
			t.Errorf("应非法: %q", name)
		}
	}
}

func TestDeleteSnapshotRejectsBadName(t *testing.T) {
	a := appservice.NewApp()
	if _, err := a.DeleteSnapshot("../ai-backpack-20261205-150000.zip"); err == nil {
		t.Fatal("路径穿越文件名应被拒绝")
	}
}

func TestDeleteSnapshotLocal(t *testing.T) {
	home := t.TempDir()
	t.Setenv("USERPROFILE", home)
	t.Setenv("HOME", home)
	t.Setenv("APPDATA", home)

	dir := filepath.Join(home, "ai-backpack", "snapshots")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	name := "ai-backpack-20261205-150000.zip"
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

// WebDAV 未配置时仍应完成本地备份，结果标记为未上传。
func TestBackupLocalOnlyWithoutRemote(t *testing.T) {
	home := t.TempDir()
	t.Setenv("USERPROFILE", home)
	t.Setenv("HOME", home)
	t.Setenv("APPDATA", home)
	t.Setenv("AI_BACKUP_WEBDAV_PASSWORD", "")

	a := appservice.NewApp()
	res, err := a.Backup()
	if err != nil {
		t.Fatalf("WebDAV 未配置时本地备份应成功，实际错误: %v", err)
	}
	if res.Uploaded || res.UploadErr != "" {
		t.Fatalf("未配置 WebDAV 不应尝试上传，结果: %+v", res)
	}

	dir := filepath.Join(home, "ai-backpack", "snapshots")
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 {
		t.Fatalf("应产生 1 个本地快照，实际 %d 个（err=%v）", len(entries), err)
	}
	if entries[0].Name() != res.Filename {
		t.Fatalf("本地快照名 %q 与结果 %q 不一致", entries[0].Name(), res.Filename)
	}
}
