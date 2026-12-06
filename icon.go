package main

import (
	_ "embed"
	"log"

	"github.com/egoist/mygo/ui"
)

// logoPNG 是窗口图标与界面品牌图，由 tools/make_icon.py 从 assets/icon.png 生成。
// 用方形母版而不是原图，避免 Windows 把非方形图片拉伸到图标槽位时变形。
//
//go:embed assets/logo.png
var logoPNG []byte

// appLogo 是解码后的位图；解码失败时为 nil，界面自动退化为纯文字。
var appLogo = decodeLogo()

func decodeLogo() *ui.Bitmap {
	if len(logoPNG) == 0 {
		return nil
	}
	bmp, err := ui.DecodeBitmap(logoPNG)
	if err != nil {
		log.Printf("解析应用图标失败: %v", err)
		return nil
	}
	return bmp
}

// brandMark 渲染指定边长的品牌图标；图标不可用时什么都不画，调用方不必判空。
func brandMark(c *ui.Context, size float32) {
	if appLogo == nil {
		return
	}
	ui.Image(c, appLogo).Width(size).Height(size).Shrink(0)
}
