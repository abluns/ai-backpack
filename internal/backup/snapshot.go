package backup

import (
	"archive/zip"
	"bytes"
	"compress/flate"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/abluns/ai-backpack/internal/config"
	"github.com/abluns/ai-backpack/internal/crypto"
	"github.com/abluns/ai-backpack/internal/toolmode"
)

// Snapshot 是打包结果。
type Snapshot struct {
	Data     []byte
	Filename string
	Files    int
	Size     int64
	// Fingerprint 是全部条目的内容指纹，用于判断"和上次相比有没有变化"。
	Fingerprint string
}

// ExtraFile 是不在用户主目录、但需要放进快照的文件。
type ExtraFile struct {
	Snap string
	Data []byte
}

// Build 从 home 目录收集白名单文件，生成清单并打包成 zip。
// key 为空时不加密；非空时整体加密，文件名带 .enc 后缀。
// 等价于 BuildSelected(home, key, nil, extras)。
func Build(home, key string, extras []ExtraFile) (*Snapshot, error) {
	return BuildSelected(home, key, nil, extras)
}

// BuildWithMode 按技能管理模式全量构建快照。
func BuildWithMode(home, key string, extras []ExtraFile, mode toolmode.Mode) (*Snapshot, error) {
	return BuildSelectedWithMode(home, key, nil, extras, mode)
}

// BuildSelected 同 Build，但按 selection（part ID -> 是否纳入）过滤备份子项。
func BuildSelected(home, key string, selection map[string]bool, extras []ExtraFile) (*Snapshot, error) {
	return BuildSelectedWithMode(home, key, selection, extras, toolmode.ModeNone)
}

// BuildSelectedWithMode 按技能管理模式与子项选择构建快照。
func BuildSelectedWithMode(home, key string, selection map[string]bool, extras []ExtraFile, mode toolmode.Mode) (*Snapshot, error) {
	mode = toolmode.Normalize(mode)
	collected, err := CollectSelectedWithMode(home, selection, mode)
	if err != nil {
		return nil, err
	}
	files := collected.Files

	hostname, _ := os.Hostname()
	manifest := &Manifest{
		Version:   ManifestVersion,
		CreatedAt: time.Now().Format(time.RFC3339),
		Home:      "%USERPROFILE%",
		Hostname:  hostname,
		Selection: selectionParts(selection, mode),
		Entries:   make([]Entry, 0, len(files)),
	}

	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	// Go 1.27 移除了 NewWriterLevel，用 RegisterCompressor 覆盖默认 Deflate 为最高压缩级别。
	zw.RegisterCompressor(zip.Deflate, func(w io.Writer) (io.WriteCloser, error) {
		return flate.NewWriter(w, flate.BestCompression)
	})
	var total int64

	// 先写入额外文件（如 ccs 配置表导出）。
	for _, x := range extras {
		w, err := zw.Create(x.Snap)
		if err != nil {
			return nil, err
		}
		if _, err := w.Write(x.Data); err != nil {
			return nil, err
		}
		manifest.Entries = append(manifest.Entries, Entry{
			Path:   x.Snap,
			Size:   int64(len(x.Data)),
			SHA256: hashBytes(x.Data),
		})
	}

	for _, f := range files {
		// 部分文件（如 ~/.claude.json）需要先裁剪再入包：哈希和大小都按裁剪后的内容算，
		// 与恢复时的校验一致。
		if transform := transformFor(f.Snap); transform != nil {
			raw, err := os.ReadFile(f.Abs)
			if err != nil {
				return nil, err
			}
			data, err := transform(raw)
			if err != nil {
				return nil, fmt.Errorf("处理 %s: %w", f.Abs, err)
			}
			manifest.Entries = append(manifest.Entries, Entry{
				Path:   f.Snap,
				Size:   int64(len(data)),
				SHA256: hashBytes(data),
			})
			w, err := zw.Create(f.Snap)
			if err != nil {
				return nil, err
			}
			if _, err := w.Write(data); err != nil {
				return nil, err
			}
			total += int64(len(data))
			continue
		}

		hash, size, err := FileHash(f.Abs)
		if err != nil {
			return nil, fmt.Errorf("计算校验值 %s: %w", f.Abs, err)
		}
		manifest.Entries = append(manifest.Entries, Entry{
			Path:   f.Snap,
			Size:   size,
			SHA256: hash,
		})

		src, err := os.Open(f.Abs)
		if err != nil {
			return nil, err
		}
		dst, err := zw.Create(f.Snap)
		if err != nil {
			src.Close()
			return nil, err
		}
		n, err := copyAndClose(src, dst)
		if err != nil {
			return nil, err
		}
		total += n
	}

	mf, err := zw.Create("manifest.json")
	if err != nil {
		return nil, err
	}
	mdata, err := EncodeManifest(manifest)
	if err != nil {
		return nil, err
	}
	if _, err := mf.Write(mdata); err != nil {
		return nil, err
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}

	data := buf.Bytes()
	ext := ".zip"
	if key != "" {
		data, err = crypto.Encrypt(data, key)
		if err != nil {
			return nil, err
		}
		ext = ".zip.enc"
	}

	return &Snapshot{
		Data:        data,
		Filename:    fmt.Sprintf("%s%s%s", config.SnapshotPrefix, time.Now().Format(config.StampLayout), ext),
		Files:       len(files) + len(extras),
		Size:        total,
		Fingerprint: Fingerprint(manifest.Entries),
	}, nil
}

// transformFor 返回某快照路径在写入前需要做的内容过滤；nil 表示原样写入。
func transformFor(snapPath string) func([]byte) ([]byte, error) {
	if snapPath == "claude.json" {
		return sanitizeClaudeJSON
	}
	return nil
}

// WriteFileAtomic 先写临时文件再改名，避免写一半损坏原文件；目录不存在时自动创建。
func WriteFileAtomic(path string, data []byte, perm os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, perm); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// SaveBytes 把快照字节原子写入指定路径，
// 供恢复时把云端快照缓存到本地，本地与云端各留一份。
func SaveBytes(path string, data []byte) error {
	return WriteFileAtomic(path, data, 0o600)
}

// SaveLocal 把快照写入本地快照目录，返回完整路径。
// dir 为空时使用默认目录，非空时写入指定目录。
func SaveLocal(dir string, snap *Snapshot) (string, error) {
	resolved, err := config.SnapshotsDirFor(dir)
	if err != nil {
		return "", err
	}
	path := filepath.Join(resolved, snap.Filename)
	if err := os.WriteFile(path, snap.Data, 0o600); err != nil {
		return "", err
	}
	return path, nil
}
