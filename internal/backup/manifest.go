// Package backup 负责收集白名单文件、生成清单并打包成快照。
package backup

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// ManifestVersion 是快照清单格式版本。
const ManifestVersion = 1

// Entry 是清单中的一个文件条目，路径相对快照根目录。
type Entry struct {
	Path   string `json:"path"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

// Manifest 是快照元数据。
type Manifest struct {
	Version   int      `json:"version"`
	CreatedAt string   `json:"created_at"` // 本地时间（RFC3339）
	Home      string   `json:"home"`
	Hostname  string   `json:"hostname,omitempty"`  // 生成此快照的设备名（旧快照可能没有）
	Selection []string `json:"selection,omitempty"` // 打包时勾选的备份子项（part ID，全量时为空）
	Entries   []Entry  `json:"entries"`
}

// FileHash 计算文件的 SHA-256 与大小。
func FileHash(path string) (string, int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()

	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return "", 0, err
	}
	return hex.EncodeToString(h.Sum(nil)), n, nil
}

// EncodeManifest 序列化清单为 JSON。
func EncodeManifest(m *Manifest) ([]byte, error) {
	return json.MarshalIndent(m, "", "  ")
}

// DecodeManifest 反序列化清单。
func DecodeManifest(data []byte) (*Manifest, error) {
	m := &Manifest{}
	if err := json.Unmarshal(data, m); err != nil {
		return nil, err
	}
	if m.Version != ManifestVersion {
		return nil, fmt.Errorf("不支持的清单版本 %d", m.Version)
	}
	return m, nil
}

// Fingerprint 把条目列表（路径 + 校验值）压成一个指纹，用于判断两次备份的内容是否一致。
// 条目顺序可能因 extras 先写入而不同，先排序再算，保证可比。
func Fingerprint(entries []Entry) string {
	pairs := make([]string, 0, len(entries))
	for _, e := range entries {
		if e.Path == "manifest.json" {
			continue
		}
		pairs = append(pairs, e.Path+"\x00"+e.SHA256)
	}
	sort.Strings(pairs)
	h := sha256.New()
	for _, p := range pairs {
		h.Write([]byte(p))
		h.Write([]byte("\n"))
	}
	return hex.EncodeToString(h.Sum(nil))
}

// snapshotPath 把本机绝对路径转换为快照内相对路径。
// 例如 %USERPROFILE%\.claude\CLAUDE.md -> claude/CLAUDE.md。
func snapshotPath(home, abs string) (string, error) {
	rel, err := filepath.Rel(home, abs)
	if err != nil {
		return "", err
	}
	// 把前导点目录名去掉点号：.claude -> claude, .config/opencode -> opencode。
	parts := splitPath(rel)
	if len(parts) == 0 {
		return "", fmt.Errorf("空路径: %s", abs)
	}
	if parts[0] == ".config" {
		if len(parts) < 2 {
			return "", fmt.Errorf("非法 .config 路径: %s", abs)
		}
		parts = parts[1:]
	}
	if len(parts[0]) > 0 && parts[0][0] == '.' {
		parts[0] = parts[0][1:]
	}
	return joinPath(parts), nil
}

func splitPath(p string) []string {
	return strings.Split(filepath.ToSlash(p), "/")
}

func joinPath(parts []string) string {
	return strings.Join(parts, "/")
}

// LocalPath 把快照内相对路径解析为本机绝对路径，拒绝越界路径。
// 它与 snapshotPath 的映射规则对称：claude -> .claude，opencode -> .config/opencode。
func LocalPath(home, snapPath string) (string, bool) {
	clean := filepath.Clean(filepath.FromSlash(snapPath))
	if clean == "." || filepath.IsAbs(clean) || strings.HasPrefix(clean, "..") {
		return "", false
	}
	parts := strings.Split(clean, string(filepath.Separator))
	if len(parts) == 0 {
		return "", false
	}
	switch parts[0] {
	case "agents", "claude", "codex", "hermes", "workbuddy", "copilot", "codebuddy", "zcode", "cc-switch",
		"cursor", "gemini", "qwen":
		parts[0] = "." + parts[0]
	case "kiro":
		if len(parts) == 2 && parts[1] == "mcp.json" {
			return filepath.Join(home, ".kiro", "settings", "mcp.json"), true
		}
		parts[0] = ".kiro"
	case "pi":
		return filepath.Join(home, ".pi", "agent", filepath.Join(parts[1:]...)), true
	case "omp":
		return filepath.Join(home, ".omp", "agent", filepath.Join(parts[1:]...)), true
	case "omp-profiles":
		return filepath.Join(home, ".omp", "profiles", filepath.Join(parts[1:]...)), true
	case "dsh":
		if len(parts) == 2 && parts[1] == "credentials.yaml" {
			return filepath.Join(home, ".dsh", ".credentials.yaml"), true
		}
		parts[0] = ".dsh"
	case "windsurf-legacy":
		parts[0] = ".windsurf"
	case "windsurf":
		return filepath.Join(home, ".codeium", filepath.Join(parts...)), true
	case "opencode", "git":
		return filepath.Join(home, ".config", filepath.Join(parts...)), true
	case "zed":
		// 已不再备份 Zed，保留映射只为让含 zed/ 的旧快照仍还原到原位置。
		return filepath.Join(home, ".config", filepath.Join(parts...)), true
	case "vscode":
		return filepath.Join(home, "AppData", "Roaming", "Code", "User", filepath.Join(parts[1:]...)), true
	case "vscode-insiders":
		return filepath.Join(home, "AppData", "Roaming", "Code - Insiders", "User", filepath.Join(parts[1:]...)), true
	case "claude-desktop":
		return filepath.Join(home, "AppData", "Roaming", "Claude", filepath.Join(parts[1:]...)), true
	case "mcp.json", "claude.json", "gitconfig", "npmrc":
		parts[0] = "." + parts[0]
	default:
		// 未知前缀一律拒绝：快照可能来自明文 WebDAV，不能被当成任意路径写进主目录。
		return "", false
	}
	return filepath.Join(home, filepath.Join(parts...)), true
}
