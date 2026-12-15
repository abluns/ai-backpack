// Package restore 负责把快照按文件级合并规则写回本机。
package restore

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/abluns/ai-backpack/internal/backup"
	"github.com/abluns/ai-backpack/internal/ccswitch"
	"github.com/abluns/ai-backpack/internal/crypto"
	"github.com/abluns/ai-backpack/internal/toolmode"
)

// ErrCancelled 表示恢复被用户取消。返回的 Result 仍包含取消前已完成的计数。
var ErrCancelled = errors.New("恢复已取消")

// ccswitchTablesEntry 是快照里 CC Switch 配置表的导出文件。
// 它由 ccswitch.Import 写回数据库，不能再当普通文件落到 ~/.cc-switch/ 下。
const ccswitchTablesEntry = "cc-switch/config-tables.json"

// Result 是恢复结果摘要。
type Result struct {
	Written      int
	Overwritten  int
	Skipped      int
	Failed       int
	MergedFiles  int // 做了键级合并的文件数（MCP 等）
	MergedItems  int // 合并进已有文件的条目数（MCP 服务器个数）
	Errors       []string
	SkillsBackup string
	RestoreHint  string // 恢复完成后的操作提示（按当前技能管理模式）
}

// OpenSnapshot 读取快照字节：自动识别加密并解密，返回 zip 内容。
func OpenSnapshot(data []byte, key string) ([]byte, error) {
	if crypto.IsEncrypted(data) {
		if key == "" {
			return nil, fmt.Errorf("快照已加密，请输入加密密钥")
		}
		plain, err := crypto.Decrypt(data, key)
		if err != nil {
			return nil, err
		}
		return plain, nil
	}
	return data, nil
}

// Restore 把 zip 内容按清单写回 home 目录，默认按通用模式恢复。
// onProgress 在每处理完一个条目后回调 (done, total)，可为 nil。
// ctx 取消后在下一个条目开始前停止，已写入的文件不回滚，返回 ErrCancelled 与部分结果。
func Restore(ctx context.Context, zipData []byte, home string, onProgress func(done, total int)) (*Result, error) {
	return RestoreWithMode(ctx, zipData, home, toolmode.ModeNone, onProgress)
}

// RestoreWithMode 按技能管理模式把快照写回 home 目录。
// 不再重建目录链接；Magpie 模式跳过旧快照中的 agents/skills 与 cc-switch 技能及配置表。
func RestoreWithMode(ctx context.Context, zipData []byte, home string, mode toolmode.Mode,
	onProgress func(done, total int)) (*Result, error) {
	mode = toolmode.Normalize(mode)
	if mode == toolmode.ModeConflict {
		return nil, toolmode.ErrConflict
	}
	reader, err := zip.NewReader(bytes.NewReader(zipData), int64(len(zipData)))
	if err != nil {
		return nil, err
	}

	manifestData, err := readEntry(reader, "manifest.json")
	if err != nil {
		return nil, err
	}
	manifest, err := backup.DecodeManifest(manifestData)
	if err != nil {
		return nil, err
	}

	result := &Result{RestoreHint: mode.RestoreHint()}
	if ctx.Err() != nil {
		return result, ErrCancelled
	}

	// 过滤待恢复条目：不含 manifest.json 本身；配置表导出文件由 ccswitch.Import 写回。
	// 旧快照 manifest 里的 links 字段会被忽略，任何目录链接都不再重建。
	entries := make([]backup.Entry, 0, len(manifest.Entries))
	for _, e := range manifest.Entries {
		if e.Path == "manifest.json" {
			continue
		}
		if e.Path == ccswitchTablesEntry {
			if !mode.UsesCCSwitch() {
				result.Skipped++
			}
			continue
		}
		if mode.SkipsRestorePath(e.Path) {
			result.Skipped++
			continue
		}
		entries = append(entries, e)
	}

	// 安全网：快照含 skills 且本机已有 skills 目录时，覆盖前先整体备份原目录。
	// 备份失败则中止整个恢复，绝不覆盖本机数据。Magpie 模式不恢复 agents/skills，
	// 过滤后自然没有技能条目，不会触发备份或覆盖。
	skillsDir := filepath.Join(home, ".agents", "skills")
	_, statErr := os.Stat(skillsDir)
	if statErr == nil {
		hasSkills := false
		for _, e := range entries {
			if isSkillPath(e.Path) {
				hasSkills = true
				break
			}
		}
		if hasSkills {
			backupPath, err := BackupSkillsDir(ctx, home)
			if err != nil {
				if ctx.Err() != nil {
					return result, ErrCancelled
				}
				return nil, fmt.Errorf("备份现有 skills 失败，已中止恢复: %w", err)
			}
			result.SkillsBackup = backupPath
		}
	}

	for i, entry := range entries {
		if ctx.Err() != nil {
			return result, ErrCancelled
		}
		if err := applyEntry(reader, entry, home, result); err != nil {
			result.Failed++
			result.Errors = append(result.Errors, fmt.Sprintf("%s: %v", entry.Path, err))
		}
		if onProgress != nil {
			onProgress(i+1, len(entries))
		}
	}

	if ctx.Err() != nil {
		return result, ErrCancelled
	}

	// CC Switch 配置表写回；不处理 CC Switch 数据的模式（Magpie）跳过。
	if mode.UsesCCSwitch() {
		if data, err := readEntry(reader, ccswitchTablesEntry); err == nil {
			dbPath := filepath.Join(home, ".cc-switch", "cc-switch.db")
			if err := ccswitch.Import(dbPath, data); err != nil {
				result.Failed++
				result.Errors = append(result.Errors, fmt.Sprintf("cc-switch.db: %v", err))
			}
		}
	}

	return result, nil
}

