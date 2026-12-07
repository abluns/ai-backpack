package config

import "fmt"

// 下拉选项与默认值集中在这里：调整一档只改一个切片，
// 选项文案、解析、归一化都从同一份数据推出来，避免多处硬编码走样。

// KeepChoices 是快照保留份数的可选值（本地与云端共用）。
var KeepChoices = []int{1, 3, 5, 10}

// DefaultKeepSnapshots 是快照保留份数默认值。
const DefaultKeepSnapshots = 3

// AutoBackupHourChoices 是自动备份间隔的可选小时数。
var AutoBackupHourChoices = []int{1, 3, 6, 12, 24, 72}

// DefaultAutoBackupHours 是自动备份间隔默认值。
const DefaultAutoBackupHours = 24

// KeepOptions 返回保留份数的下拉文案，如 "3 份"。
func KeepOptions() []string { return choiceLabels(KeepChoices, "份") }

// KeepLabel 把份数转成下拉文案；不在可选值内时取最接近的更大一档。
func KeepLabel(n int) string { return choiceLabel(KeepChoices, n, "份") }

// ParseKeep 把下拉文案转回份数；无法解析或不在可选值时归一到有效值。
func ParseKeep(s string) int { return parseChoice(s, KeepChoices, DefaultKeepSnapshots) }

// NormalizeKeep 把任意份数归一到可选值，0 与负数视为默认值。
// 旧配置里的 2 份、4 份会归到 3 份、5 份。
func NormalizeKeep(n int) int { return normalizeChoice(n, KeepChoices, DefaultKeepSnapshots) }

// AutoBackupHourOptions 返回自动备份间隔的下拉文案，如 "24 小时"。
func AutoBackupHourOptions() []string { return choiceLabels(AutoBackupHourChoices, "小时") }

// AutoBackupHoursLabel 把小时数转成下拉文案；不在可选值内时取最接近的更大一档。
func AutoBackupHoursLabel(h int) string { return choiceLabel(AutoBackupHourChoices, h, "小时") }

// ParseAutoBackupHours 把下拉文案转回小时数。
func ParseAutoBackupHours(s string) int {
	return parseChoice(s, AutoBackupHourChoices, DefaultAutoBackupHours)
}

// NormalizeAutoBackupHours 把任意小时数归一到可选值，0 与负数视为默认值。
func NormalizeAutoBackupHours(h int) int {
	return normalizeChoice(h, AutoBackupHourChoices, DefaultAutoBackupHours)
}

// choiceLabels 把候选值渲染成下拉文案。
func choiceLabels(values []int, unit string) []string {
	out := make([]string, len(values))
	for i, v := range values {
		out[i] = fmt.Sprintf("%d %s", v, unit)
	}
	return out
}

// choiceLabel 返回 n 对应的下拉文案，取第一个不小于 n 的候选值。
func choiceLabel(values []int, n int, unit string) string {
	return fmt.Sprintf("%d %s", normalizeChoice(n, values, values[0]), unit)
}

// parseChoice 从 "3 份" 这类文案里取出数字并归一到候选值。
func parseChoice(s string, values []int, def int) int {
	var n int
	if _, err := fmt.Sscanf(s, "%d", &n); err != nil {
		return def
	}
	if n < 1 {
		return def
	}
	return normalizeChoice(n, values, def)
}

// normalizeChoice 取第一个不小于 n 的候选值；超出上限取上限，n 非正时取默认值。
func normalizeChoice(n int, values []int, def int) int {
	if n < 1 {
		return def
	}
	for _, v := range values {
		if n <= v {
			return v
		}
	}
	return values[len(values)-1]
}
