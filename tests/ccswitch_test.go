package tests

import (
	"database/sql"
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/abluns/ai-config-backup/internal/ccswitch"
	_ "modernc.org/sqlite"
)

func createTestDB(t *testing.T, path string) {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(path))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	stmts := []string{
		`CREATE TABLE providers (id TEXT, app_type TEXT, name TEXT, settings_config TEXT, PRIMARY KEY (id, app_type))`,
		`CREATE TABLE prompts (id TEXT, app_type TEXT, name TEXT, content TEXT, PRIMARY KEY (id, app_type))`,
		`CREATE TABLE skills (id TEXT PRIMARY KEY, name TEXT)`,
		`CREATE TABLE mcp_servers (id TEXT PRIMARY KEY, name TEXT)`,
		`CREATE TABLE settings (key TEXT PRIMARY KEY, value TEXT)`,
		`CREATE TABLE model_pricing (model_id TEXT PRIMARY KEY, input_cost REAL)`,
		`CREATE TABLE provider_endpoints (id TEXT PRIMARY KEY, url TEXT)`,
		`CREATE TABLE proxy_config (app_type TEXT PRIMARY KEY, enabled INTEGER)`,
		`CREATE TABLE skill_repos (owner TEXT, name TEXT, PRIMARY KEY (owner, name))`,
		`CREATE TABLE usage_daily_rollups (date TEXT, app_type TEXT, provider_id TEXT, model TEXT, request_model TEXT, pricing_model TEXT, request_count INTEGER, PRIMARY KEY (date, app_type, provider_id, model, request_model, pricing_model))`,
		`CREATE TABLE proxy_request_logs (request_id TEXT, data TEXT)`,
	}
	for _, s := range stmts {
		if _, err := db.Exec(s); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.Exec(`INSERT INTO providers VALUES ('p1','claude','SenseNova','{"api_key":"secret"}')`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO prompts VALUES ('q1','claude','开发规范','你是资深工程师')`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO skills VALUES ('s1','code-review')`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO proxy_request_logs VALUES ('r1','big-log-data')`); err != nil {
		t.Fatal(err)
	}
}

func TestExportImportRoundTrip(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "source.db")
	dst := filepath.Join(dir, "target.db")
	createTestDB(t, src)

	data, err := ccswitch.Export(src)
	if err != nil {
		t.Fatalf("Export: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("导出为空")
	}

	// 目标库只有一张无关的日志表，模拟新电脑的空库。
	db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(dst))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE proxy_request_logs (request_id TEXT, data TEXT)`); err != nil {
		t.Fatal(err)
	}
	db.Close()

	if err := ccswitch.Import(dst, data); err != nil {
		t.Fatalf("Import: %v", err)
	}

	db, err = sql.Open("sqlite", "file:"+filepath.ToSlash(dst))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	var name string
	if err := db.QueryRow(`SELECT name FROM providers WHERE id='p1' AND app_type='claude'`).Scan(&name); err != nil {
		t.Fatalf("providers 未写回: %v", err)
	}
	if name != "SenseNova" {
		t.Fatalf("providers.name = %q", name)
	}
	var content string
	if err := db.QueryRow(`SELECT content FROM prompts WHERE id='q1'`).Scan(&content); err != nil {
		t.Fatalf("prompts 未写回: %v", err)
	}
	if content != "你是资深工程师" {
		t.Fatalf("prompts.content = %q", content)
	}
	var skill string
	if err := db.QueryRow(`SELECT name FROM skills WHERE id='s1'`).Scan(&skill); err != nil {
		t.Fatalf("skills 未写回: %v", err)
	}
	if skill != "code-review" {
		t.Fatalf("skills.name = %q", skill)
	}
}

// 稳定主键的表（settings 等）在目标机已有同键行时必须保留本机值，不能回退成旧快照内容。
func TestImportKeepsStableKeyRows(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "source.db")
	dst := filepath.Join(dir, "target.db")
	createTestDB(t, src)

	db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(src))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO settings VALUES ('theme','old-snapshot')`); err != nil {
		t.Fatal(err)
	}
	db.Close()

	data, err := ccswitch.Export(src)
	if err != nil {
		t.Fatal(err)
	}

	db, err = sql.Open("sqlite", "file:"+filepath.ToSlash(dst))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE settings (key TEXT PRIMARY KEY, value TEXT)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO settings VALUES ('theme','new-local')`); err != nil {
		t.Fatal(err)
	}
	db.Close()

	if err := ccswitch.Import(dst, data); err != nil {
		t.Fatalf("Import: %v", err)
	}

	db, err = sql.Open("sqlite", "file:"+filepath.ToSlash(dst))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var value string
	if err := db.QueryRow(`SELECT value FROM settings WHERE key='theme'`).Scan(&value); err != nil {
		t.Fatal(err)
	}
	if value != "new-local" {
		t.Fatalf("稳定主键行被旧快照覆盖: %q", value)
	}
	// 目标机缺的表仍应建表并补入数据。
	var name string
	if err := db.QueryRow(`SELECT name FROM providers WHERE id='p1'`).Scan(&name); err != nil {
		t.Fatalf("providers 未写回: %v", err)
	}
}

// 使用统计不是配置，不进入导出结果。
func TestExportSkipsUsageRollups(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "source.db")
	createTestDB(t, src)

	data, err := ccswitch.Export(src)
	if err != nil {
		t.Fatal(err)
	}
	var out struct {
		Tables []struct{ Name string } `json:"tables"`
	}
	if err := json.Unmarshal(data, &out); err != nil {
		t.Fatal(err)
	}
	for _, table := range out.Tables {
		if table.Name == "usage_daily_rollups" {
			t.Fatal("使用统计表不应被导出")
		}
	}
}

func TestImportDoesNotTouchLogs(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "source.db")
	createTestDB(t, src)
	data, err := ccswitch.Export(src)
	if err != nil {
		t.Fatal(err)
	}

	db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(src))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`INSERT INTO proxy_request_logs VALUES ('r2','keep-me')`); err != nil {
		t.Fatal(err)
	}
	if err := ccswitch.Import(src, data); err != nil {
		t.Fatalf("Import: %v", err)
	}

	var log string
	if err := db.QueryRow(`SELECT data FROM proxy_request_logs WHERE request_id='r2'`).Scan(&log); err != nil {
		t.Fatalf("日志表被改动: %v", err)
	}
	if log != "keep-me" {
		t.Fatalf("日志内容 = %q", log)
	}
}

func TestPrimaryKeysMatchTables(t *testing.T) {
	for _, name := range ccswitch.ConfigTables() {
		if len(ccswitch.PrimaryKeys(name)) == 0 {
			t.Fatalf("表 %s 缺少主键定义", name)
		}
	}
}
