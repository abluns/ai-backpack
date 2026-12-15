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

// Link 是清单记录的一条链接（Windows 上多为目录 junction），恢复时按目标重建。
// 链接内容不进快照：目标本身已经在白名单里，重建链接即可恢复原状。
type Link struct {
	Path   string `json:"path"`   // 链接在快照内的位置，与 Entry.Path 同一映射规则
	Target string `json:"target"` // 目标相对主目录的路径（斜杠分隔），必须位于主目录之内
}

// Manifest 是快照元数据。
type Manifest struct {
	Version   int      `json:"version"`
	CreatedAt string   `json:"created_at"` // 本地时间（RFC3339）
	Home      string   `json:"home"`
	Hostname  string   `json:"hostname,omitempty"`  // 生成此快照的设备名（旧快照可能没有）
	Selection []string `json:"selection,omitempty"` // 打包时勾选的备份子项（part ID，全量时为空）
	Links     []Link   `json:"links,omitempty"`     // 恢复时需要重建的链接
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

// Fingerprint 把条目与链接压成一个指纹，用于判断两次备份的内容是否一致。
// 条目顺序可能因 extras 先写入而不同，先排序再算，保证可比。
func Fingerprint(entries []Entry, links []Link) string {
	pairs := make([]string, 0, len(entries)+len(links))
	for _, e := range entries {
		if e.Path == "manifest.json" {
			continue
		}
		pairs = append(pairs, e.Path+"\x00"+e.SHA256)
	}
	// 链接的变化同样会改变恢复结果，一并计入指纹。
	for _, l := range links {
		pairs = append(pairs, "link\x00"+l.Path+"\x00"+l.Target)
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

// InsideDir 报告 path 是否位于根目录 dir 之内。收集链接与恢复重建链接共用同一判据，
// 确保快照记录的目标与恢复时接受的目标范围一致。
func InsideDir(dir, path string) bool {
	rel, err := filepath.Rel(dir, path)
	if err != nil {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}

// snapBases 把快照路径首段映射为主目录下的目录（斜杠分隔）。
// 单文件条目（mcp.json 等）映射到同名的点文件。
var snapBases = map[string]string{
	"agents":          ".agents",
	"claude":          ".claude",
	"claude-desktop":  "AppData/Roaming/Claude",
	"claude.json":     ".claude.json",
	"cc-switch":       ".cc-switch",
	"codebuddy":       ".codebuddy",
	"codex":           ".codex",
	"copilot":         ".copilot",
	"dsh":             ".dsh",
	"gemini":          ".gemini",
	"antigravity":     ".gemini", // Antigravity 的配置都落在 ~/.gemini/ 下
	"git":             ".config/git",
	"gitconfig":       ".gitconfig",
	"grok":            ".grok",
	"hermes":          ".hermes",
	"magpie":          ".config/magpie",
	"mcp.json":        ".mcp.json",
	"npmrc":           ".npmrc",
	"omp":             ".omp/agent",
	"omp-profiles":    ".omp/profiles",
	"openclaw":        ".openclaw",
	"opencode":        ".config/opencode",
	"pi":              ".pi/agent",
	"qoder":           ".qoder-cn", // Qoder CLI CN 与项目级 .qoder 区分
	"ssh":             ".ssh",
	"vscode":          "AppData/Roaming/Code/User",
	"vscode-insiders": "AppData/Roaming/Code - Insiders/User",
	"workbuddy":       ".workbuddy",
	"zcode":           ".zcode",
}

// snapExactPaths 覆盖无法用「首段→目录」表达的个别条目（快照内路径 → 相对主目录的路径）。
// 目前只有 ~/.dsh/.credentials.yaml 因为落盘带前导点、而快照内不带。
var snapExactPaths = map[string]string{
	"dsh/credentials.yaml": ".dsh/.credentials.yaml",
}

// LocalPath 把快照内相对路径解析为本机绝对路径，拒绝越界路径。
// 它与 snapshotPath 的映射规则对称：claude -> .claude，opencode -> .config/opencode。
func LocalPath(home, snapPath string) (string, bool) {
	clean := filepath.Clean(filepath.FromSlash(snapPath))
	if clean == "." || filepath.IsAbs(clean) || strings.HasPrefix(clean, "..") {
		return "", false
	}
	slash := filepath.ToSlash(clean)
	if rel, ok := snapExactPaths[slash]; ok {
		return filepath.Join(home, filepath.FromSlash(rel)), true
	}
	parts := strings.Split(slash, "/")
	base, ok := snapBases[parts[0]]
	if !ok {
		// 未知前缀一律拒绝：快照可能来自明文 WebDAV，不能被当成任意路径写进主目录。
		return "", false
	}
	return filepath.Join(home, filepath.FromSlash(base), filepath.Join(parts[1:]...)), true
}
