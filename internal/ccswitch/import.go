package ccswitch

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	_ "modernc.org/sqlite"
)

// Import 把导出的 JSON 写回 dbPath。目标库不存在时创建。
// 逐表 INSERT OR REPLACE，不删除库里已有的其他数据，不碰日志表。
func Import(dbPath string, data []byte) error {
	export := &ExportData{}
	if err := json.Unmarshal(data, export); err != nil {
		return err
	}
	if export.Version != ExportVersion {
		return fmt.Errorf("不支持的导出版本 %d", export.Version)
	}

	if err := os.MkdirAll(filepath.Dir(dbPath), 0o700); err != nil {
		return err
	}
	db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(dbPath))
	if err != nil {
		return err
	}
	defer db.Close()

	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	for i := range export.Tables {
		table := &export.Tables[i]
		if !isConfigTable(table.Name) {
			continue
		}
		if err := writeTable(tx, table); err != nil {
			return fmt.Errorf("写回表 %s: %w", table.Name, err)
		}
	}
	return tx.Commit()
}

func isConfigTable(name string) bool {
	for _, t := range configTables {
		if t == name {
			return true
		}
	}
	return false
}

func writeTable(tx *sql.Tx, table *TableData) error {
	if len(table.Columns) == 0 || len(table.Rows) == 0 {
		return nil
	}
	var exists int
	err := tx.QueryRow("SELECT count(*) FROM sqlite_master WHERE type='table' AND name=?", table.Name).Scan(&exists)
	if err != nil {
		return err
	}
	if exists == 0 {
		if table.CreateSQL == "" {
			return fmt.Errorf("表 %s 不存在且无建表语句", table.Name)
		}
		if _, err := tx.Exec(table.CreateSQL); err != nil {
			return err
		}
	}

	cols := joinColumns(table.Columns)
	placeholders := make([]string, len(table.Columns))
	for i := range placeholders {
		placeholders[i] = "?"
	}
	stmt := fmt.Sprintf("INSERT OR REPLACE INTO %s (%s) VALUES (%s)",
		quoteIdent(table.Name), cols, strings.Join(placeholders, ", "))
	if stableKeyTables[table.Name] {
		// 稳定主键的表：目标机已有该行时保留本机值，只补缺失。
		stmt = fmt.Sprintf("INSERT OR IGNORE INTO %s (%s) VALUES (%s)",
			quoteIdent(table.Name), cols, strings.Join(placeholders, ", "))
	}
	prepared, err := tx.Prepare(stmt)
	if err != nil {
		return err
	}
	defer prepared.Close()

	for _, row := range table.Rows {
		if len(row) != len(table.Columns) {
			return fmt.Errorf("列数不匹配: 表 %s 期望 %d, 实际 %d", table.Name, len(table.Columns), len(row))
		}
		if _, err := prepared.Exec(row...); err != nil {
			return err
		}
	}
	return nil
}
