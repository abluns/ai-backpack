#!/usr/bin/env python3
"""ai-backpack 一键构建。

用法：
    python build.py                # 版本号取自 internal/config/consts.go 的 AppVersion
    python build.py 0.3.0          # 指定版本号（写入 exe 与校验文件）
    python build.py --fix          # 先自动 gofmt/goimports 再构建
    python build.py --skip-tests   # 跳过单元测试，赶时间时用
    python build.py --check        # 只跑到检查与测试，不产出二进制

流程：
    1 环境检查         Go 工具链与目标文件占用
    2 依赖完整性       go mod download 与 go mod verify
    3 代码格式         gofmt 检查（--fix 时改写），可选 goimports
    4 静态检查         go vet，装了 staticcheck 也一并跑
    5 单元测试         go test ./...
    6 构建与校验       版本注入编译 exe，生成 SHA256 校验文件

产物被正在运行的旧程序占用时，构建器会自动结束该进程再编译。
退出码：0 成功，1 失败。交互式终端才等待回车，CI 或脚本调用不会卡住。
界面是 MyGo native UI（纯 Go 自绘），没有前端构建链，也不需要生成 bindings。
"""

import hashlib
import os
import platform
import re
import shutil
import subprocess
import sys
import time
from pathlib import Path

ROOT = Path(__file__).resolve().parent
BIN_DIR = ROOT / "bin"

# 版本号只接受 主.次.修订（可带 -后缀，如 0.3.0-rc1），与发行 tag v<版本> 对齐。
VERSION_RE = re.compile(r"^\d+\.\d+\.\d+(-[0-9A-Za-z.]+)?$")
CONSTS_GO_VERSION_RE = re.compile(r'var\s+AppVersion\s*=\s*"([^"]*)"')

# 产品名与版本号的唯一源头在 internal/config/consts.go，读取失败直接报错。
CONFIG_GO_NAME_RE = re.compile(r'^\s*AppName\s*=\s*"([^"]*)"', re.MULTILINE)
CONFIG_GO_DISPLAY_RE = re.compile(r'^\s*DisplayName\s*=\s*"([^"]*)"', re.MULTILINE)
# Go 模块路径从 go.mod 读取，保证 -ldflags -X 的注入路径与实际模块一致。
GO_MOD_MODULE_RE = re.compile(r'^module\s+(\S+)', re.MULTILINE)


def read_go_const(rel_path, pattern, name):
    """从 Go 源码读取字符串常量；读不到或匹配失败直接报错，防止静默用错值。"""
    try:
        text = (ROOT / rel_path).read_text(encoding="utf-8")
    except OSError as e:
        raise RuntimeError(f"读取 {rel_path} 失败：{e}") from e
    match = pattern.search(text)
    if not match:
        raise RuntimeError(f"无法从 {rel_path} 匹配 {name}，请检查正则或该行格式")
    return match.group(1)


APP_NAME = read_go_const("internal/config/consts.go", CONFIG_GO_NAME_RE, "AppName")
DISPLAY_NAME = read_go_const("internal/config/consts.go", CONFIG_GO_DISPLAY_RE, "DisplayName")
BINARY = APP_NAME + (".exe" if platform.system() == "Windows" else "")
GO_MODULE = read_go_const("go.mod", GO_MOD_MODULE_RE, "module")

STEP_TOTAL = 6


def info(message=""):
    print(message)


def step(number, title):
    info(f"[{number}/{STEP_TOTAL}] {title}")


def fail(message):
    print(f"构建失败：{message}", file=sys.stderr)
    pause_before_exit()
    sys.exit(1)


def pause_before_exit():
    """仅交互式终端等待回车；重定向输入或 CI 环境直接返回。"""
    print()
    try:
        if sys.stdin.isatty():
            input("按回车键退出...")
    except (EOFError, KeyboardInterrupt):
        pass


def run(argv, cwd=ROOT, env=None, capture=False):
    """执行命令：默认实时打印输出；capture=True 时返回 CompletedProcess 供解析。"""
    resolved = [str(argv[0])]
    if platform.system() == "Windows":
        found = shutil.which(resolved[0])
        if found:
            resolved[0] = found
    resolved += [str(a) for a in argv[1:]]
    if capture:
        return subprocess.run(resolved, cwd=str(cwd), env=env, capture_output=True, text=True)
    return subprocess.run(resolved, cwd=str(cwd), env=env)


def tool_version(command, args, strip_prefix=""):
    result = run([command, *args], capture=True)
    text = (result.stdout or result.stderr or "").strip().splitlines()
    version = text[0].strip() if text else "未知"
    if strip_prefix and version.startswith(strip_prefix):
        return version[len(strip_prefix):]
    return version


