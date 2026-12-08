package restore

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/abluns/ai-backpack/internal/backup"
)

// skillsBackupPrefix 是覆盖前备份目录的前缀，与 skills 平级，不会被备份工具收集。
const skillsBackupPrefix = "skills-backup-"

// BackupSkillsDir 把 .agents/skills/ 整体复制到带时间戳的平级目录。
// 返回备份目录路径。目录不存在时不产生备份，返回空字符串。
// ctx 取消后停止复制，返回 context.Canceled。
func BackupSkillsDir(ctx context.Context, home string) (string, error) {
	src := filepath.Join(home, ".agents", "skills")
	info, err := os.Stat(src)
	if err != nil {
		if os.IsNotExist(err) {
			return "", nil
		}
		return "", err
	}
	if !info.IsDir() {
		return "", nil
	}

	parent := filepath.Dir(src)
	dst := filepath.Join(parent, skillsBackupPrefix+time.Now().Format(backup.StampLayout))
	for i := 2; ; i++ {
		if _, err := os.Stat(dst); os.IsNotExist(err) {
			break
		}
		dst = filepath.Join(parent, skillsBackupPrefix+time.Now().Format(backup.StampLayout)+fmt.Sprintf("-%d", i))
	}

	if err := copyTree(ctx, src, dst); err != nil {
		// 取消或失败时清掉刚创建的不完整副本，避免留下半个备份目录。
		_ = os.RemoveAll(dst)
		return "", err
	}
	return dst, nil
}

// copyTree 递归复制目录，跳过符号链接，保留文件内容；每个条目开始前检查是否取消。
func copyTree(ctx context.Context, src, dst string) error {
	return filepath.WalkDir(src, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)

		if !d.IsDir() && d.Type()&fs.ModeType != 0 {
			// 链接、Windows 目录 junction 等非常规条目一律不复制。
			return nil
		}
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		return os.WriteFile(target, data, 0o644)
	})
}

// isSkillPath 判断快照路径是否属于 skills。
func isSkillPath(p string) bool {
	return strings.HasPrefix(p, "agents/skills/")
}
