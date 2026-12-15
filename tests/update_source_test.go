package tests

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/abluns/ai-backpack/internal/update"
)

func releaseJSON() string {
	return `{
		"tag_name": "v0.3.1",
		"name": "v0.3.1",
		"prerelease": false,
		"created_at": "2026-12-07T08:46:44Z",
		"assets": [
			{"name": "ai-backpack.exe", "browser_download_url": "https://example.com/app.exe",
			 "size": 1024, "digest": "sha256:dddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddd"}
		]
	}`
}

func TestSourcesAndNormalize(t *testing.T) {
	want := []update.Source{update.SourceGitHub, update.SourceGitCode}
	got := update.Sources()
	if len(got) != len(want) {
		t.Fatalf("Sources() = %v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("Sources()[%d] = %s，期望 %s", i, got[i], want[i])
		}
	}
	if update.SourceName(update.SourceGitCode) != "GitCode" {
		t.Fatalf("SourceName(GitCode) = %q", update.SourceName(update.SourceGitCode))
	}
	cases := map[string]update.Source{
		"":        update.SourceGitHub,
		"GITHUB":  update.SourceGitHub,
		"gitcode": update.SourceGitCode,
		"unknown": update.SourceGitHub,
	}
	for in, want := range cases {
		if got := update.NormalizeSource(in); got != want {
			t.Fatalf("NormalizeSource(%q) = %s，期望 %s", in, got, want)
		}
	}
}

func TestLatestFromSourceRequest(t *testing.T) {
	cases := []struct {
		source update.Source
		path   string
		query  string
		accept string
	}{
		{update.SourceGitHub, "/repos/abluns/ai-backpack/releases/latest", "", "application/json"},
		{update.SourceGitCode, "/repos/abluns/ai-backpack/releases/latest", "type=latest", "application/json"},
	}
	for _, c := range cases {
		t.Run(string(c.source), func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != c.path {
					t.Errorf("请求路径 = %q，期望 %q", r.URL.Path, c.path)
				}
				if r.URL.RawQuery != c.query {
					t.Errorf("查询参数 = %q，期望 %q", r.URL.RawQuery, c.query)
				}
				if got := r.Header.Get("Accept"); got != c.accept {
					t.Errorf("Accept = %q，期望 %q", got, c.accept)
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(releaseJSON()))
			}))
			defer srv.Close()
			restore, ok := update.SetSourceBase(c.source, srv.URL)
			if !ok {
				t.Fatalf("来源 %s 不存在", c.source)
			}
			t.Cleanup(restore)

			rel, err := update.LatestFromSource(context.Background(), c.source)
			if err != nil {
				t.Fatal(err)
			}
			exe, err := rel.WindowsAsset()
			if err != nil {
				t.Fatal(err)
			}
			if got, ok := exe.SHA256(); !ok || got != strings.Repeat("d", 64) {
				t.Fatalf("digest 解析失败: %q, %v", got, ok)
			}
		})
	}
}

func TestGitHubAuthHeader(t *testing.T) {
	t.Setenv("GITHUB_TOKEN", "secret-token")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Authorization"); got != "Bearer secret-token" {
			t.Errorf("Authorization = %q", got)
		}
		_, _ = w.Write([]byte(releaseJSON()))
	}))
	defer srv.Close()
	restore, ok := update.SetSourceBase(update.SourceGitHub, srv.URL)
	if !ok {
		t.Fatal("来源 github 不存在")
	}
	t.Cleanup(restore)

	if _, err := update.LatestFromSource(context.Background(), update.SourceGitHub); err != nil {
		t.Fatal(err)
	}
}

// TestGitCodeAuthHeader 确认设置 GITCODE_TOKEN 后按 Bearer 方式携带令牌，
// 走账号独立的接口配额，缓解匿名共享 IP 配额触发 429 的问题。
func TestGitCodeAuthHeader(t *testing.T) {
	t.Setenv("GITCODE_TOKEN", "gitcode-secret")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Authorization"); got != "Bearer gitcode-secret" {
			t.Errorf("Authorization = %q，期望携带 GITCODE_TOKEN", got)
		}
		_, _ = w.Write([]byte(releaseJSON()))
	}))
	defer srv.Close()
	restore, ok := update.SetSourceBase(update.SourceGitCode, srv.URL)
	if !ok {
		t.Fatal("来源 gitcode 不存在")
	}
	t.Cleanup(restore)

	if _, err := update.LatestFromSource(context.Background(), update.SourceGitCode); err != nil {
		t.Fatal(err)
	}
}

// TestGitCodeAnonymousRequest 确认未设置 GITCODE_TOKEN 时不携带 Authorization 头，行为与旧版一致。
func TestGitCodeAnonymousRequest(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Authorization"); got != "" {
			t.Errorf("匿名请求不应携带 Authorization，实际 %q", got)
		}
		_, _ = w.Write([]byte(releaseJSON()))
	}))
	defer srv.Close()
	restore, ok := update.SetSourceBase(update.SourceGitCode, srv.URL)
	if !ok {
		t.Fatal("来源 gitcode 不存在")
	}
	t.Cleanup(restore)

	if _, err := update.LatestFromSource(context.Background(), update.SourceGitCode); err != nil {
		t.Fatal(err)
	}
}
