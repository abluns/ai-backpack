"""一键构建 ai-config-backup.exe。双击本文件即可运行。

依次执行：格式化 -> 整理 import -> 静态检查 -> 单元测试 -> 编译 exe。
任何一步失败立即停止。窗口末尾暂停，方便双击运行时查看结果。

界面为 MyGo native UI（纯 Go 自绘），无前端构建链，无 bindings 生成步骤。
exe 使用系统默认图标（不嵌入自定义图标）。
"""

import hashlib
import os
import subprocess
import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parent
EXE = ROOT / "bin" / "ai-config-backup.exe"
VERSION = os.environ.get("AI_CONFIG_VERSION", sys.argv[1] if len(sys.argv) > 1 else "0.2.0")


def run(label, args):
    print(f"\n>>> {label}")
    print("    " + " ".join(str(a) for a in args))
    result = subprocess.run([str(a) for a in args], cwd=ROOT)
    if result.returncode != 0:
        print(f"!!! {label} 失败（退出码 {result.returncode}）")
        sys.exit(result.returncode)


def gopath_bin(name):
    result = subprocess.run(
        ["go", "env", "GOPATH"], cwd=ROOT, capture_output=True, text=True
    )
    go_path = result.stdout.strip().splitlines()[0] if result.stdout.strip() else ""
    return Path(go_path) / "bin" / name if go_path else Path(name)


def main():
    os.chdir(ROOT)
    print("=" * 52)
    print("AI 配置快照备份 - 一键构建")
    print("=" * 52)
    print(f"项目目录: {ROOT}")
    print(f"版本号: {VERSION}")

    go_files = sorted(ROOT.glob("*.go")) + sorted(ROOT.glob("internal/**/*.go"))
    if not go_files:
        print("!!! 未找到 Go 源文件")
        sys.exit(1)

    go_args = [str(p) for p in go_files]
    run("格式化 gofmt", ["gofmt", "-w"] + go_args)

    goimports = gopath_bin("goimports.exe")
    if goimports.exists():
        run("整理 import goimports", ["goimports", "-w"] + go_args)

    run("静态检查 go vet", ["go", "vet", "./..."])
    run("单元测试 go test", ["go", "test", "./..."])

    EXE.parent.mkdir(parents=True, exist_ok=True)
    run(
        "编译 exe",
        [
            "go",
            "build",
            "-trimpath",
            f"-ldflags=-H windowsgui -s -w -X main.appVersion={VERSION}",
            "-o",
            EXE,
            ".",
        ],
    )

    # 发行版更新需要 SHA256 校验文件，构建时一并生成。
    digest = hashlib.sha256(EXE.read_bytes()).hexdigest()
    sha_file = EXE.with_name(EXE.name + ".sha256")
    sha_file.write_bytes(f"{digest}  {EXE.name}\n".encode("utf-8"))

    size_mb = EXE.stat().st_size / 1024 / 1024
    print("\n" + "=" * 52)
    print(f"构建成功: {EXE}")
    print(f"校验文件: {sha_file}")
    print(f"版本: {VERSION}")
    print(f"体积: {size_mb:.2f} MB")
    print("=" * 52)


if __name__ == "__main__":
    try:
        main()
    except FileNotFoundError as exc:
        print(f"!!! 找不到命令: {exc}")
    except Exception as exc:
        print(f"!!! 构建异常: {exc}")
    finally:
        input("\n按回车键退出...")
