package tests

import (
	"testing"

	"github.com/abluns/ai-backpack/internal/backup"
)

// PeekInfo 识别快照是否包含 CC Switch 数据：
// Magpie 模式恢复弹框据此决定是否展示「CC Switch 数据跳过」说明，
// 纯 Magpie 快照不应再出现 CC Switch 文字。
func TestPeekInfoHasCCSwitch(t *testing.T) {
	plainHome := t.TempDir()
	writeFile(t, plainHome, ".claude/CLAUDE.md", "rules")
	plainSnap, err := backup.Build(plainHome, "", nil)
	if err != nil {
		t.Fatalf("构建不含 CC Switch 的快照: %v", err)
	}
	plainInfo, err := backup.PeekInfo(plainSnap.Data)
	if err != nil {
		t.Fatalf("PeekInfo: %v", err)
	}
	if plainInfo.HasCCSwitch {
		t.Error("不含 CC Switch 数据的快照不应标记 HasCCSwitch")
	}

	ccHome := t.TempDir()
	writeFile(t, ccHome, ".claude/CLAUDE.md", "rules")
	writeFile(t, ccHome, ".cc-switch/settings.json", "{}")
	ccSnap, err := backup.Build(ccHome, "", nil)
	if err != nil {
		t.Fatalf("构建含 CC Switch 的快照: %v", err)
	}
	ccInfo, err := backup.PeekInfo(ccSnap.Data)
	if err != nil {
		t.Fatalf("PeekInfo: %v", err)
	}
	if !ccInfo.HasCCSwitch {
		t.Error("含 cc-switch/settings.json 的快照应标记 HasCCSwitch")
	}
}
