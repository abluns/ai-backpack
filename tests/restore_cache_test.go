package tests

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/abluns/ai-config-backup/internal/appservice"
	"github.com/abluns/ai-config-backup/internal/backup"
	"github.com/abluns/ai-config-backup/internal/config"
)

// 从云端恢复时，下载的快照应同时存到本地：列表显示「本地+云端」，
// 第二次恢复直接复用本地副本，不再重复下载。
func TestPeekRemoteCachesLocally(t *testing.T) {
	home := t.TempDir()
	t.Setenv("USERPROFILE", home)
	t.Setenv("HOME", home)
	t.Setenv("APPDATA", home)

	// 造一份带 manifest 的合法快照，作为“云端”内容。
	src := filepath.Join(home, "src")
	if err := os.MkdirAll(filepath.Join(src, ".claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, ".claude", "CLAUDE.md"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	snap, err := backup.BuildSelected(src, "", nil, nil)
	if err != nil {
		t.Fatal(err)
	}

	var hits int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		atomic.AddInt32(&hits, 1)
		_, _ = w.Write(snap.Data)
	}))
	defer srv.Close()

	if err := config.Save(&config.Config{Remote: config.Remote{
		URL: srv.URL, Username: "u", Password: "p",
	}}); err != nil {
		t.Fatal(err)
	}

	a := appservice.NewApp()
	info, data, err := a.PeekRemote(context.Background(), snap.Filename, nil)
	if err != nil {
		t.Fatalf("首次 PeekRemote: %v", err)
	}
	if info.LocalCached {
		t.Error("首次应为真实下载，不应标记为本地缓存")
	}
	if len(data) != len(snap.Data) {
		t.Fatalf("下载长度 = %d, 期望 %d", len(data), len(snap.Data))
	}
	if atomic.LoadInt32(&hits) != 1 {
		t.Fatalf("首次应请求一次，实际 %d", hits)
	}

	// 本地应存在与云端同名的一份副本。
	localPath := filepath.Join(home, "ai-config-backup", "snapshots", snap.Filename)
	if _, err := os.Stat(localPath); err != nil {
		t.Fatalf("云端快照应缓存到本地: %v", err)
	}

	// 第二次：直接用本地副本，不再命中服务器。
	info2, _, err := a.PeekRemote(context.Background(), snap.Filename, nil)
	if err != nil {
		t.Fatalf("第二次 PeekRemote: %v", err)
	}
	if !info2.LocalCached {
		t.Error("第二次应复用本地副本")
	}
	if got := atomic.LoadInt32(&hits); got != 1 {
		t.Fatalf("第二次不应再下载，实际请求 %d 次", got)
	}
}

// 本地副本损坏时应删除并重新下载。
func TestPeekRemoteReplacesCorruptLocal(t *testing.T) {
	home := t.TempDir()
	t.Setenv("USERPROFILE", home)
	t.Setenv("HOME", home)
	t.Setenv("APPDATA", home)

	src := filepath.Join(home, "src")
	if err := os.MkdirAll(filepath.Join(src, ".claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, ".claude", "CLAUDE.md"), []byte("y"), 0o600); err != nil {
		t.Fatal(err)
	}
	snap, err := backup.BuildSelected(src, "", nil, nil)
	if err != nil {
		t.Fatal(err)
	}

	var hits int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&hits, 1)
		_, _ = w.Write(snap.Data)
	}))
	defer srv.Close()

	if err := config.Save(&config.Config{Remote: config.Remote{
		URL: srv.URL, Username: "u", Password: "p",
	}}); err != nil {
		t.Fatal(err)
	}

	localPath := filepath.Join(home, "ai-config-backup", "snapshots", snap.Filename)
	if err := os.MkdirAll(filepath.Dir(localPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(localPath, []byte("broken"), 0o600); err != nil {
		t.Fatal(err)
	}

	a := appservice.NewApp()
	info, _, err := a.PeekRemote(context.Background(), snap.Filename, nil)
	if err != nil {
		t.Fatalf("损坏本地副本时应重新下载: %v", err)
	}
	if info.LocalCached {
		t.Error("本地副本损坏，不应标记为缓存命中")
	}
	if atomic.LoadInt32(&hits) != 1 {
		t.Fatalf("应重新下载一次，实际 %d", hits)
	}
	got, err := os.ReadFile(localPath)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != len(snap.Data) {
		t.Fatalf("本地副本应被修复，长度 %d, 期望 %d", len(got), len(snap.Data))
	}
}
