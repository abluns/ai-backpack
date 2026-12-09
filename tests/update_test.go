package tests

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/abluns/ai-backpack/internal/update"
)

func TestParseVersionAndCompare(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"v0.1.0", "0.1.0"},
		{"0.2", "0.2"},
		{"release-1.2.3-beta", "1.2.3"},
		{"1.2.3.4", "1.2.3.4"},
	}
	for _, c := range cases {
		v, ok := update.ParseVersion(c.in)
		if !ok || v.String() != c.want {
			t.Fatalf("ParseVersion(%q) = %q, %v", c.in, v.String(), ok)
		}
	}
	if _, ok := update.ParseVersion("dev"); ok {
		t.Fatal("dev 不应解析出版本号")
	}

	v010, _ := update.ParseVersion("0.1.0")
	v020, _ := update.ParseVersion("v0.2.0")
	v0100, _ := update.ParseVersion("0.1")
	if v010.Compare(v020) != -1 || v020.Compare(v010) != 1 || v010.Compare(v0100) != 0 {
		t.Fatalf("版本比较结果错误")
	}
}

func TestIsNewer(t *testing.T) {
	created := time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)
	rel := func(tag string, at time.Time) *update.Release {
		return &update.Release{TagName: tag, CreatedAt: at}
	}

	if !update.IsNewer(rel("v0.2.0", created), "0.1.0", "", time.Time{}) {
		t.Fatal("更高版本号应提示更新")
	}
	if update.IsNewer(rel("v0.0.9", created), "0.1.0", "", time.Time{}) {
		t.Fatal("更低版本号不应提示更新")
	}
	// 本地构建与远程同版本时不应误报，即使远程创建时间更晚。
	if update.IsNewer(rel("v0.1.0", created), "0.1.0", "", time.Time{}) {
		t.Fatal("同版本号且未安装过发行版时不应提示更新")
	}

	// 已安装同版本发行版：远程重新发布更晚的构建才提示。
	installedAt := created.Add(-time.Hour)
	if update.IsNewer(rel("v0.2.0", created), "0.1.0", "v0.2.0", created) {
		t.Fatal("已经安装过该版本时不应重复提示")
	}
	if !update.IsNewer(rel("v0.2.0", created), "0.1.0", "v0.2.0", installedAt) {
		t.Fatal("同版本号重新发布后应再次提示")
	}
}

func TestParseChecksum(t *testing.T) {
	hash := strings.Repeat("a", 64)
	cases := []struct {
		name string
		text string
		want string
	}{
		{"sha256sum", hash + "  ai-backpack.exe\n", hash},
		{"sha256sum-star", hash + " *ai-backpack.exe\n", hash},
		{"bsd", "SHA256 (ai-backpack.exe) = " + hash + "\n", hash},
		{"certutil", "SHA256 hash of file ai-backpack.exe:\n" + spacedHash(hash) + "\nCertUtil: -hashfile command completed successfully.\n", hash},
		{"bare", hash + "\n", hash},
		{"multiple", strings.Repeat("b", 64) + "  other.exe\n" + hash + "  ai-backpack.exe\n", hash},
	}
	for _, c := range cases {
		got, err := update.ParseChecksum(c.text, "ai-backpack.exe")
		if err != nil || got != c.want {
			t.Fatalf("%s: got %q, err %v", c.name, got, err)
		}
	}
	if _, err := update.ParseChecksum("", "ai-backpack.exe"); err == nil {
		t.Fatal("空校验文件应报错")
	}
	if _, err := update.ParseChecksum(strings.Repeat("b", 64)+"  other.exe\n"+strings.Repeat("c", 64)+"  second.exe\n", "ai-backpack.exe"); err == nil {
		t.Fatal("找不到目标文件时应报错")
	}
}

func spacedHash(hash string) string {
	var pairs []string
	for i := 0; i < len(hash); i += 2 {
		pairs = append(pairs, hash[i:i+2])
	}
	return strings.Join(pairs, " ")
}

