package backup

import "github.com/abluns/ai-backpack/internal/toolmode"

// excludedSourceInMode 报告来源元信息是否声明在该模式下不参与备份与展示。
func excludedSourceInMode(mode toolmode.Mode, sourceID string) bool {
	mode = toolmode.Normalize(mode)
	for _, source := range sources {
		if source.id != sourceID {
			continue
		}
		for _, excluded := range source.excludedModes {
			if toolmode.Normalize(excluded) == mode {
				return true
			}
		}
		return false
	}
	return false
}

// excludedPartInMode 报告某子项所属来源是否在该模式下被排除。
func excludedPartInMode(mode toolmode.Mode, part string) bool {
	return excludedSourceInMode(mode, ruleSource(part))
}
