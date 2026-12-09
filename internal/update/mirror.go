package update

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"
	"time"
)

// githubMirrors 是 GitHub 下载加速前缀，按顺序回退。
// 这些服务只代理 github.com 的文件下载，不代理 api.github.com。
var githubMirrors = []string{
	"https://ghfast.top/",
	"https://gh-proxy.com/",
}

// mirrorClient 把 DNS/TCP/TLS 建连和响应头各限制在探测窗口内，迟迟不回头
// 就视为该线路不可用；总时长与原来的 downloadClient 一致，仍由调用方控制。
var mirrorClient = &http.Client{
	Timeout: downloadClient.Timeout,
	Transport: func() http.RoundTripper {
		t := http.DefaultTransport.(*http.Transport).Clone()
		t.DialContext = (&net.Dialer{Timeout: probeWindow, KeepAlive: 30 * time.Second}).DialContext
		t.TLSHandshakeTimeout = probeWindow
		t.ResponseHeaderTimeout = probeWindow
		return t
	}(),
}

// errSlowMirror 表示某条线路在探测窗口内速度不足，已切到下一条。
var errSlowMirror = errors.New("下载线路响应过慢")

// DownloadURLs 返回按优先级排列的下载候选地址。
// 仅当来源是 GitHub 且地址是 GitHub release 附件时才追加镜像；
// GitCode 或自建地址保持原样，避免把非 GitHub 链接拼到镜像后面。
func DownloadURLs(rawURL string, source Source) []string {
	urls := []string{rawURL}
	if source != SourceGitHub || !isGitHubReleaseURL(rawURL) {
		return urls
	}
	for _, prefix := range githubMirrors {
		urls = append(urls, strings.TrimRight(prefix, "/")+"/"+strings.TrimLeft(rawURL, "/"))
	}
	return urls
}

func isGitHubReleaseURL(rawURL string) bool {
	u, err := url.Parse(rawURL)
	if err != nil {
		return false
	}
	host := strings.ToLower(u.Hostname())
	if host != "github.com" && host != "www.github.com" {
		return false
	}
	return strings.Contains(u.Path, "/releases/download/")
}

// DownloadWithMirrors 按候选顺序下载到 dest。某条线路连接失败、HTTP 错误或
// 探测窗口内速度低于 100KB/s 时，取消该次请求并尝试下一条；
// 只有调用方主动取消 context 才会中止整个流程。
// 切换线路时通过 progress 上报 (0, -1)，界面据此重置进度。
// 只有一个候选时直接走 Download，GitCode 等非 GitHub 来源的行为完全不变。
func DownloadWithMirrors(ctx context.Context, urls []string, dest string, progress Progress) error {
	if len(urls) == 1 {
		return Download(ctx, urls[0], dest, progress)
	}
	if len(urls) == 0 {
		return errors.New("没有可用下载地址")
	}
	var lastErr error
	for i, u := range urls {
		if err := ctx.Err(); err != nil {
			return err
		}
		if i > 0 && progress != nil {
			progress(0, -1)
		}
		err := downloadProbed(ctx, u, dest, progress)
		if err == nil {
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		lastErr = err
	}
	return fmt.Errorf("所有下载线路均失败（已尝试 %d 条）：%w", len(urls), lastErr)
}

func downloadProbed(ctx context.Context, rawURL, dest string, progress Progress) error {
	attemptCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	var slow atomic.Bool
	return fetchToFile(attemptCtx, mirrorClient, rawURL, dest, progress, func(w io.Writer, body io.Reader, pw *progressWriter) error {
		finished := make(chan struct{})
		go func() {
			timer := time.NewTimer(probeWindow)
			defer timer.Stop()
			select {
			case <-timer.C:
				need := int64(minSpeed) * int64(probeWindow/time.Second)
				if pw.total > 0 && pw.total < need {
					need = pw.total
				}
				if pw.done.Load() < need {
					slow.Store(true)
					cancel()
				}
			case <-finished:
			}
		}()
		_, copyErr := io.Copy(w, body)
		close(finished)
		if copyErr != nil && slow.Load() {
			return errSlowMirror
		}
		return copyErr
	})
}
