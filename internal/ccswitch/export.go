package ccswitch

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	_ "modernc.org/sqlite"
)

// Export 从 dbPath 只读导出所有配置表，返回 JSON 字节。
// 只读连接不会触发 checkpoint，也不修改源库。
func Export(dbPath string) ([]byte, error) {
	if _, err := os.Stat(dbPath); err != nil {
		return nil, err
	}
	dsn := "file:" + filepath.ToSlash(dbPath) + "?mode=ro"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	defer db.Close()

	data := &ExportData{Version: ExportVersion, Tables: []TableData{}}
	for _, name := range configTables {
		// CC Switch 版本不同，表可能不存在：跳过而不是让整次备份失败。
		exists, err := tableExists(db, name)
		if err != nil {
			return nil, fmt.Errorf("检查表 %s: %w", name, err)
		}
		if !exists {
			continue
		}
		table, err := readTable(db, name)
		if err != nil {
			return nil, fmt.Errorf("读取表 %s: %w", name, err)
		}
		data.Tables = append(data.Tables, *table)
	}
	return json.MarshalIndent(data, "", "  ")
}

// tableExists 报告数据库里是否有这张表。
func tableExists(db *sql.DB, name string) (bool, error) {
	var n int
	if err := db.QueryRow("SELECT count(*) FROM sqlite_master WHERE type='table' AND name=?", name).Scan(&n); err != nil {
		return false, err
	}
	return n > 0, nil
}

func readTable(db *sql.DB, name string) (*TableData, error) {
	var createSQL string
	if err := db.QueryRow("SELECT sql FROM sqlite_master WHERE type='table' AND name=?", name).Scan(&createSQL); err != nil {
		return nil, err
	}

	rows, err := db.Query("PRAGMA table_info(" + quoteIdent(name) + ")")
	if err != nil {
		return nil, err
	}
	var cols []string
	for rows.Next() {
		var cid int
		var colName, colType string
		var notNull, pk int
		var dflt any
		if err := rows.Scan(&cid, &colName, &colType, &notNull, &dflt, &pk); err != nil {
			rows.Close()
			return nil, err
		}
		cols = append(cols, colName)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(cols) == 0 {
		return nil, fmt.Errorf("表 %s 无列或不存在", name)
	}

	q := "SELECT " + joinColumns(cols) + " FROM " + quoteIdent(name)
	dataRows, err := db.Query(q)
	if err != nil {
		return nil, err
	}
	defer dataRows.Close()

	out := &TableData{Name: name, Columns: cols, CreateSQL: createSQL, Rows: [][]any{}}
	for dataRows.Next() {
		vals := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := dataRows.Scan(ptrs...); err != nil {
			return nil, err
		}
		for i, v := range vals {
			if b, ok := v.([]byte); ok {
				vals[i] = string(b)
			}
		}
		out.Rows = append(out.Rows, vals)
	}
	return out, dataRows.Err()
}

func quoteIdent(s string) string {
	return `"` + s + `"`
}

func joinColumns(cols []string) string {
	out := ""
	for i, c := range cols {
		if i > 0 {
			out += ", "
		}
		out += quoteIdent(c)
	}
	return out
}
