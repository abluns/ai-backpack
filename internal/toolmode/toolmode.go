// Package toolmode 检测本机 CC Switch 与 Magpie 的安装状态，并映射为备份/恢复模式。
// 检测只认安装登记（Windows 卸载项、App Paths 与安装目录中的可执行文件），
// 不依据主目录里的数据目录残留。
package toolmode

import (
	"errors"
	"slices"
	"strings"
)

// Mode 是备份/恢复采用的技能管理工具模式。
type Mode string

const (
	// ModeNone 表示两者都未安装，按通用规则处理。
	ModeNone Mode = "none"
	// ModeCCSwitch 表示仅安装 CC Switch。
	ModeCCSwitch Mode = "ccswitch"
	// ModeMagpie 表示仅安装 Magpie。
	ModeMagpie Mode = "magpie"
	// ModeConflict 表示两者同时安装，备份与恢复必须拦截。
	ModeConflict Mode = "conflict"
)

// Tone 是模式在界面上的状态基调。
type Tone string

const (
	// ToneMuted 表示未检测到管理工具。
	ToneMuted Tone = "muted"
	// ToneActive 表示已接入管理工具。
	ToneActive Tone = "active"
	// ToneDanger 表示安装冲突。
	ToneDanger Tone = "danger"
)

// conflictMessage 是双装冲突时统一展示的提示文案。
const conflictMessage = "检测到 CC Switch 与 Magpie 同时安装，请卸载其中一个后重新检测。"

// CCSwitchRuleSubject 是恢复规则里“CC Switch 数据”条目的主题名，
// 界面按快照内容决定是否展示该条目时以此识别。
const CCSwitchRuleSubject = "CC Switch 数据"

// ErrConflict 表示检测到 CC Switch 与 Magpie 同时安装。
var ErrConflict = errors.New(conflictMessage)

// ConflictMessage 返回双装冲突时给用户看的提示。
func ConflictMessage() string { return conflictMessage }

// RestoreRule 是恢复确认界面展示的一条规则说明。
type RestoreRule struct {
	Subject string // 规则作用对象
	Detail  string // 实际恢复行为
}

// Status 是本机安装检测结果。
type Status struct {
	CCSwitch bool `json:"ccSwitch"`
	Magpie   bool `json:"magpie"`
}

// FromInstalled 按两项安装标记构造检测结果。
func FromInstalled(ccSwitch, magpie bool) Status {
	return Status{CCSwitch: ccSwitch, Magpie: magpie}
}

// Conflict 报告两者是否同时安装。
func (s Status) Conflict() bool { return s.Mode() == ModeConflict }

// Mode 把安装状态映射为模式。
func (s Status) Mode() Mode {
	switch {
	case s.CCSwitch && s.Magpie:
		return ModeConflict
	case s.CCSwitch:
		return ModeCCSwitch
	case s.Magpie:
		return ModeMagpie
	default:
		return ModeNone
	}
}

// Normalize 把未知或空模式归一为 ModeNone。
func Normalize(m Mode) Mode {
	switch m {
	case ModeCCSwitch, ModeMagpie, ModeConflict:
		return m
	default:
		return ModeNone
	}
}

// ccSwitchRestoreRules 返回通用/CC Switch 模式共用的恢复规则，仅链接补齐提示不同。
func ccSwitchRestoreRules(linkHint string) []RestoreRule {
	return []RestoreRule{
		{Subject: "技能（agents/skills）", Detail: "内容不同也覆盖；覆盖前先整体备份原目录"},
		{Subject: "MCP 配置", Detail: "只补入本机没有的服务器；同名服务器保留本机设置"},
		{Subject: "其他配置文件", Detail: "只补入缺失的文件；同名且已存在的一律不动"},
		{Subject: "CC Switch 配置表", Detail: "按主键合并写回数据库，不删除其他数据"},
		{Subject: "技能链接", Detail: linkHint},
	}
}

