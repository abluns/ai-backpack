package update

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// stubSourceBase 把某个来源的接口地址临时指向测试服务器。
func stubSourceBase(t *testing.T, s Source, base string) {
	t.Helper()
	for i := range sourceSpecs {
		if sourceSpecs[i].id != s {
			continue
		}
		old := sourceSpecs[i].spec.base
		sourceSpecs[i].spec.base = base
		t.Cleanup(func() { sourceSpecs[i].spec.base = old })
		return
	}
	t.Fatalf("来源 %s 不存在", s)
}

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
	want := []Source{SourceGitHub, SourceGitCode}
	got := Sources()
	if len(got) != len(want) {
		t.Fatalf("Sources() = %v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("Sources()[%d] = %s，期望 %s", i, got[i], want[i])
		}
	}
	if SourceName(SourceGitCode) != "GitCode" {
		t.Fatalf("SourceName(GitCode) = %q", SourceName(SourceGitCode))
	}
	cases := map[string]Source{
		"":        SourceGitHub,
		"GITHUB":  SourceGitHub,
		"gitcode": SourceGitCode,
		"unknown": SourceGitHub,
	}
	for in, want := range cases {
		if got := NormalizeSource(in); got != want {
			t.Fatalf("NormalizeSource(%q) = %s，期望 %s", in, got, want)
		}
	}
}

func TestLatestFromSourceRequest(t *testing.T) {
	cases := []struct {
		source Source
		path   string
		query  string
		accept string
	}{
		{SourceGitHub, "/repos/abluns/ai-backpack/releases/latest", "", "application/json"},
		{SourceGitCode, "/repos/abluns/ai-backpack/releases/latest", "type=latest", "application/json"},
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
			stubSourceBase(t, c.source, srv.URL)

			rel, err := LatestFromSource(context.Background(), c.source)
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
	stubSourceBase(t, SourceGitHub, srv.URL)

	if _, err := LatestFromSource(context.Background(), SourceGitHub); err != nil {
		t.Fatal(err)
	}
}