func TestLatestRelease(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/repos/owner/repo/releases/latest" {
			t.Fatalf("请求路径错误: %s", r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"tag_name": "v0.2.0",
			"name": "0.2.0",
			"prerelease": false,
			"created_at": "2026-12-05T10:30:00+08:00",
			"assets": [
				{"name":"ai-backpack.exe","browser_download_url":"https://example.com/app.exe","type":"attach","digest":"sha256:dddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddd"},
				{"name":"ai-backpack.exe.sha256","browser_download_url":"https://example.com/app.sha256","type":"attach"}
			]
		}`))
	}))
	defer srv.Close()

	rel, err := update.LatestFrom(context.Background(), srv.URL, "owner", "repo")
	if err != nil {
		t.Fatal(err)
	}
	if rel.TagName != "v0.2.0" || rel.CreatedAt.IsZero() {
		t.Fatalf("解析结果错误: %+v", rel)
	}
	exe, err := rel.WindowsAsset()
	if err != nil || exe.Name != "ai-backpack.exe" {
		t.Fatalf("选择 exe 失败: %+v, %v", exe, err)
	}
	if got, ok := exe.SHA256(); !ok || got != strings.Repeat("d", 64) {
		t.Fatalf("digest 解析失败: %q, %v", got, ok)
	}
	want, err := rel.Checksum(context.Background(), exe)
	if err != nil || want != strings.Repeat("d", 64) {
		t.Fatalf("Checksum 应优先使用 digest: %q, %v", want, err)
	}
	sum, err := rel.ChecksumAsset(exe.Name)
	if err != nil || sum.Name != "ai-backpack.exe.sha256" {
		t.Fatalf("选择校验文件失败: %+v, %v", sum, err)
	}
}

func TestLatestNoRelease(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error_message":"Release not found"}`))
	}))
	defer srv.Close()
	if _, err := update.LatestFrom(context.Background(), srv.URL, "owner", "repo"); !errors.Is(err, update.ErrNoRelease) {
		t.Fatalf("err = %v, 期望 ErrNoRelease", err)
	}
}

func TestLatestServerError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()
	if _, err := update.LatestFrom(context.Background(), srv.URL, "owner", "repo"); err == nil || errors.Is(err, update.ErrNoRelease) {
		t.Fatalf("err = %v, 期望普通错误", err)
	}
}

