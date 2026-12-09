package tests

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/abluns/ai-backpack/internal/appservice"
	"github.com/abluns/ai-backpack/internal/config"
)

// prepareHome 把用户目录指向临时目录，并写一份最小的可备份配置。
func prepareHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("USERPROFILE", home)
	t.Setenv("HOME", home)
	t.Setenv("APPDATA", home)
	t.Setenv("AI_BACKUP_WEBDAV_PASSWORD", "")
	if err := os.MkdirAll(filepath.Join(home, ".claude"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".claude", "CLAUDE.md"), []byte("rules"), 0o600); err != nil {
		t.Fatal(err)
	}
	return home
}

// uploadServer 记录 PUT / DELETE 的路径与是否强制失败，供上传与清理测试观察。
type uploadServer struct {
	mu      sync.Mutex
	paths   []string
	deleted []string
	status  int
}

func newUploadServer(t *testing.T, status int) (*httptest.Server, *uploadServer) {
	t.Helper()
	rec := &uploadServer{status: status}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec.mu.Lock()
		defer rec.mu.Unlock()
		switch r.Method {
		case "PROPFIND":
			var b strings.Builder
			b.WriteString(`<?xml version="1.0"?><D:multistatus xmlns:D="DAV:">`)
			dir := strings.TrimRight(r.URL.Path, "/") + "/"
			for _, p := range rec.paths {
				if strings.HasPrefix(p, dir) {
					fmt.Fprintf(&b, `<D:response><D:href>%s</D:href><D:propstat><D:prop><D:getcontentlength>1</D:getcontentlength></D:prop><D:status>HTTP/1.1 200 OK</D:status></D:propstat></D:response>`, p)
				}
			}
			b.WriteString(`</D:multistatus>`)
			w.Header().Set("Content-Type", "application/xml")
			w.WriteHeader(http.StatusMultiStatus)
			_, _ = io.WriteString(w, b.String())
		case "MKCOL", "PUT":
			if r.Method == "PUT" && rec.status < 400 {
				rec.add(r.URL.Path)
			}
			if rec.status >= 400 {
				w.WriteHeader(rec.status)
				return
			}
			w.WriteHeader(http.StatusCreated)
		case "DELETE":
			rec.remove(r.URL.Path)
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, rec
}

// add 记录一个新文件；同名覆盖时只保留一份。
func (s *uploadServer) add(path string) {
	for _, p := range s.paths {
		if p == path {
			return
		}
	}
	s.paths = append(s.paths, path)
}

// remove 从云端列表移除文件，并记录删除动作。
func (s *uploadServer) remove(path string) {
	s.deleted = append(s.deleted, path)
	for i, p := range s.paths {
		if p == path {
			s.paths = append(s.paths[:i], s.paths[i+1:]...)
			return
		}
	}
}

// seed 预置云端已有文件，路径以 / 开头的完整路径给出。
func (s *uploadServer) seed(paths ...string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, p := range paths {
		s.add(p)
	}
}

func (s *uploadServer) uploaded() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.paths...)
}

func (s *uploadServer) removed() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.deleted...)
}

// 目录校验按 Windows 规则：ASCII、绝对路径、非法字符、尾随空格/点、保留名。
func TestValidateLocalDir(t *testing.T) {
	cases := []struct {
		dir string
		ok  bool
	}{
		{"", true},
		{`C:\backups\ai-backpack`, true},
		{`D:\AI Backups\2026`, true},
		{`C:\data\a-b_c!@#$%^&()[]{}`, true},
		{"backups", false},
		{`C:\备份`, false},
		{`C:\bad<dir>`, false},
		{`C:\dir.`, false},
		{`C:\dir \sub`, false},
		{`C:\CON`, false},
		{`C:\temp\con.txt`, false},
		{`C:\temp|dir`, false},
		{`C:\temp?dir`, false},
	}
	for _, c := range cases {
		if err := config.ValidateLocalDir(c.dir); (err == nil) != c.ok {
			t.Errorf("ValidateLocalDir(%q) err=%v, 期望通过=%v", c.dir, err, c.ok)
		}
	}
}