func applyEntry(reader *zip.Reader, entry backup.Entry, home string, result *Result) error {
	data, err := readEntry(reader, entry.Path)
	if err != nil {
		return err
	}

	// 校验内容完整性。
	sum := sha256sum(data)
	if !strings.EqualFold(sum, entry.SHA256) {
		return fmt.Errorf("校验值不符")
	}

	target, ok := backup.LocalPath(home, entry.Path)
	if !ok {
		return fmt.Errorf("路径越界")
	}

	// skills 例外：内容不同则覆盖。
	isSkill := strings.HasPrefix(entry.Path, "agents/skills/")
	if existing, err := os.ReadFile(target); err == nil {
		existingHash := sha256sum(existing)
		if strings.EqualFold(existingHash, entry.SHA256) {
			result.Skipped++
			return nil
		}
		if !isSkill {
			// 同名不同内容：MCP 这类多工具共用的配置文件做键级合并（只增不改），
			// 其余保持"本机优先"，一律不动。
			if rule, ok := mergeRules[entry.Path]; ok {
				added, mergeErr := mergeFile(target, existing, data, rule)
				if mergeErr != nil {
					return mergeErr
				}
				if added > 0 {
					result.MergedFiles++
					result.MergedItems += added
				} else {
					result.Skipped++
				}
				return nil
			}
			result.Skipped++
			return nil
		}
		// 覆盖前写临时文件再重命名，避免半写入。
		tmp := target + ".ai-backup-tmp"
		if err := os.WriteFile(tmp, data, 0o644); err != nil {
			return err
		}
		if err := os.Rename(tmp, target); err != nil {
			_ = os.Remove(tmp)
			return err
		}
		result.Overwritten++
		return nil
	} else if !os.IsNotExist(err) {
		return err
	}

	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(target, data, 0o644); err != nil {
		return err
	}
	result.Written++
	return nil
}

func readEntry(reader *zip.Reader, name string) ([]byte, error) {
	for _, f := range reader.File {
		if f.Name != name {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			return nil, err
		}
		defer rc.Close()
		buf := new(bytes.Buffer)
		if _, err := buf.ReadFrom(rc); err != nil {
			return nil, err
		}
		return buf.Bytes(), nil
	}
	return nil, fmt.Errorf("快照中缺少 %s", name)
}

func sha256sum(data []byte) string {
	h := sha256.Sum256(data)
	return hex.EncodeToString(h[:])
}