func TestDownloadAndVerify(t *testing.T) {
	payload := []byte("fake windows executable")
	sum := sha256.Sum256(payload)
	hexSum := hex.EncodeToString(sum[:])

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/app.exe":
			_, _ = w.Write(payload)
		case "/app.exe.sha256":
			_, _ = w.Write([]byte(hexSum + "  ai-backpack.exe\n"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	dest := filepath.Join(t.TempDir(), "ai-backpack.exe")
	if err := update.Download(context.Background(), srv.URL+"/app.exe", dest, nil); err != nil {
		t.Fatal(err)
	}
	text, err := update.FetchText(context.Background(), srv.URL+"/app.exe.sha256", 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	want, err := update.ParseChecksum(text, "ai-backpack.exe")
	if err != nil {
		t.Fatal(err)
	}
	if err := update.VerifySHA256(dest, want); err != nil {
		t.Fatal(err)
	}
	got, err := update.SHA256File(dest)
	if err != nil || got != hexSum {
		t.Fatalf("SHA256 = %q, err %v", got, err)
	}

	bad := filepath.Join(t.TempDir(), "bad.exe")
	if err := os.WriteFile(bad, []byte("tampered"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := update.VerifySHA256(bad, want); err == nil {
		t.Fatal("校验不匹配时应报错")
	}
}

func TestWindowsAssetMissing(t *testing.T) {
	rel := &update.Release{Assets: []update.Asset{{Name: "source.zip", Type: "source"}}}
	if _, err := rel.WindowsAsset(); !errors.Is(err, update.ErrNoExecutable) {
		t.Fatalf("err = %v, 期望 ErrNoExecutable", err)
	}
	if _, err := rel.ChecksumAsset("ai-backpack.exe"); !errors.Is(err, update.ErrNoChecksum) {
		t.Fatalf("err = %v, 期望 ErrNoChecksum", err)
	}
}

func TestDownloadURLsOnlyGitHubRelease(t *testing.T) {
	release := "https://github.com/abluns/ai-backpack/releases/download/v0.3.3/ai-backpack.exe"
	got := update.DownloadURLs(release, update.SourceGitHub)
	want := []string{
		release,
		"https://ghfast.top/" + release,
		"https://gh-proxy.com/" + release,
	}
	if len(got) != len(want) {
		t.Fatalf("候选数 = %d，期望 %d：%v", len(got), len(want), got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("候选[%d] = %q，期望 %q", i, got[i], want[i])
		}
	}

	// GitCode 与非 release 地址必须保持单条，不能拼镜像前缀。
	for _, c := range []struct {
		url    string
		source update.Source
	}{
		{"https://gitcode.com/abluns/ai-backpack/releases/download/v0.3.3/ai-backpack.exe", update.SourceGitCode},
		{"https://github.com/abluns/ai-backpack/archive/refs/heads/main.zip", update.SourceGitHub},
	} {
		got := update.DownloadURLs(c.url, c.source)
		if len(got) != 1 || got[0] != c.url {
			t.Fatalf("DownloadURLs(%q, %s) = %v，期望单条原地址", c.url, c.source, got)
		}
	}
}

func TestDownloadWithMirrorsSingleURLUnchanged(t *testing.T) {
	payload := []byte("direct download")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(payload)
	}))
	defer srv.Close()

	dest := filepath.Join(t.TempDir(), "app.exe")
	var resets int
	err := update.DownloadWithMirrors(context.Background(), []string{srv.URL + "/app.exe"}, dest,
		func(done, total int64) {
			if done == 0 && total == -1 {
				resets++
			}
		})
	if err != nil {
		t.Fatal(err)
	}
	if resets != 0 {
		t.Fatalf("单地址不应重置进度，实际 %d 次", resets)
	}
	got, err := os.ReadFile(dest)
	if err != nil || string(got) != string(payload) {
		t.Fatalf("内容 = %q, err %v，期望 %q", got, err, payload)
	}
}

func TestDownloadWithMirrorsFallbackOnError(t *testing.T) {
	payload := []byte("mirror payload")
	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer bad.Close()
	good := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(payload)
	}))
	defer good.Close()

	dest := filepath.Join(t.TempDir(), "app.exe")
	var resets int
	err := update.DownloadWithMirrors(context.Background(), []string{bad.URL, good.URL}, dest,
		func(done, total int64) {
			if done == 0 && total == -1 {
				resets++
			}
		})
	if err != nil {
		t.Fatal(err)
	}
	if resets != 1 {
		t.Fatalf("切换时应重置一次进度，实际 %d 次", resets)
	}
	got, err := os.ReadFile(dest)
	if err != nil || string(got) != string(payload) {
		t.Fatalf("内容 = %q, err %v，期望来自第二条线路的 %q", got, err, payload)
	}
}

func TestDownloadWithMirrorsFallbackOnSlow(t *testing.T) {
	payload := []byte("fast mirror")
	// 只发 1KB 后挂住，直到客户端取消；探测窗口结束会切断这条线路。
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "1048576")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(make([]byte, 1024))
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		<-r.Context().Done()
	}))
	defer slow.Close()
	good := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(payload)
	}))
	defer good.Close()

	dest := filepath.Join(t.TempDir(), "app.exe")
	if err := update.DownloadWithMirrors(context.Background(), []string{slow.URL, good.URL}, dest, nil); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(dest)
	if err != nil || string(got) != string(payload) {
		t.Fatalf("内容 = %q, err %v，期望来自第二条线路的 %q", got, err, payload)
	}
}

func TestDownloadWithMirrorsAllFail(t *testing.T) {
	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer bad.Close()

	dest := filepath.Join(t.TempDir(), "app.exe")
	err := update.DownloadWithMirrors(context.Background(), []string{bad.URL, bad.URL}, dest, nil)
	if err == nil {
		t.Fatal("全部线路失败时应返回错误")
	}
	if !strings.Contains(err.Error(), "已尝试 2 条") {
		t.Fatalf("错误信息 = %q，期望包含尝试条数", err)
	}
}

func TestDownloadWithMirrorsCancel(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		_, _ = w.Write([]byte("ok"))
	}))
	defer srv.Close()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	dest := filepath.Join(t.TempDir(), "app.exe")
	err := update.DownloadWithMirrors(ctx, []string{srv.URL + "/a", srv.URL + "/b"}, dest, nil)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v，期望 context.Canceled", err)
	}
	if calls.Load() != 0 {
		t.Fatalf("已取消仍发起 %d 次请求", calls.Load())
	}
}
