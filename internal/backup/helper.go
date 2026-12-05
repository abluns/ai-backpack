package backup

import (
	"crypto/sha256"
	"encoding/hex"
	"io"

	"github.com/abluns/ai-config-backup/internal/config"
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

// localSnapshotsDir 复用工具统一的本地快照目录。
func localSnapshotsDir() (string, error) {
	return config.SnapshotsDir()
}
