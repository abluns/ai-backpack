package backup

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
)

// hashBytes 计算字节数据的 SHA-256 十六进制表示。
func hashBytes(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// copyAndClose 复制后关闭源文件，保证每个文件句柄都被释放。
func copyAndClose(src io.ReadCloser, dst io.Writer) (int64, error) {
	defer src.Close()
	return io.Copy(dst, src)
}
