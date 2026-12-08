// Package webdav 用标准库 net/http 实现最小 WebDAV 客户端：PROPFIND / MKCOL / PUT / GET / DELETE。
package webdav

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"strings"
	"sync/atomic"
	"time"
)

// Client 是一个 WebDAV 客户端。
type Client struct {
	baseURL   string
	username  string
	password  string
	http      *http.Client
	transport *http.Transport
}

// 超时参数集中在这里：都是针对慢速网盘的宽限值，调整只改这一处。
const (
	// responseHeaderTimeout 兜住“连上了但不回响应”。
	responseHeaderTimeout = 60 * time.Second
	// tlsHandshakeTimeout 是 TLS 握手超时。
	tlsHandshakeTimeout = 20 * time.Second
	// idleConnTimeout 是空闲连接回收时间。
	idleConnTimeout = 90 * time.Second
	// uploadStall 是上传时读响应的停滞上限，超时判定为失败。
	uploadStall = 60 * time.Second
	// downloadStall 是下载时读数据的停滞上限，超时判定为失败。
	downloadStall = 60 * time.Second
)

// New 创建客户端。baseURL 为完整 WebDAV 地址，如 https://dav.example.com/dav/。
// 不设整体 Timeout：慢速网盘上几 MB 的快照可能要十几分钟，整体超时会让恢复必然失败。
// 用 ResponseHeaderTimeout 兜住“连上了但不回响应”，下载停滞由 DownloadContext 的看门狗处理。
func New(baseURL, username, password string) *Client {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.ResponseHeaderTimeout = responseHeaderTimeout
	transport.TLSHandshakeTimeout = tlsHandshakeTimeout
	transport.IdleConnTimeout = idleConnTimeout
	return &Client{
		baseURL:   strings.TrimRight(baseURL, "/") + "/",
		username:  username,
		password:  password,
		http:      &http.Client{Transport: transport},
		transport: transport,
	}
}

// SkipTLSVerify 关闭 HTTPS 证书校验，用于自签名证书的 NAS / 自建 WebDAV。
// 调用后本客户端对后续所有请求不再校验证书链与主机名；默认连接始终严格校验。
func (c *Client) SkipTLSVerify() {
	if c.transport.TLSClientConfig == nil {
		c.transport.TLSClientConfig = &tls.Config{}
	}
	c.transport.TLSClientConfig.InsecureSkipVerify = true
}

func (c *Client) do(method, rel string, body io.Reader, headers map[string]string) (*http.Response, error) {
	return c.doCtx(context.Background(), method, rel, body, headers)
}

// doCtx 与 do 相同，但请求随 ctx 取消，用于下载快照等可中止的长操作。
func (c *Client) doCtx(ctx context.Context, method, rel string, body io.Reader, headers map[string]string) (*http.Response, error) {
	u, err := url.Parse(c.baseURL + strings.TrimLeft(rel, "/"))
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, method, u.String(), body)
	if err != nil {
		return nil, err
	}
	req.SetBasicAuth(c.username, c.password)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	return c.http.Do(req)
}

// TestConnection 用 PROPFIND 验证地址与凭据是否可用。
func (c *Client) TestConnection() error {
	resp, err := c.do("PROPFIND", "", strings.NewReader(`<?xml version="1.0"?><D:propfind xmlns:D="DAV:"><D:prop><D:displayname/></D:prop></D:propfind>`), map[string]string{
		"Depth":        "0",
		"Content-Type": "application/xml; charset=utf-8",
	})
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("连接失败: HTTP %s", resp.Status)
	}
	return nil
}