def parse_args(argv):
    """解析命令行：位置参数是版本号，其余是开关。"""
    version = os.environ.get("AI_CONFIG_VERSION")
    options = {"fix": False, "skip_tests": False, "check": False}
    for arg in argv:
        if arg == "--fix":
            options["fix"] = True
        elif arg == "--skip-tests":
            options["skip_tests"] = True
        elif arg == "--check":
            options["check"] = True
        elif arg in ("-h", "--help"):
            info(__doc__)
            sys.exit(0)
        elif arg.startswith("-"):
            fail(f"未知参数 {arg}（可用 --fix / --skip-tests / --check）")
        else:
            version = arg
    if version is None:
        version = read_default_version()
    if not VERSION_RE.match(version):
        fail(f"版本号 {version!r} 不合法，应为 主.次.修订，例如 0.2.3")
    return version, options


def read_default_version():
    """从 consts.go 的 AppVersion 取得默认版本，读取失败直接报错（见 read_go_const）。"""
    return read_go_const("internal/config/consts.go", CONSTS_GO_VERSION_RE, "AppVersion")


def go_sources():
    # tests/ 是独立包目录，格式检查的覆盖必须与 go test ./... 一致，否则漏网。
    files = (
        sorted(ROOT.glob("*.go"))
        + sorted(ROOT.glob("internal/**/*.go"))
        + sorted(ROOT.glob("tests/*.go"))
    )
    return files


def detect_environment():
    step(1, "环境检查")
    go = shutil.which("go")
    if not go:
        for candidate in (Path("C:/Program Files/Go/bin/go.exe"), Path("C:/Go/bin/go.exe")):
            if candidate.exists():
                go = str(candidate)
                break
    if not go:
        fail("未检测到 go，请安装 Go 并加入 PATH")

    info(f"  Go      : {tool_version(go, ['version'], 'go version ')}")
    info(f"  平台    : {platform.system()} {platform.machine()}")
    info(f"  项目    : {ROOT}")

    sources = go_sources()
    if not sources:
        fail("未找到 Go 源文件，确认在项目根目录运行")
    info(f"  源文件  : {len(sources)} 个")
    info()
    return go, sources


def ensure_dependencies(go):
    step(2, "依赖完整性")
    if not (ROOT / "go.sum").exists():
        fail("go.sum 缺失，无法保证可复现构建")
    info("  go mod download ...")
    if run([go, "mod", "download"]).returncode != 0:
        fail("go mod download 失败，检查 GOPROXY 或网络")
    if run([go, "mod", "verify"]).returncode != 0:
        fail("go mod verify 未通过，依赖可能被篡改或缓存损坏")
    info("  依赖已就绪")
    info()


def check_format(go, sources, fix):
    step(3, "代码格式")
    if fix:
        info("  gofmt -w ...")
        if run([go, "fmt", "./..."]).returncode != 0:
            fail("gofmt 改写失败")
        goimports = shutil.which("goimports") or shutil.which("goimports.exe")
        if goimports:
            info("  goimports -w ...")
            if run([goimports, "-w", *sources]).returncode != 0:
                fail("goimports 整理 import 失败")
        else:
            info("  未装 goimports，跳过 import 分组整理")
    # go 不在 PATH 而是按安装目录找到时，gofmt 同样不在 PATH，退回到 go 同目录找。
    gofmt = shutil.which("gofmt") or str(
        Path(go).resolve().with_name("gofmt.exe" if platform.system() == "Windows" else "gofmt")
    )
    result = run([gofmt, "-l", *sources], capture=True)
    if result.returncode != 0:
        fail("gofmt 检查失败")
    unformatted = [line for line in (result.stdout or "").splitlines() if line.strip()]
    if unformatted:
        info("  以下文件未格式化：")
        for line in unformatted:
            info(f"    {line}")
        fail("代码未格式化，运行 python build.py --fix 自动修正")
    info("  格式检查通过")
    info()


def static_checks(go):
    step(4, "静态检查")
    info("  go vet ./...")
    if run([go, "vet", "./..."]).returncode != 0:
        fail("go vet 未通过")
    staticcheck = shutil.which("staticcheck") or shutil.which("staticcheck.exe")
    if staticcheck:
        info("  staticcheck ./...")
        if run([staticcheck, "./..."]).returncode != 0:
            fail("staticcheck 未通过")
    else:
        info("  未安装 staticcheck，跳过（go install honnef.co/go/tools/cmd/staticcheck@latest）")
    info()


def run_tests(go, skip):
    step(5, "单元测试")
    if skip:
        info("  已按 --skip-tests 跳过")
        info()
        return
    info("  go test ./...")
    if run([go, "test", "./..."]).returncode != 0:
        fail("单元测试未通过，先修复再构建")
    info()


def open_processes(name):
    """返回当前占用同名可执行文件的进程号，用于给出可操作的报错信息。"""
    try:
        if platform.system() == "Windows":
            result = subprocess.run(
                ["tasklist", "/FI", f"IMAGENAME eq {name}", "/FO", "CSV", "/NH"],
                capture_output=True, text=True,
            )
            pids = []
            for line in (result.stdout or "").splitlines():
                cells = [c.strip('" ') for c in line.split('","')]
                if len(cells) >= 2 and cells[0].lower() == name.lower() and cells[1].isdigit():
                    pids.append(cells[1])
            return pids
        result = subprocess.run(["pgrep", "-f", name], capture_output=True, text=True)
        return [p for p in (result.stdout or "").split() if p.strip()]
    except OSError:
        return []


