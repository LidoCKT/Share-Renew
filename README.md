# Share-Renew

**Share-Renew** 是一个面向 **GigaFile**（`gigafile.nu` / `gigafile.jp`）与 **Transfer.it**（`transfer.it/t/<handle>`）的统一文件分享链接续期工具。

由于这类临时分享平台通常不支持直接延长已有链接的有效期，续期通过「**下载原文件 → 校验完整性 → 重新上传 → 生成新链接**」自动完成。项目采用统一的 `provider.Provider` 接口设计，自动识别链接所属平台，同时提供桌面图形界面（GUI）和命令行（CLI），并为未来跨平台转存预留了扩展能力。

## 设计理念

- **统一入口，按平台适配**：一个工具自动识别 `gigafile.nu/.jp` 与 `transfer.it`，无需记住多套命令或安装多种运行环境。
- **完整保留原始结构与信息**：GigaFile 保留原始文件名（不叠加序号前缀）；Transfer.it 保留文件夹层级（含空目录）、原标题与原留言，且不自动继承旧密码。
- **稳健优先**：默认开启上传后校验；流式分块上传（低内存占用、单块失败自动重试）；下载与校验自动拦截异常网页响应；失败时保留临时文件，重试直接复用本地缓存。
- **安全与克制**：Transfer.it 默认使用匿名访客模式；登录 MEGA 账号时默认仅保存会话 token，不保存明文密码（仅在用户显式勾选/传参时写入本机 `config.json`）。

## 下载与使用

从 [Releases](../../releases) 下载对应平台的文件：

- **Windows (`win-x64`)**：直接下载裸 `.exe`（无需解压）：`share-renew-gui-win-x64.exe`（图形界面）与 `share-renew-win-x64.exe`（命令行），两者互不依赖。
- **macOS (`arm64` / `amd64`)**：`share-renew-gui-darwin-*.zip`（解压得到 `Share-Renew.app`）与 `share-renew-darwin-*.tar.gz`（命令行）。
- **Linux (`x64` / `arm64`)**：`share-renew-linux-*.tar.gz`（命令行）。

### 桌面图形界面（Windows / macOS）

- **Windows**：双击 `share-renew-gui-win-x64.exe` 即可运行（使用系统自带 Edge WebView2）。默认临时目录位于 `.exe` 同级的 `share-renew-temp`。
- **macOS**：解压 `share-renew-gui-darwin-*.zip` 得到 `Share-Renew.app`。应用使用免费本地 ad-hoc 签名（未经过 Apple 公证），首次打开若被 Gatekeeper 拦截：
  - **macOS 15 / 26**：双击后点「完成」→ 打开「系统设置 → 隐私与安全性」→ 向下找到 `Share-Renew` → 点击「仍要打开」；
  - 或执行命令移除隔离属性后直接打开：
    ```bash
    xattr -cr Share-Renew.app
    ```
  - 默认临时目录位于 `~/Library/Caches/Share-Renew/share-renew-temp`（位于 `.app` 包外部，Time Machine 会自动跳过）。

界面说明：

- **续期任务**：自动识别剪贴板或粘贴的链接，自动加载保存期限（GigaFile 实时获取官网支持范围并默认选最大值；Transfer.it 访客支持 `7 / 30 / 90` 天，MEGA 账号支持 `180 / 365 / 服务端默认`）。Transfer.it 的「新标题 / 新密码 / 新留言」默认折叠，填写后收起会提示已修改项数。
- **历史记录**：支持按平台筛选、搜索与一键复制。
- **MEGA 账号**：仅在需要 Transfer.it 更长有效期时使用，支持二步验证（MFA）。
- **默认设置**：集中配置代理地址（支持 `socks5h` / `socks5` / `http` / `https`，省略协议头默认 `socks5h://`）、超时、Transfer.it 预打包 ZIP Range 加速、临时下载目录（支持一键「打开目录」）、外观主题，以及可折叠的 **GigaFile 高级传输参数**（默认 `10 MB` 分块 × `8` 并发）。

### 命令行（CLI）

```bash
# GigaFile 续期（默认官网最大有效期，10MB 分块 × 8 并发）
share-renew https://43.gigafile.nu/0728-610a4859b0c79df2ea7a0de11b1c9471

# 自定义 GigaFile 分块大小与并发数
share-renew https://43.gigafile.nu/... --chunk-size 20MB --workers 12

# Transfer.it 续期（原密码解密 + 设置新密码 + 保留标题留言）
share-renew https://transfer.it/t/AbCdEfGhIjKl -k oldpass --new-password newpass --expire 90

# 使用代理与自定义临时目录
share-renew https://... --proxy socks5h://127.0.0.1:1080 --temp-dir D:\tmp

# MEGA 账号管理（默认仅保存会话 token）
share-renew account login --email me@example.com
share-renew account status
share-renew account logout

# 使用已登录的 MEGA 账号续期 Transfer.it
share-renew https://transfer.it/t/AbCdEfGhIjKl --account --expire 365

# 以 JSON 格式输出结果（适合脚本调用，过程日志输出到 stderr）
share-renew https://43.gigafile.nu/... --json

# 查看完整参数说明
share-renew --help
```

## 致谢与协议参考

- GigaFile 逻辑演进自 [LidoCKT/gfile-renew](https://github.com/LidoCKT/gfile-renew) 与 [fireattack/gfile](https://github.com/fireattack/gfile)。
- Transfer.it 协议依据公开文档独立实现，参考了 [feelmypain/transferit-cli](https://github.com/feelmypain/transferit-cli) 的 `API.md` 与 [viperadnan-git/transferit-py](https://github.com/viperadnan-git/transferit-py) 的 `docs/REVERSE_ENGINEERING.md`（MIT）。

## 开源协议

本项目采用 [MIT License](LICENSE) 开源。
