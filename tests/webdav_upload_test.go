package tests

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/abluns/ai-config-backup/internal/webdav"
)

// 上传应回报进度：最后一次回调的 done 等于总字节数，total 为数据长度。
func TestUploadProgress(t *testing.T) {
	var received []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		received = body
		if r.ContentLength != int64(len(body)) {
			t.Errorf("ContentLength = %d, 实际体长 %d", r.ContentLength, len(body))
		}
		w.WriteHeader(http.StatusCreated)
	}))
	defer srv.Close()

	payload := bytes.Repeat([]byte("x"), 100_000)
	var lastDone, lastTotal int64
	calls := 0
	c := webdav.New(srv.URL, "u", "p")
	err := c.UploadContextProgress(context.Background(), "dir/a.zip", payload,
		func(done, total int64) {
			calls++
			lastDone, lastTotal = done, total
		})
	if err != nil {
		t.Fatalf("UploadContextProgress: %v", err)
	}
	if calls == 0 {
		t.Fatal("应至少回调一次进度")
	}
	if lastTotal != int64(len(payload)) || lastDone != int64(len(payload)) {
		t.Fatalf("进度 = %d/%d, 期望 %d/%d", lastDone, lastTotal, len(payload), len(payload))
	}
	if !bytes.Equal(received, payload) {
		t.Fatalf("服务端收到的数据与原数据不一致：%d vs %d", len(received), len(payload))
	}
}