def kill_processes(pids, name):
    """结束占用产物的进程。只针对本程序自身的同名进程，动不到其他软件。"""
    if not pids:
        return
    info(f"  检测到 {name} 正在运行（进程 {', '.join(pids)}），先结束它再编译")
    for pid in pids:
        try:
            if platform.system() == "Windows":
                subprocess.run(["taskkill", "/PID", pid, "/F"], capture_output=True, text=True)
            else:
                subprocess.run(["kill", "-TERM", pid], capture_output=True, text=True)
        except OSError as exc:
            info(f"    结束进程 {pid} 失败：{exc}")


def wait_released(path, tries=20):
    """结束进程后文件句柄可能稍晚释放，短暂重试探测可写状态。"""
    for _ in range(tries):
        try:
            with open(path, "r+b"):
                return True
        except PermissionError:
            time.sleep(0.2)
        except OSError:
            return False
    return False


def ensure_writable(path):
    """产物被运行中的本程序占用时自动结束该进程，再编译；
    仍无法写入才报错，避免 go build 抛出难懂的提示。"""
    if not path.exists():
        return
    try:
        with open(path, "r+b"):
            return
    except PermissionError:
        pass

    pids = open_processes(path.name)
    if not pids:
        fail(f"{path.name} 被占用但找不到对应进程，请手动关闭后重试")

    kill_processes(pids, path.name)
    # 等进程真正退出，避免紧接着的编译仍撞上句柄。
    for _ in range(20):
        if not open_processes(path.name):
            break
        time.sleep(0.1)
    if not wait_released(path):
        fail(f"已结束 {path.name} 但仍无法写入，请检查是否有其他程序占用")
    info("  进程已结束，继续构建")


def build(go, version):
    step(6, "构建与校验")
    BIN_DIR.mkdir(parents=True, exist_ok=True)
    target = BIN_DIR / BINARY
    ensure_writable(target)

    env = os.environ.copy()
    # 清掉外部 GOOS/GOARCH/CGO_ENABLED，保证产出本机可直接运行的程序。
    for key in ("GOOS", "GOARCH", "CGO_ENABLED"):
        env.pop(key, None)

    ldflags = f"-s -w -X {GO_MODULE}/internal/config.AppVersion={version}"
    if platform.system() == "Windows":
        ldflags = "-H windowsgui " + ldflags
    info(f"  go build -trimpath -ldflags=\"{ldflags}\"")
    if run([go, "build", "-trimpath", f"-ldflags={ldflags}", "-o", target, "."], env=env).returncode != 0:
        fail("编译失败")
    if not target.exists():
        fail("编译报告成功但未找到产物")

    # 自动更新依赖 SHA256 校验文件，与发行版附件一一对应。
    digest = hashlib.sha256(target.read_bytes()).hexdigest()
    checksum = target.with_name(target.name + ".sha256")
    checksum.write_bytes(f"{digest}  {target.name}\n".encode("utf-8"))

    size_mb = target.stat().st_size / 1024 / 1024
    info()
    info("  构建成功")
    info(f"    程序    : {target}")
    info(f"    校验    : {checksum}")
    info(f"    版本    : {version}（config.AppVersion）")
    info(f"    体积    : {size_mb:.2f} MB")
    info(f"    SHA256  : {digest}")
    info()
    info("  发布步骤")
    info(f"    1. 在更新源平台（GitHub / GitCode 等）创建 tag 为 v{version} 的发行版")
    info(f"    2. 上传 {target.name}（平台会记录 sha256 digest，GitHub 还可另附 .sha256 文件）")
    info(f"    3. 可选：附上 {checksum.name} 作为旧接口兜底")
    info()


def main():
    try:
        sys.stdout.reconfigure(encoding="utf-8")
        sys.stderr.reconfigure(encoding="utf-8")
    except (AttributeError, OSError):
        pass

    version, options = parse_args(sys.argv[1:])
    info("=" * 56)
    info(f"{DISPLAY_NAME} · 构建")
    info(f"模块 {GO_MODULE}   版本 {version}")
    info("=" * 56)
    info()

    go, sources = detect_environment()
    ensure_dependencies(go)
    check_format(go, sources, options["fix"])
    static_checks(go)
    run_tests(go, options["skip_tests"])
    if options["check"]:
        info("--check 模式：检查与测试已通过，跳过编译。")
        pause_before_exit()
        return
    build(go, version)

    info("全部步骤完成。")
    pause_before_exit()


if __name__ == "__main__":
    try:
        main()
    except KeyboardInterrupt:
        info()
        info("已取消构建。")
        sys.exit(1)
