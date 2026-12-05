package tests

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/abluns/ai-config-backup/internal/webdav"
)

// 新换的网盘上目标目录还不存在时，PROPFIND 返回 404 应视为空列表而非错误。
func TestListMissingDirIsEmpty(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	c := webdav.New(srv.URL, "u", "p")
	files, err := c.List("ai-config-backup")
	if err != nil {
		t.Fatalf("目录不存在时应返回空列表，实际错误: %v", err)
	}
	if len(files) != 0 {
		t.Fatalf("期望空列表，实际 %d 项", len(files))
	}
}
