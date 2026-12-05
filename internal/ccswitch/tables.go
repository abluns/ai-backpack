// Package ccswitch 负责把 CC Switch 的配置表导出为 JSON，并在恢复时写回。
// 日志类表一律不导出、不备份。
package ccswitch

// configTables 是需要备份的 10 张配置表，按导出顺序排列。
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
	"usage_daily_rollups",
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
	"providers":           {"id", "app_type"},
	"prompts":             {"id", "app_type"},
	"skills":              {"id"},
	"mcp_servers":         {"id"},
	"settings":            {"key"},
	"model_pricing":       {"model_id"},
	"provider_endpoints":  {"id"},
	"proxy_config":        {"app_type"},
	"skill_repos":         {"owner", "name"},
	"usage_daily_rollups": {"date", "app_type", "provider_id", "model", "request_model", "pricing_model"},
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
