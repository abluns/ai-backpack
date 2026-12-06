package tests

import (
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/abluns/ai-config-backup/internal/webdav"
)

// TestSkipTLSVerify 验证自签名证书场景下：默认严格校验失败，显式跳过校验后成功。
func TestSkipTLSVerify(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "PROPFIND" {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("Content-Type", "application/xml")
		w.WriteHeader(http.StatusMultiStatus)
		_, _ = io.WriteString(w, `<?xml version="1.0"?><D:multistatus xmlns:D="DAV:"></D:multistatus>`)
	}))
	defer srv.Close()

	if err := webdav.New(srv.URL, "u", "p").TestConnection(); err == nil {
		t.Fatal("自签名证书下默认应校验失败")
	}
	client := webdav.New(srv.URL, "u", "p")
	client.SkipTLSVerify()
	if err := client.TestConnection(); err != nil {
		t.Fatalf("SkipTLSVerify 后应连接成功: %v", err)
	}
}
