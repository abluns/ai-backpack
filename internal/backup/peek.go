package backup

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"strings"
)

// SnapshotInfo 是恢复确认界面显示的快照摘要。
type SnapshotInfo struct {
	Device      string   // 生成快照的设备名
	CreatedAt   string   // 备份时间
	Files       int      // 包含文件数
	Selection   []string // 打包时勾选的备份子项（全量时为空）
	Fingerprint string   // 内容指纹，用于判断与当前内容是否一致
	// HasCCSwitch 表示快照里包含 CC Switch 数据（cc-switch/ 路径）。
	// Magpie 模式恢复时据此决定是否展示“CC Switch 数据跳过”说明。
	HasCCSwitch bool
}

// ccSwitchSnapPrefix 是 CC Switch 数据在快照内的路径前缀。
const ccSwitchSnapPrefix = "cc-switch/"

// PeekInfo 从（已解密的）快照字节里读取 manifest 摘要，不解包任何文件。
func PeekInfo(plain []byte) (*SnapshotInfo, error) {
	r, err := zip.NewReader(bytes.NewReader(plain), int64(len(plain)))
	if err != nil {
		return nil, fmt.Errorf("读取快照: %w", err)
	}
	for _, f := range r.File {
		if f.Name != "manifest.json" {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			return nil, err
		}
		data, err := io.ReadAll(rc)
		rc.Close()
		if err != nil {
			return nil, err
		}
		var m Manifest
		if err := json.Unmarshal(data, &m); err != nil {
			return nil, fmt.Errorf("解析清单: %w", err)
		}
		info := &SnapshotInfo{
			Device:      m.Hostname,
			CreatedAt:   m.CreatedAt,
			Files:       len(m.Entries),
			Selection:   m.Selection,
			Fingerprint: Fingerprint(m.Entries),
		}
		for _, e := range m.Entries {
			if strings.HasPrefix(e.Path, ccSwitchSnapPrefix) {
				info.HasCCSwitch = true
				break
			}
		}
		return info, nil
	}
	return nil, fmt.Errorf("快照内没有 manifest.json")
}
