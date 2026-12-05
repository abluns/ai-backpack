package tests

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path"
	"testing"
	"time"

	"github.com/abluns/ai-config-backup/internal/webdav"
)

func TestClientOperations(t *testing.T) {
	uploads := make(map[string][]byte)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, pass, ok := r.BasicAuth()
		if !ok || user != "abluns" || pass != "secret" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.Method {
		case "PROPFIND":
			w.Header().Set("Content-Type", "application/xml")
			w.WriteHeader(http.StatusMultiStatus)
			_, _ = io.WriteString(w, `<?xml version="1.0"?><D:multistatus xmlns:D="DAV:"><D:response><D:href>/dav/ai-backup/</D:href><D:propstat><D:prop><D:resourcetype><D:collection/></D:resourcetype></D:prop><D:status>HTTP/1.1 200 OK</D:status></D:propstat></D:response><D:response><D:href>/dav/ai-backup/ai-config-backup</D:href><D:propstat><D:prop><D:resourcetype><D:collection/></D:resourcetype><D:getcontentlength>0</D:getcontentlength></D:prop><D:status>HTTP/1.1 200 OK</D:status></D:propstat></D:response><D:response><D:href>/dav/ai-backup/ai-config-20260101-120000.zip</D:href><D:propstat><D:prop><D:getcontentlength>1234</D:getcontentlength><D:getlastmodified>Mon, 01 Jan 2026 12:00:00 GMT</D:getlastmodified></D:prop><D:status>HTTP/1.1 200 OK</D:status></D:propstat></D:response></D:multistatus>`)
		case "MKCOL":
			w.WriteHeader(http.StatusCreated)
		case "PUT":
			body, _ := io.ReadAll(r.Body)
			uploads[r.URL.Path] = body
			w.WriteHeader(http.StatusCreated)
		case "GET":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("file-content"))
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	}))
	defer srv.Close()

	c := webdav.New(srv.URL+"/dav/", "abluns", "secret")
	if err := c.TestConnection(); err != nil {
		t.Fatalf("TestConnection: %v", err)
	}
	if err := c.MkdirAll("ai-backup/sub"); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	if err := c.Upload("ai-backup/snap.zip", []byte("zip-bytes")); err != nil {
		t.Fatalf("Upload: %v", err)
	}
	if got := string(uploads["/dav/ai-backup/snap.zip"]); got != "zip-bytes" {
		t.Fatalf("上传内容 = %q", got)
	}
	data, err := c.Download("ai-backup/snap.zip")
	if err != nil {
		t.Fatalf("Download: %v", err)
	}
	if string(data) != "file-content" {
		t.Fatalf("下载内容 = %q", string(data))
	}
	files, err := c.List("ai-backup")
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(files) != 1 || files[0].Name != "ai-config-20260101-120000.zip" || files[0].Size != 1234 {
		t.Fatalf("列表结果不符: %+v", files)
	}
	// LastModified 必须已转为本地 "2006-01-02 15:04:05" 格式（不再是英文 GMT 串）。
	if lt, err := time.Parse("2006-01-02 15:04:05", files[0].LastModified); err != nil {
		t.Fatalf("LastModified 格式应为 2006-01-02 15:04:05, got %q: %v", files[0].LastModified, err)
	} else if lt.Year() != 2026 {
		t.Fatalf("LastModified 年份不符: %v", lt)
	}
}

func TestClientDelete(t *testing.T) {
	deleted := make(map[string]bool)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "DELETE" {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		name := path.Base(r.URL.Path)
		if name == "not-found.zip" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if name == "forbidden.zip" {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		deleted[name] = true
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()

	c := webdav.New(srv.URL+"/dav/", "abluns", "secret")
	if err := c.Delete("ai-backup/snap.zip"); err != nil {
		t.Fatalf("Delete 已存在文件: %v", err)
	}
	if !deleted["snap.zip"] {
		t.Fatal("服务端未收到 DELETE")
	}
	if err := c.Delete("ai-backup/not-found.zip"); err != nil {
		t.Fatalf("Delete 不存在文件应幂等成功: %v", err)
	}
	if err := c.Delete("ai-backup/forbidden.zip"); err == nil {
		t.Fatal("Delete 被拒绝应返回错误")
	}
}

func TestClientBadCredentials(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer srv.Close()

	c := webdav.New(srv.URL, "bad", "bad")
	if err := c.TestConnection(); err == nil {
		t.Fatal("期望认证失败错误")
	}
}

func TestSplitRemotePath(t *testing.T) {
	if got := fmt.Sprint(webdav.SplitRemotePath("/a/b/c/")); got != "[a b c]" {
		t.Fatalf("splitRemotePath = %s", got)
	}
	if got := webdav.SplitRemotePath(""); got != nil {
		t.Fatalf("空路径应为 nil, 得到 %v", got)
	}
}
