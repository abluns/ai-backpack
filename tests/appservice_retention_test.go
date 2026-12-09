package tests

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/abluns/ai-backpack/internal/appservice"
	"github.com/abluns/ai-backpack/internal/config"
)

// 内容指纹与上次成功上传一致时才跳过；缺任一项都不跳过。
func TestShouldSkipBackup(t *testing.T) {
	cases := []struct {
		name string
		cfg  config.Config
		fp   string
		want bool
	}{
		{"完全一致", config.Config{LastFingerprint: "abc", LastBackupName: config.SnapshotPrefix + "1.zip"}, "abc", true},
		{"内容变了", config.Config{LastFingerprint: "abc", LastBackupName: config.SnapshotPrefix + "1.zip"}, "def", false},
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

// 本地清理时删除失败不消耗配额：删不掉的旧快照被跳过后改删下一份，仍收敛到 keep 份。
// 仅在 Windows 验证：Linux 上目录属主总能 unlink，构造不出删除失败。
func TestPruneLocalToKeepSkipsUndeletable(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("仅在 Windows 上能通过持有句柄构造删除失败")
	}
	prepareHome(t)
	dir := filepath.Join(t.TempDir(), "snapshots")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	names := []string{
		config.SnapshotPrefix + "20260101-010101.zip",
		config.SnapshotPrefix + "20260102-010101.zip",
		config.SnapshotPrefix + "20260103-010101.zip",
	}
	for _, n := range names {
		if err := os.WriteFile(filepath.Join(dir, n), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// 持有一个不带删除共享的打开句柄：句柄未关前删除会返回共享冲突。
	held, err := os.Open(filepath.Join(dir, names[0]))
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()
	if err := config.Save(&config.Config{LocalDir: dir, KeepSnapshots: 1}); err != nil {
		t.Fatal(err)
	}

	appservice.NewApp().PruneLocalToKeep()

	left, err := appservice.NewApp().ListLocalSnapshots()
	if err != nil {
		t.Fatal(err)
	}
	if len(left) != 1 || left[0] != names[0] {
		t.Fatalf("应跳过删不掉的 %s 改删下一份，剩 %v", names[0], left)
	}
}

// 云端清理时删除失败不消耗配额：最旧的一份删不掉时改删下一份，仍收敛到 keep 份。
func TestPruneRemoteToKeepSkipsFailedDeletes(t *testing.T) {
	prepareHome(t)
	prefix := "/dav/ai-backpack/" + config.SnapshotPrefix
	names := []string{
		prefix + "20260101-010101.zip",
		prefix + "20260102-010101.zip",
		prefix + "20260103-010101.zip",
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case "PROPFIND":
			var b strings.Builder
			b.WriteString(`<?xml version="1.0"?><D:multistatus xmlns:D="DAV:">`)
			for _, p := range names {
				fmt.Fprintf(&b, `<D:response><D:href>%s</D:href><D:propstat><D:prop><D:getcontentlength>1</D:getcontentlength></D:prop><D:status>HTTP/1.1 200 OK</D:status></D:propstat></D:response>`, p)
			}
			b.WriteString(`</D:multistatus>`)
			w.Header().Set("Content-Type", "application/xml")
			w.WriteHeader(http.StatusMultiStatus)
			_, _ = io.WriteString(w, b.String())
		case "DELETE":
			if r.URL.Path == names[0] {
				w.WriteHeader(http.StatusForbidden) // 最旧的一份删不掉
				return
			}
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	}))
	t.Cleanup(srv.Close)
	if err := config.Save(&config.Config{
		KeepSnapshots: 1,
		Remote:        config.Remote{URL: srv.URL + "/dav/", Username: "u", Password: "p"},
	}); err != nil {
		t.Fatal(err)
	}

	removed, err := appservice.NewApp().PruneRemoteToKeep(nil)
	if err != nil {
		t.Fatal(err)
	}
	if removed != 2 {
		t.Fatalf("最旧一份删除失败时应改删后两份，实际删除 %d 份", removed)
	}
}