// modePolicy 集中描述各模式对界面与备份/恢复流程的差异，新增模式只需改这一处。
type modePolicy struct {
	label               string
	summary             string
	tone                Tone
	restoreHint         string
	usesCCSwitch        bool
	restoreSkipPrefixes []string
	restoreRules        []RestoreRule
}

var modePolicies = map[Mode]modePolicy{
	ModeNone: {
		label:        "通用模式",
		summary:      "未检测到管理工具，按通用规则备份与恢复。",
		tone:         ToneMuted,
		usesCCSwitch: true,
		restoreRules: ccSwitchRestoreRules("不由本软件重建；恢复完成后请在使用的技能管理工具里同步/修复链接"),
	},
	ModeCCSwitch: {
		label:        "CC Switch 模式",
		summary:      "已接入 CC Switch，按 CC Switch 规则备份与恢复，技能链接由其同步。",
		tone:         ToneActive,
		restoreHint:  "恢复完成后，请打开 CC Switch 界面点击一次同步/修复链接，补齐各工具目录里的技能链接。",
		usesCCSwitch: true,
		restoreRules: ccSwitchRestoreRules("不由本软件重建；恢复完成后在 CC Switch 界面点击一次同步/修复链接补齐"),
	},
	ModeMagpie: {
		label:               "Magpie 模式",
		summary:             "已接入 Magpie，按 Magpie 规则备份与恢复，技能链接由其同步。",
		tone:                ToneActive,
		restoreHint:         "恢复完成后，请启动 Magpie 并触发一次技能同步，补齐技能链接。",
		usesCCSwitch:        false,
		restoreSkipPrefixes: []string{"agents/skills/", "cc-switch/"},
		restoreRules: []RestoreRule{
			{Subject: "Magpie 资源库等配置", Detail: "只补入缺失的文件；同名且已存在的一律不动"},
			{Subject: "MCP 配置", Detail: "只补入本机没有的服务器；同名服务器保留本机设置"},
			{Subject: CCSwitchRuleSubject, Detail: "技能、设置与配置表均跳过不恢复；技能需在 Magpie 中重新安装或手动迁移"},
			{Subject: "技能链接", Detail: "不由本软件重建；恢复完成后在 Magpie 中触发一次技能同步补齐"},
		},
	},
	ModeConflict: {
		label:   "安装冲突",
		summary: conflictMessage,
		tone:    ToneDanger,
	},
}

// policyOf 返回模式对应策略；未知模式按通用模式处理。
func policyOf(m Mode) modePolicy {
	if p, ok := modePolicies[Normalize(m)]; ok {
		return p
	}
	return modePolicies[ModeNone]
}

// Label 返回模式在界面上的中文名称。
func (m Mode) Label() string { return policyOf(m).label }

// Summary 返回模式在界面中的简短说明。
func (m Mode) Summary() string { return policyOf(m).summary }

// Tone 返回模式在界面中的状态基调。
func (m Mode) Tone() Tone { return policyOf(m).tone }

// RestoreHint 返回该模式下恢复完成后的操作提示；通用模式无提示。
func (m Mode) RestoreHint() string { return policyOf(m).restoreHint }

// UsesCCSwitch 报告该模式是否处理 CC Switch 数据（配置表导出/写回等）。
func (m Mode) UsesCCSwitch() bool { return policyOf(m).usesCCSwitch }

// SkipsRestorePath 报告快照内路径在该模式下是否应跳过恢复。
func (m Mode) SkipsRestorePath(path string) bool {
	for _, prefix := range policyOf(m).restoreSkipPrefixes {
		if strings.HasPrefix(path, prefix) {
			return true
		}
	}
	return false
}

// RestoreRules 返回恢复确认界面展示的规则列表。
func (m Mode) RestoreRules() []RestoreRule {
	return slices.Clone(policyOf(m).restoreRules)
}
