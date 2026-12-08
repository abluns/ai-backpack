package backup

import (
	"archive/zip"
	"bytes"
	"compress/flate"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/abluns/ai-backpack/internal/config"
	"github.com/abluns/ai-backpack/internal/crypto"
)

// 快照命名集中在这里：前缀与时间戳格式决定文件名，本地清理、云端列表、
// 恢复列表都靠前缀识别自己的快照，改一处即可全链路生效。
const (
	// SnapshotPrefix 是快照文件名前缀，与数据目录名（config.AppName）同源。
	SnapshotPrefix = config.AppName + "-"
	// StampLayout 是生成文件名/目录名用的紧凑时间戳格式，字典序即时间序。
	StampLayout = "20060102-150405"
)

// Snapshot 是打包结果。
type Snapshot struct {
	Data     []byte
	Filename string
	Files    int
	Size     int64
	// Fingerprint 是全部条目的内容指纹，用于判断"和上次相比有没有变化"。
	Fingerprint string
	// Warnings 是备份时值得告知用户、但不影响成功的信息（如目标在主目录外的链接）。
	Warnings []string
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

// BuildSelected 同 Build，但按 selection（part ID -> 是否纳入）过滤备份子项。
func BuildSelected(home, key string, selection map[string]bool, extras []ExtraFile) (*Snapshot, error) {
	collected, err := CollectSelected(home, selection)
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
		Selection: selectionParts(selection),
		Links:     collected.Links,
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
		Filename:    fmt.Sprintf("%s%s%s", SnapshotPrefix, time.Now().Format(StampLayout), ext),
		Files:       len(files) + len(extras),
		Size:        total,
		Fingerprint: Fingerprint(manifest.Entries, manifest.Links),
		Warnings:    linkWarnings(collected.IgnoredLinks),
	}, nil
}

// linkWarnings 汇总未能记录的链接：目标在主目录之外，换机后无法自动重建。
func linkWarnings(paths []string) []string {
	if len(paths) == 0 {
		return nil
	}
	sort.Strings(paths)
	return []string{fmt.Sprintf("%d 个链接的目标不在主目录内，未记录（换机后需手动重建）：%s",
		len(paths), strings.Join(paths, "、"))}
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
func SaveLocal(snap *Snapshot) (string, error) {
	dir, err := localSnapshotsDir()
	if err != nil {
		return "", err
	}
	path := filepath.Join(dir, snap.Filename)
	if err := os.WriteFile(path, snap.Data, 0o600); err != nil {
		return "", err
	}
	return path, nil
}
