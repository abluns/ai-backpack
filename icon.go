package main

import (
	"bytes"
	_ "embed"
	"image"
	"image/png"
	"log"

	"golang.org/x/image/draw"

	"github.com/egoist/mygo/ui"
)

// logoPNG 是窗口图标与界面品牌图，来自 assets/logo.png。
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

// trayIconPNG 把 512 母版缩到 32×32。托盘图标按图片自身尺寸创建，
// 大图交给外壳压缩会发糊，这里先用 CatmullRom 高质量缩好再交出去。
func trayIconPNG() ([]byte, error) {
	src, err := png.Decode(bytes.NewReader(logoPNG))
	if err != nil {
		return nil, err
	}
	dst := image.NewNRGBA(image.Rect(0, 0, 32, 32))
	draw.CatmullRom.Scale(dst, dst.Bounds(), src, src.Bounds(), draw.Over, nil)
	var buf bytes.Buffer
	if err := png.Encode(&buf, dst); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