// UploadEnabled 由「配置完整」与「云端上传开关」共同决定。
func TestUploadEnabled(t *testing.T) {
	complete := config.Remote{URL: "https://dav.example.com/dav/", Username: "u", Password: "p"}
	cases := []struct {
		name string
		cfg  config.Config
		want bool
	}{
		{"未配置", config.Config{}, false},
		{"配置完整且开启", config.Config{Remote: complete}, true},
		{"配置完整但关闭", config.Config{Remote: config.Remote{
			URL: complete.URL, Username: "u", Password: "p", UploadDisabled: true,
		}}, false},
	}
	for _, c := range cases {
		if got := appservice.UploadEnabled(&c.cfg); got != c.want {
			t.Errorf("%s: UploadEnabled = %v, 期望 %v", c.name, got, c.want)
		}
	}
}

// 自定义目录只写该目录；内容未变时第二次备份跳过。
func TestBackupToCustomDirAndSkip(t *testing.T) {
	home := prepareHome(t)
	custom := filepath.Join(t.TempDir(), "snapshots")
	cfg := &config.Config{LocalDir: custom}
	if err := config.Save(cfg); err != nil {
		t.Fatal(err)
	}
	a := appservice.NewApp()

	res, err := a.Backup()
	if err != nil {
		t.Fatalf("备份: %v", err)
	}
	if res.Uploaded || res.UploadErr != "" {
		t.Fatalf("未配置 WebDAV 不应上传: %+v", res)
	}
	if filepath.Dir(res.Local) != custom {
		t.Fatalf("快照应落在自定义目录，实际 %q", res.Local)
	}
	if _, err := os.Stat(res.Local); err != nil {
		t.Fatalf("快照未写入: %v", err)
	}
	if _, err := os.Stat(filepath.Join(home, "ai-backpack", "snapshots")); !os.IsNotExist(err) {
		t.Fatalf("默认快照目录不应被创建，err=%v", err)
	}

	second, err := a.Backup()
	if err != nil {
		t.Fatalf("第二次备份: %v", err)
	}
	if !second.Skipped {
		t.Fatalf("内容未变应跳过，实际 %+v", second)
	}
}

// 已配置云端但上传失败时，本地快照与备份状态仍要保留。
func TestUploadFailureKeepsLocalSnapshot(t *testing.T) {
	prepareHome(t)
	srv, _ := newUploadServer(t, http.StatusInternalServerError)
	cfg := &config.Config{Remote: config.Remote{URL: srv.URL + "/dav/", Username: "u", Password: "p"}}
	if err := config.Save(cfg); err != nil {
		t.Fatal(err)
	}

	res, err := appservice.NewApp().Backup()
	if err != nil {
		t.Fatalf("上传失败不应让备份失败: %v", err)
	}
	if res.Uploaded {
		t.Fatalf("上传应失败: %+v", res)
	}
	if res.UploadErr == "" {
		t.Fatalf("结果应带上传错误: %+v", res)
	}
	if _, err := os.Stat(res.Local); err != nil {
		t.Fatalf("本地快照应保留: %v", err)
	}
	saved, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	if saved.LastBackup == "" || saved.LastBackupName != res.Filename {
		t.Fatalf("本地备份成功应更新状态: %+v", saved)
	}
	if saved.LastUpload != "" {
		t.Fatalf("上传失败不应写 LastUpload: %q", saved.LastUpload)
	}
}

// 先做本地备份，之后配置 WebDAV，再点上传应把本地快照上传云端。
func TestUploadSnapshotsAfterLateConfig(t *testing.T) {
	prepareHome(t)
	if err := config.Save(&config.Config{}); err != nil {
		t.Fatal(err)
	}
	a := appservice.NewApp()
	if _, err := a.Backup(); err != nil {
		t.Fatalf("本地备份: %v", err)
	}
	names, err := a.ListLocalSnapshots()
	if err != nil || len(names) != 1 {
		t.Fatalf("本地快照 = %v, err=%v", names, err)
	}

	srv, rec := newUploadServer(t, http.StatusCreated)
	late, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	late.Remote = config.Remote{URL: srv.URL + "/dav/", Username: "u", Password: "p"}
	if err := config.Save(late); err != nil {
		t.Fatal(err)
	}
	res, err := a.UploadSnapshots(context.Background(), nil, names, nil, nil)
	if err != nil {
		t.Fatalf("上传: %v", err)
	}
	if res.Uploaded != 1 || res.Failed != 0 {
		t.Fatalf("上传结果 = %+v", res)
	}
	got := rec.uploaded()
	if len(got) != 1 || !strings.HasSuffix(got[0], names[0]) {
		t.Fatalf("云端收到的路径 = %v, 期望以 %q 结尾", got, names[0])
	}
}