// MkdirAll 递归创建远端目录。MKCOL 要求父目录已存在，故逐级尝试。
func (c *Client) MkdirAll(remoteDir string) error {
	parts := SplitRemotePath(remoteDir)
	current := ""
	for _, part := range parts {
		current = path.Join(current, part)
		resp, err := c.do("MKCOL", current+"/", nil, nil)
		if err != nil {
			return err
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		// 405 表示目录已存在，视为成功；其余非 2xx 视为错误。
		if resp.StatusCode >= 300 && resp.StatusCode != http.StatusMethodNotAllowed {
			return fmt.Errorf("创建目录 %s 失败: HTTP %s", current, resp.Status)
		}
	}
	return nil
}

// Upload 上传数据到远端路径。
func (c *Client) Upload(remotePath string, data []byte) error {
	return c.UploadContextProgress(context.Background(), remotePath, data, nil)
}

// UploadContextProgress 上传数据到远端路径，ctx 取消时中止请求；
// progress 回调 (已发送字节, 总字节)，可为 nil。连续 uploadStall 没有进展视为停滞并中止。
func (c *Client) UploadContextProgress(ctx context.Context, remotePath string, data []byte, progress func(done, total int64)) error {
	u, err := url.Parse(c.baseURL + strings.TrimLeft(remotePath, "/"))
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	var stalled atomic.Bool
	timer := time.AfterFunc(uploadStall, func() {
		stalled.Store(true)
		cancel()
	})
	defer timer.Stop()

	total := int64(len(data))
	body := &progressReader{
		r:     bytes.NewReader(data),
		total: total,
		fn:    progress,
		onRead: func() {
			timer.Reset(uploadStall)
		},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, u.String(), body)
	if err != nil {
		return err
	}
	req.ContentLength = total
	req.SetBasicAuth(c.username, c.password)
	req.Header.Set("Content-Type", "application/octet-stream")

	resp, err := c.http.Do(req)
	if err != nil {
		if stalled.Load() {
			return fmt.Errorf("上传停滞超过 %s，已中止（已发送 %d / %d 字节）", uploadStall, body.done, total)
		}
		return err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	if resp.StatusCode == http.StatusRequestEntityTooLarge {
		return fmt.Errorf("上传失败: 快照 %.1f MB 超过服务器允许的单次上传大小（HTTP 413），"+
			"请调大服务端的上传上限（如 nginx 的 client_max_body_size）或减少备份内容后重试",
			float64(total)/1024/1024)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("上传失败: HTTP %s", resp.Status)
	}
	return nil
}

// progressReader 在读取时推进计数并回调，用于上传进度与停滞看门狗。
type progressReader struct {
	r      io.Reader
	done   int64
	total  int64
	fn     func(done, total int64)
	onRead func()
}

func (p *progressReader) Read(b []byte) (int, error) {
	n, err := p.r.Read(b)
	if n > 0 {
		p.done += int64(n)
		if p.onRead != nil {
			p.onRead()
		}
		if p.fn != nil {
			p.fn(p.done, p.total)
		}
	}
	return n, err
}

// Delete 删除远端文件。404 视为幂等成功（目标本就不存在）。
func (c *Client) Delete(remotePath string) error {
	resp, err := c.do("DELETE", remotePath, nil, nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	if resp.StatusCode == http.StatusNotFound {
		return nil
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("删除失败: HTTP %s", resp.Status)
	}
	return nil
}

// Download 下载远端文件。
func (c *Client) Download(remotePath string) ([]byte, error) {
	return c.DownloadContext(context.Background(), remotePath)
}

// DownloadContext 下载远端文件，ctx 取消时立即中止请求。
func (c *Client) DownloadContext(ctx context.Context, remotePath string) ([]byte, error) {
	return c.DownloadContextProgress(ctx, remotePath, nil)
}

// DownloadContextProgress 与 DownloadContext 相同，并回调下载进度 (已收字节, 总字节)。
// 总字节未知时为 -1。连续 downloadStall 没有数据视为连接停滞并中止，
// 避免慢速网盘上静默挂死。
func (c *Client) DownloadContextProgress(ctx context.Context, remotePath string, progress func(done, total int64)) ([]byte, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	resp, err := c.doCtx(ctx, "GET", remotePath, nil, nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		_, _ = io.Copy(io.Discard, resp.Body)
		return nil, fmt.Errorf("下载失败: HTTP %s", resp.Status)
	}

	var stalled atomic.Bool
	timer := time.AfterFunc(downloadStall, func() {
		stalled.Store(true)
		cancel()
	})
	defer timer.Stop()

	total := resp.ContentLength
	buf := &bytes.Buffer{}
	if total > 0 {
		buf.Grow(int(min(total, 8<<20)))
	}
	chunk := make([]byte, 32*1024)
	var done int64
	for {
		n, readErr := resp.Body.Read(chunk)
		if n > 0 {
			buf.Write(chunk[:n])
			done += int64(n)
			timer.Reset(downloadStall)
			if progress != nil {
				progress(done, total)
			}
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			if stalled.Load() {
				return nil, fmt.Errorf("下载停滞超过 %s，已中止（已收 %d 字节）", downloadStall, done)
			}
			return nil, readErr
		}
	}
	return buf.Bytes(), nil
}

// RemoteFile 是远端目录下的一个文件。
type RemoteFile struct {
	Name         string
	Size         int64
	LastModified string
}

type propfindResponse struct {
	XMLName  xml.Name `xml:"response"`
	Href     string   `xml:"href"`
	Propstat struct {
		Prop struct {
			DisplayName      string `xml:"displayname"`
			GetContentLength string `xml:"getcontentlength"`
			GetLastModified  string `xml:"getlastmodified"`
			ResourceType     struct {
				Collection *struct{} `xml:"collection"` // 指针区分元素是否存在（struct{} 永远等于零值）
			} `xml:"resourcetype"`
		} `xml:"prop"`
	} `xml:"propstat"`
}

type multistatus struct {
	Responses []propfindResponse `xml:"response"`
}

// List 列出远端目录下的文件（不含子目录）。
func (c *Client) List(remoteDir string) ([]RemoteFile, error) {
	body := `<?xml version="1.0"?><D:propfind xmlns:D="DAV:"><D:prop><D:displayname/><D:getcontentlength/><D:getlastmodified/><D:resourcetype/></D:prop></D:propfind>`
	resp, err := c.do("PROPFIND", strings.TrimRight(remoteDir, "/")+"/", strings.NewReader(body), map[string]string{
		"Depth":        "1",
		"Content-Type": "application/xml; charset=utf-8",
	})
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		// 目标目录尚未创建（新换的网盘第一次使用），视为空列表而不是错误。
		_, _ = io.Copy(io.Discard, resp.Body)
		return nil, nil
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		_, _ = io.Copy(io.Discard, resp.Body)
		return nil, fmt.Errorf("列目录失败: HTTP %s", resp.Status)
	}
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	var ms multistatus
	if err := xml.Unmarshal(data, &ms); err != nil {
		return nil, err
	}

	var out []RemoteFile
	for _, r := range ms.Responses {
		// 跳过目录条目：部分服务器（如 Koofr）会把子目录本身也列进来，
		// 表现为 0 字节的"非法快照"。
		if r.Propstat.Prop.ResourceType.Collection != nil {
			continue
		}
		href, err := url.PathUnescape(r.Href)
		if err != nil {
			continue
		}
		if !strings.HasSuffix(href, "/") {
			// 相对地址：从 href 中取文件名。
			name := path.Base(strings.TrimRight(href, "/"))
			var size int64
			_, _ = fmt.Sscanf(r.Propstat.Prop.GetContentLength, "%d", &size)
			out = append(out, RemoteFile{
				Name:         name,
				Size:         size,
				LastModified: formatLocalTime(r.Propstat.Prop.GetLastModified),
			})
			continue
		}
	}
	return out, nil
}

func SplitRemotePath(p string) []string {
	p = strings.Trim(p, "/")
	if p == "" {
		return nil
	}
	return strings.Split(p, "/")
}

// formatLocalTime 把 WebDAV 返回的 RFC1123 GMT 时间（如 "Sat, 05 Dec 2026 08:53:14 GMT"）
// 转换为本地时区的 "2006-01-02 15:04:05"；解析失败时原样返回，避免吞掉列表。
func formatLocalTime(s string) string {
	if t, err := time.Parse(time.RFC1123, s); err == nil {
		return t.Local().Format("2006-01-02 15:04:05")
	}
	return s
}
