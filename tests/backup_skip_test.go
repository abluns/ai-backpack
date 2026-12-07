package tests

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"

	"github.com/abluns/ai-backpack/internal/appservice"
	"github.com/abluns/ai-backpack/internal/config"
)

// 新建伪 WebDAV 服务器：记录上传，按目录动态应答 PROPFIND。
func newSkipTestServer(t *testing.T) *httptest.Server {
	t.Helper()
	var mu sync.Mutex
	uploads := map[string][]byte{}
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch r.Method {
		case "PROPFIND":
			var files []string
			dir := strings.TrimRight(r.URL.Path, "/") + "/"
			for p := range uploads {
				if strings.HasPrefix(p, dir) {
					files = append(files, p)
				}
			}
			sort.Strings(files)
			var b strings.Builder
			b.WriteString(`<?xml version="1.0"?><D:multistatus xmlns:D="DAV:">`)
			for _, p := range files {
				fmt.Fprintf(&b, `<D:response><D:href>%s</D:href><D:propstat><D:prop><D:getcontentlength>1</D:getcontentlength></D:prop><D:status>HTTP/1.1 200 OK</D:status></D:propstat></D:response>`, p)
			}
			b.WriteString(`</D:multistatus>`)
			w.Header().Set("Content-Type", "application/xml")
			w.WriteHeader(http.StatusMultiStatus)
			_, _ = io.WriteString(w, b.String())
		case "MKCOL":
			w.WriteHeader(http.StatusCreated)
		case "PUT":
			body, _ := io.ReadAll(r.Body)
			uploads[r.URL.Path] = body
			w.WriteHeader(http.StatusCreated)
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	}))
}

// 红绿灯（判定核心）：内容未变时连续两次备份，第二次应跳过。
func TestBackupSkipsWhenContentUnchanged(t *testing.T) {
	home := t.TempDir()
	t.Setenv("USERPROFILE", home)
	t.Setenv("HOME", home)
	t.Setenv("APPDATA", home)

	if err := os.MkdirAll(filepath.Join(home, ".claude"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".claude", "CLAUDE.md"), []byte("rules"), 0o600); err != nil {
		t.Fatal(err)
	}

	srv := newSkipTestServer(t)
	defer srv.Close()

	cfg := &config.Config{
		Remote: config.Remote{URL: srv.URL + "/dav/", Username: "u", Password: "p"},
	}
	app := appservice.NewApp()

	r1, err := app.BackupContext(context.Background(), cfg, nil, nil)
	if err != nil {
		t.Fatalf("第一次备份: %v", err)
	}
	if r1.Skipped {
		t.Fatalf("第一次备份不应跳过")
	}

	r2, err := app.BackupContext(context.Background(), cfg, nil, nil)
	if err != nil {
		t.Fatalf("第二次备份: %v", err)
	}
	if !r2.Skipped {
		t.Fatalf("第二次备份应跳过（内容未变），实际重新上传: %+v", r2)
	}
}

// 红绿灯（UI 调用链形状）：每次点击都拷贝 a.cfg 传入，备份完成后
// afterBackupReload 以磁盘为准同步状态字段、保留表单字段。若指纹字段没有
// 落盘或没有随状态字段同步回 UI，第二次点击仍会重新上传。
func TestBackupSkipSurvivesUIClicks(t *testing.T) {
	home := t.TempDir()
	t.Setenv("USERPROFILE", home)
	t.Setenv("HOME", home)
	t.Setenv("APPDATA", home)

	if err := os.MkdirAll(filepath.Join(home, ".claude"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".claude", "CLAUDE.md"), []byte("rules"), 0o600); err != nil {
		t.Fatal(err)
	}

	srv := newSkipTestServer(t)
	defer srv.Close()

	// uiCfg 模拟主界面常驻的 a.cfg；每次点击拷贝一份传入（与 startBackup 一致）。
	uiCfg := &config.Config{
		Remote: config.Remote{URL: srv.URL + "/dav/", Username: "u", Password: "p"},
	}
	app := appservice.NewApp()

	click := func() *appservice.BackupResult {
		cfg := *uiCfg
		res, err := app.BackupContext(context.Background(), &cfg, nil, nil)
		if err != nil {
			t.Fatalf("备份: %v", err)
		}
		// 模拟 afterBackupReload：状态字段以磁盘为准，表单字段保留（与 main.go 实现一致）。
		if saved, err := config.LoadOrCreate(); err == nil {
			form := *uiCfg
			*uiCfg = *saved
			uiCfg.Remote = form.Remote
			uiCfg.EncryptionKey = form.EncryptionKey
			uiCfg.Sources = form.Sources
			uiCfg.KeepSnapshots = form.KeepSnapshots
			uiCfg.AutoBackup = form.AutoBackup
			uiCfg.AutoBackupHours = form.AutoBackupHours
		}
		return res
	}

	if res := click(); res.Skipped {
		t.Fatalf("第一次点击不应跳过")
	}
	if res := click(); !res.Skipped {
		t.Fatalf("第二次点击应跳过（内容未变），实际重新上传——UI 配置未回读指纹字段")
	}
}