// 内容未变时再备份，若云端缺这份快照应自动上传，而不是重新生成。
func TestBackupSkipMirrorsMissingRemote(t *testing.T) {
	prepareHome(t)
	if err := config.Save(&config.Config{}); err != nil {
		t.Fatal(err)
	}
	a := appservice.NewApp()
	first, err := a.Backup()
	if err != nil {
		t.Fatalf("本地备份: %v", err)
	}

	srv, rec := newUploadServer(t, http.StatusCreated)
	late, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	late.Remote = config.Remote{URL: srv.URL + "/dav/", Username: "u", Password: "p"}
	if err := config.Save(late); err != nil {
		t.Fatal(err)
	}
	second, err := a.Backup()
	if err != nil {
		t.Fatalf("第二次备份: %v", err)
	}
	if !second.Skipped {
		t.Fatalf("内容未变应跳过重复写入，实际 %+v", second)
	}
	if !second.Uploaded {
		t.Fatalf("云端缺失时应上传，实际 %+v", second)
	}
	if got := rec.uploaded(); len(got) != 1 || !strings.HasSuffix(got[0], first.Filename) {
		t.Fatalf("上传路径 = %v", got)
	}

	// 云端已有同一份快照后，后续备份不应重复上传。
	third, err := a.Backup()
	if err != nil {
		t.Fatalf("第三次备份: %v", err)
	}
	if third.Uploaded {
		t.Fatalf("云端已存在时不应重复上传: %+v", third)
	}
	if got := rec.uploaded(); len(got) != 1 {
		t.Fatalf("云端已存在时发生了重复上传: %v", got)
	}
}

