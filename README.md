# ai-config-backup

AI 各种 IDE 设置备份工具，基于 Go 1.27 和 MyGo 开发。

## 构建

```powershell
python build.py 0.2.2
```

也可以设置环境变量 `AI_CONFIG_VERSION` 指定版本号。构建输出在 `bin/`：

- `ai-config-backup.exe`：主程序
- `ai-config-backup.exe.sha256`：更新校验文件

## 发布与自动更新

「关于」页会从 GitCode 发行版检查新版本。发现更新后下载到系统临时目录，校验 SHA256 通过才会关闭当前程序、覆盖 exe 并重启。

发布新版本时：

1. 用 `python build.py <版本号>` 构建，版本号会写入 exe。
2. 在 GitCode 创建 tag 为 `v<版本号>` 的发行版。
3. 上传 `bin/ai-config-backup.exe`。GitCode 会为附件记录 `sha256` digest，客户端直接使用它校验；也可以额外上传 `bin/ai-config-backup.exe.sha256` 作为旧接口的兜底。

发行版既没有 digest 也没有 `.sha256` 时，客户端会拒绝自动更新。
