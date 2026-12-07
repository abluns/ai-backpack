// Package ccswitch 负责把 CC Switch 的配置表导出为 JSON，并在恢复时写回。
// 日志类表一律不导出、不备份。
package ccswitch

// configTables 是需要备份的配置表，按导出顺序排列。
// 使用统计（usage_daily_rollups）不在此列：它不是配置，换机后带过去只会污染统计。
var configTables = []string{
	"providers",
	"prompts",
	"skills",
	"mcp_servers",
	"settings",
	"model_pricing",
	"provider_endpoints",
	"proxy_config",
	"skill_repos",
}

// stableKeyTables 的主键在不同设备上稳定（不是随机 ID）。恢复时只补缺失的行，
// 不覆盖目标机已有的行，避免用旧快照回退新机器上更新的设置或价格。
var stableKeyTables = map[string]bool{
	"settings":      true,
	"model_pricing": true,
	"skill_repos":   true,
	"proxy_config":  true,
}

// TableData 是一张表的全部行及建表语句。每行为按 Columns 顺序排列的值。
type TableData struct {
	Name      string   `json:"name"`
	Columns   []string `json:"columns"`
	CreateSQL string   `json:"create_sql"`
	Rows      [][]any  `json:"rows"`
}

// ExportData 是所有配置表的导出结果。
type ExportData struct {
	Version int         `json:"version"`
	Tables  []TableData `json:"tables"`
}

// ExportVersion 是导出格式版本。
const ExportVersion = 1

// primaryKeys 定义各表的 upsert 主键，用于恢复时定位行。
var primaryKeys = map[string][]string{
	"providers":          {"id", "app_type"},
	"prompts":            {"id", "app_type"},
	"skills":             {"id"},
	"mcp_servers":        {"id"},
	"settings":           {"key"},
	"model_pricing":      {"model_id"},
	"provider_endpoints": {"id"},
	"proxy_config":       {"app_type"},
	"skill_repos":        {"owner", "name"},
}

// PrimaryKeys 返回表的主键列名。
func PrimaryKeys(table string) []string {
	return primaryKeys[table]
}

// ConfigTables 返回所有配置表名。
func ConfigTables() []string {
	out := make([]string, len(configTables))
	copy(out, configTables)
	return out
}
