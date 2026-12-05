// Package webdav 用标准库 net/http 实现最小 WebDAV 客户端：PROPFIND / MKCOL / PUT / GET / DELETE。
package webdav

import (
	"bytes"
	"context"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"strings"
	"time"
)

// Client 是一个 WebDAV 客户端。
type Client struct {
	baseURL  string
	username string
	password string
	http     *http.Client
}

// New 创建客户端。baseURL 为完整 WebDAV 地址，如 https://dav.example.com/dav/。
func New(baseURL, username, password string) *Client {
	return &Client{
		baseURL:  strings.TrimRight(baseURL, "/") + "/",
		username: username,
		password: password,
		http:     &http.Client{Timeout: 5 * time.Minute},
	}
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
	resp, err := c.do("PUT", remotePath, bytes.NewReader(data), map[string]string{
		"Content-Type": "application/octet-stream",
	})
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("上传失败: HTTP %s", resp.Status)
	}
	return nil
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
	resp, err := c.doCtx(ctx, "GET", remotePath, nil, nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		_, _ = io.Copy(io.Discard, resp.Body)
		return nil, fmt.Errorf("下载失败: HTTP %s", resp.Status)
	}
	return io.ReadAll(resp.Body)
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