// 自定义目录下保留份数仍然生效，且只清理该目录。
func TestPruneInCustomDirByBackup(t *testing.T) {
	prepareHome(t)
	custom := filepath.Join(t.TempDir(), "snapshots")
	if err := os.MkdirAll(custom, 0o700); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 5; i++ {
		name := fmt.Sprintf("%s2026010%d-010101.zip", config.SnapshotPrefix, i)
		if err := os.WriteFile(filepath.Join(custom, name), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := config.Save(&config.Config{LocalDir: custom, KeepSnapshots: 3}); err != nil {
		t.Fatal(err)
	}
	if _, err := appservice.NewApp().Backup(); err != nil {
		t.Fatalf("备份: %v", err)
	}
	entries, err := os.ReadDir(custom)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 3 {
		t.Fatalf("保留 3 份后剩 %d 个", len(entries))
	}
}

// 调小保留份数后，本地应立即收缩到新份数，而不是等下一次备份。
func TestPruneLocalToKeepAfterReduce(t *testing.T) {
	prepareHome(t)
	custom := filepath.Join(t.TempDir(), "snapshots")
	if err := os.MkdirAll(custom, 0o700); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 5; i++ {
		name := fmt.Sprintf("%s2026010%d-010101.zip", config.SnapshotPrefix, i)
		if err := os.WriteFile(filepath.Join(custom, name), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := config.Save(&config.Config{LocalDir: custom, KeepSnapshots: 3}); err != nil {
		t.Fatal(err)
	}

	appservice.NewApp().PruneLocalToKeep()

	names, err := appservice.NewApp().ListLocalSnapshots()
	if err != nil {
		t.Fatal(err)
	}
	if len(names) != 3 {
		t.Fatalf("保留 3 份后列表应为 3，实际 %d 个：%v", len(names), names)
	}
	if names[0] != fmt.Sprintf("%s20260105-010101.zip", config.SnapshotPrefix) {
		t.Fatalf("应保留最新 3 份，实际 %v", names)
	}
}

// 调小保留份数后，云端也应同步收缩，避免合并列表继续显示超额旧快照。
func TestPruneRemoteToKeep(t *testing.T) {
	prepareHome(t)
	srv, rec := newUploadServer(t, http.StatusCreated)
	for i := 1; i <= 5; i++ {
		rec.seed(fmt.Sprintf("/dav/ai-backpack/%s2026010%d-010101.zip", config.SnapshotPrefix, i))
	}
	if err := config.Save(&config.Config{
		KeepSnapshots: 3,
		Remote:        config.Remote{URL: srv.URL + "/dav/", Username: "u", Password: "p"},
	}); err != nil {
		t.Fatal(err)
	}

	removed, err := appservice.NewApp().PruneRemoteToKeep(nil)
	if err != nil {
		t.Fatal(err)
	}
	if removed != 2 {
		t.Fatalf("应删除 2 份旧快照，实际 %d", removed)
	}
	if got := rec.uploaded(); len(got) != 3 {
		t.Fatalf("云端应剩 3 份，实际 %v", got)
	}
}

// 「上传到云端」先按份数清理本地，再上传，云端与本地应完全一致，
// 这样「仅本地」条目归零，「上传到云端」按钮才会消失。
func TestUploadAllAfterPruneLeavesNoLocalOnly(t *testing.T) {
	prepareHome(t)
	custom := filepath.Join(t.TempDir(), "snapshots")
	if err := os.MkdirAll(custom, 0o700); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 4; i++ {
		name := fmt.Sprintf("%s2026010%d-010101.zip", config.SnapshotPrefix, i)
		if err := os.WriteFile(filepath.Join(custom, name), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	srv, _ := newUploadServer(t, http.StatusCreated)
	if err := config.Save(&config.Config{
		LocalDir:      custom,
		KeepSnapshots: 3,
		Remote:        config.Remote{URL: srv.URL + "/dav/", Username: "u", Password: "p"},
	}); err != nil {
		t.Fatal(err)
	}
	a := appservice.NewApp()
	a.PruneLocalToKeep()
	names, err := a.ListLocalSnapshots()
	if err != nil {
		t.Fatal(err)
	}
	if len(names) != 3 {
		t.Fatalf("清理后本地应剩 3 份，实际 %v", names)
	}

	res, err := a.UploadSnapshots(context.Background(), nil, names, nil, nil)
	if err != nil {
		t.Fatalf("上传: %v", err)
	}
	if res.Uploaded != 3 {
		t.Fatalf("应成功上传 3 份，实际 %+v", res)
	}
	remote, err := a.ListRemoteSnapshots()
	if err != nil {
		t.Fatal(err)
	}
	set := make(map[string]bool, len(remote))
	for _, r := range remote {
		set[r.Name] = true
	}
	for _, name := range names {
		if !set[name] {
			t.Fatalf("上传后云端缺少 %q：%v", name, remote)
		}
	}
	if len(remote) != len(names) {
		t.Fatalf("云端份数 %d 与本地 %d 不一致：%v", len(remote), len(names), remote)
	}
}

// 手动上传一份比云端都旧的快照时，不能刚传完就被保留份数清理掉。
func TestUploadProtectsJustSentOldSnapshot(t *testing.T) {
	prepareHome(t)
	custom := filepath.Join(t.TempDir(), "snapshots")
	if err := os.MkdirAll(custom, 0o700); err != nil {
		t.Fatal(err)
	}
	var local []string
	for i := 1; i <= 4; i++ {
		name := fmt.Sprintf("%s2026010%d-010101.zip", config.SnapshotPrefix, i)
		local = append(local, name)
		if err := os.WriteFile(filepath.Join(custom, name), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	srv, rec := newUploadServer(t, http.StatusCreated)
	rec.seed("/dav/ai-backpack/"+local[1], "/dav/ai-backpack/"+local[2], "/dav/ai-backpack/"+local[3])
	if err := config.Save(&config.Config{
		LocalDir:      custom,
		KeepSnapshots: 3,
		Remote:        config.Remote{URL: srv.URL + "/dav/", Username: "u", Password: "p"},
	}); err != nil {
		t.Fatal(err)
	}

	res, err := appservice.NewApp().UploadSnapshots(context.Background(), nil, local[:1], nil, nil)
	if err != nil {
		t.Fatalf("上传: %v", err)
	}
	if res.Uploaded != 1 {
		t.Fatalf("上传结果 = %+v", res)
	}
	for _, p := range rec.removed() {
		if strings.HasSuffix(p, local[0]) {
			t.Fatalf("刚上传的快照被清理：%v", rec.removed())
		}
	}
	if got := rec.uploaded(); len(got) == 0 {
		t.Fatal("云端列表为空")
	} else {
		kept := false
		for _, p := range got {
			if strings.HasSuffix(p, local[0]) {
				kept = true
			}
		}
		if !kept {
			t.Fatalf("刚上传的快照不在云端：%v", got)
		}
	}
}
