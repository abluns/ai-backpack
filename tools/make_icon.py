#!/usr/bin/env python3
"""从 assets/logo.png 生成可执行文件要用的图标资源。

用法：
    python tools/make_icon.py

assets/logo.png 是唯一的图片母版，同时供运行时 SetIcon 与侧边栏/关于页使用。
它应为方形；换新设计稿时可以是任意尺寸，脚本会按最长边（不小于 512）
居中补透明，不对像素做缩放。输出：
    assets/logo.png   原地规范化为方形母版（已是方形时内容不变）。
    assets/icon.ico   多尺寸 ICO（16/20/24/32/40/48/64/96/128/256），
                      每个尺寸由母版 Lanczos 缩放并以 PNG 无损存放。
    rsrc_windows_amd64.syso
                      Windows 下由 ICO 生成的 PE 资源，连同 exe 一起链接，
                      Explorer、任务管理器里显示的就是它；需提交到仓库。

ICO 头与条目按 Microsoft ICO 容器格式手写，不依赖 Pillow 的 ICO 编码器，
避免不同 Pillow 版本对尺寸与压缩方式的选择差异。
"""

import platform
import subprocess
from io import BytesIO
from pathlib import Path

from PIL import Image

ROOT = Path(__file__).resolve().parent.parent
LOGO = ROOT / "assets" / "logo.png"
ICO = ROOT / "assets" / "icon.ico"
SYSO = ROOT / "rsrc_windows_amd64.syso"

# 母版最小边长；logo.png 已大于它时保持原尺寸，不降采样。
MASTER = 512

# Windows 常见图标尺寸：标题栏 16/20/24，任务栏 32/40，Alt-Tab 48，
# 资源管理器 64/96/128，大图标 256（条目宽高字节为 0）。
SIZES = (16, 20, 24, 32, 40, 48, 64, 96, 128, 256)


def build_master() -> Image.Image:
    """读取 logo.png，必要时无损补边成方形母版，不做任何缩放。"""
    src = Image.open(LOGO).convert("RGBA")
    side = max(MASTER, src.width, src.height)
    if src.width == side and src.height == side:
        return src
    canvas = Image.new("RGBA", (side, side), (0, 0, 0, 0))
    canvas.paste(src, ((side - src.width) // 2, (side - src.height) // 2))
    return canvas


def png_bytes(image: Image.Image) -> bytes:
    buf = BytesIO()
    image.save(buf, format="PNG", optimize=True)
    return buf.getvalue()


def build_ico(master: Image.Image) -> None:
    entries = []
    for size in SIZES:
        frame = master.resize((size, size), Image.Resampling.LANCZOS)
        entries.append((size, png_bytes(frame)))

    header = (0).to_bytes(2, "little") + (1).to_bytes(2, "little") + len(entries).to_bytes(2, "little")
    offset = len(header) + 16 * len(entries)
    directory = bytearray()
    payload = bytearray()
    for size, data in entries:
        dim = 0 if size >= 256 else size
        directory += bytes((dim, dim, 0, 0))
        directory += (1).to_bytes(2, "little") + (32).to_bytes(2, "little")
        directory += len(data).to_bytes(4, "little") + offset.to_bytes(4, "little")
        payload += data
        offset += len(data)
    ICO.write_bytes(header + bytes(directory) + bytes(payload))


def build_syso() -> None:
    """Windows 下调用 rsrc 生成 PE 图标资源；其他平台跳过。"""
    if platform.system() != "Windows":
        print("非 Windows 平台，跳过 syso 生成")
        return
    argv = [
        "go", "run", "github.com/akavel/rsrc@latest",
        "-ico", str(ICO), "-arch", "amd64", "-o", str(SYSO),
    ]
    if subprocess.run(argv, cwd=str(ROOT)).returncode != 0:
        raise SystemExit("rsrc 生成 syso 失败")
    print(f"资源 {SYSO.relative_to(ROOT)} 已更新")


def main() -> None:
    master = build_master()
    master.save(LOGO, format="PNG", optimize=True)
    build_ico(master)
    print(f"母版 {LOGO.relative_to(ROOT)} {master.width}x{master.height}")
    print(f"图标 {ICO.relative_to(ROOT)} {len(SIZES)} 个尺寸: {', '.join(map(str, SIZES))}")
    build_syso()


if __name__ == "__main__":
    main()
