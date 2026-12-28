# Share-Renew

**Share-Renew** 是一个使用 Go 语言编写的统一文件分享链接续期工具，自动识别并支持以下两个平台：

- **GigaFile**（`gigafile.nu` / `gigafile.jp`）
- **Transfer.it**（`transfer.it/t/<handle>`）

首期实现**同平台续期**（`gigafile → gigafile`、`transfer.it → transfer.it`），并在底层通过统一的 `provider.Provider` 接口预留了未来**跨平台转存**的能力。

## 致谢与协议参考

- GigaFile 逻辑演进自 [LidoCKT/gfile-renew](https://github.com/LidoCKT/gfile-renew) 与 [fireattack/gfile](https://github.com/fireattack/gfile)（3.3.2 域名/Cookie 处理）。
- Transfer.it 协议依据公开文档独立净室实现（clean-room Go），参考了 [feelmypain/transferit-cli](https://github.com/feelmypain/transferit-cli) 的 `API.md` 与 [viperadnan-git/transferit-py](https://github.com/viperadnan-git/transferit-py) 的 `docs/REVERSE_ENGINEERING.md`（MIT）。

## 功能特性

### 通用能力
- **统一单工具**：CLI（`share-renew`）与 Wails v2 GUI（`share-renew-gui`）自动识别链接所属平台。
- **跨平台分发**：
  - `win-x64`：裸文件 `share-renew-win-x64.exe`（CLI）与 `share-renew-gui-win-x64.exe`（Wails WebView2 GUI），两者完全独立，下载即用。
  - `linux-x64` / `linux-arm64`：`.tar.gz` 压缩包（CLI，静态链接并保留 `+x` 权限）。
  - `darwin-arm64` / `darwin-amd64`：CLI `.tar.gz` 与 Wails WKWebView GUI `.zip`（内含 `Share-Renew.app`）。
- **代理全协议支持**：内置 `socks5h`、`socks5`、`socks4a`、`socks4`、`http`、`https`（省略协议头默认 `socks5h://`），留空时自动尊重环境变量 `HTTP_PROXY` / `HTTPS_PROXY` / `ALL_PROXY`。
- **完整校验与断点复用**：默认开启上传后校验；失败保留临时文件，重试时复用已下载完整的本地文件，无需重复拉取大文件。
- **GUI 设置集中与交互优化**：代理地址、超时（秒）与 Transfer.it 预打包 ZIP Range 优先选项统一位于「默认设置」标签页，配置代理后顶栏显示代理状态徽标（点击可跳转修改）；Transfer.it 附加元数据字段（新标题 / 新密码 / 新留言）支持折叠，折叠且已填写时显示「已修改 N 项」徽标。

### GigaFile
- 动态从官网 `gf_meter.js` 获取实时保存期限（去除 JS 注释，失败回退 `5/7/14/30/60/100/150` 天），`--help` 短超时实时展示。
- 保留原域名与重定向后 `r.url` Cookie 一致性；多文件按独立子目录隔离并保留真实原始文件名（不叠加 `01_` 前缀）。
- 10 MB 分块 / 4 并发上传，严格按序完成收尾（最后 1 字节保序屏障），避免高速线路下服务端丢块。
- 下载、探测与校验均检查 `Content-Type` / `Content-Disposition`，自动拒绝 HTTP 200 HTML 错误页（如密码错误、链接过期、触发限流）以及同时缺少 `Content-Length` 与 `Content-Disposition` 的异常响应。
- 仅读新链接 `Content-Length` 响应头校验完整性，支持 `matomete` 打包或独立链接。

### Transfer.it
- **匿名 `xi` peek**：无需密码即可提前预览原标题、原留言、文件数量、大小、是否加密及预打包 ZIP 状态。
- **访客 + MEGA 账号双模式**：默认匿名访客会话（免登录，有效期 `7/30/90` 天）；支持 MEGA 账号登录（`v2` 与 `v1` 老账号 + **MFA**），支持更长有效期（`180/365/0=服务端默认`）。
- **安全凭据策略**：默认仅保存 MEGA `session token`，**不保存明文密码**；仅在用户显式勾选或传入 `--save-account-password` 时写入本机 `config.json`（POSIX 权限 `0600`）。
- **元数据与结构保留**：自动保留原标题、原留言与完整文件夹层级（含空文件夹）；**不自动继承旧密码**，可覆盖新标题/留言/密码/有效期。
- **下载加速与校验**：支持 `.part` 断点续传、**MEGA CBC-MAC 校验和**验证，以及多文件场景下的**服务端预打包 ZIP Range 快速下载**（失败自动回退逐文件下载）。
- **加密上传与失败清理**：AES-128-CTR 客户端加密，HTTP POST 4 并发 × 2 MiB 分块上传（代理兼容性佳），节点故障自动切换存储服务器；取消或失败时调用 `xd` 清理未完成容器。

## 使用说明

### 桌面图形界面（Windows / macOS）

- **Windows**：直接双击 `share-renew-gui-win-x64.exe`（基于系统自带 Edge WebView2，无需额外安装运行库）；默认临时下载目录位于 `.exe` 同级的 `share-renew-temp`。
- **macOS**：解压 `share-renew-gui-darwin-*.zip` 获取 `Share-Renew.app`。应用采用免费的本地 ad-hoc 签名（`codesign --force --deep --sign -`），未经过 Apple 公证——Apple Silicon 上不会报错「已损坏」，但首次打开仍会被 Gatekeeper 提示未验证开发者：
  - **macOS 15 / 26**：首次双击 → 点击「完成」→ 打开「系统设置 → 隐私与安全性」→ 向下滚动找到 `Share-Renew` → 点击「仍要打开」；
  - 或在终端移除隔离属性后直接打开：
    ```bash
    xattr -cr Share-Renew.app
    ```
  - 默认临时下载目录为 `~/Library/Caches/Share-Renew/share-renew-temp`（位于 `.app` 包外部，Time Machine 会自动跳过）。
- **目录直达**：「默认设置」标签页提供「打开目录」按钮，可一键打开当前临时下载目录。

### 命令行（CLI）

```bash
# GigaFile 续期（自动取官网当前最大有效期）
share-renew https://43.gigafile.nu/0728-610a4859b0c79df2ea7a0de11b1c9471

# Transfer.it 匿名续期（带原密码解密 + 设新密码 + 保留标题留言）
share-renew https://transfer.it/t/AbCdEfGhIjKl -k oldpass --new-password newpass --expire 90

# 走 SOCKS5h 代理 + 自定义临时目录
share-renew https://... --proxy socks5h://127.0.0.1:1080 --temp-dir D:\tmp

# MEGA 账号管理（仅保存会话，不保存密码）
share-renew account login --email me@example.com
share-renew account status
share-renew account logout

# 使用已登录 MEGA 账号续期 Transfer.it
share-renew https://transfer.it/t/AbCdEfGhIjKl --account --expire 365

# 查看完整帮助（--help 会短超时获取 GigaFile 实时有效期）
share-renew --help
```

## 从源码编译

需要 Go 1.26 或更高版本：

```bash
# 运行全部单元测试（含 -race 竞态检查，无需联网）
go test -v -race ./...

# Windows x64 (CLI + Wails v2 WebView2 GUI)
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -trimpath -ldflags "-s -w" -o share-renew-win-x64.exe ./cmd/share-renew
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -trimpath -tags "desktop,production" -ldflags "-s -w -H=windowsgui" -o share-renew-gui-win-x64.exe ./cmd/share-renew-gui

# Linux x64 / arm64 (CLI)
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags "-s -w" -o share-renew ./cmd/share-renew
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -ldflags "-s -w" -o share-renew ./cmd/share-renew
```

## 开源协议

本项目采用 [MIT License](LICENSE) 开源。
