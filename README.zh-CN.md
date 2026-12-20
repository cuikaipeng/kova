<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="resources/icon-dark.png" />
    <source media="(prefers-color-scheme: light)" srcset="resources/icon.png" />
    <img src="resources/icon.png" width="96" height="96" alt="Kova icon" />
  </picture>
</p>

<h1 align="center">Kova</h1>

<p align="center">
  面向开发者与 AI 编程智能体的原生终端、SSH 服务器管理与 SFTP 客户端，支持 macOS、Windows 与 Linux。
</p>

<p align="center">
  <a href="https://github.com/cuikaipeng/kova/releases/latest">最新版本下载</a> ·
  <a href="docs/zh/index.md">中文文档</a> ·
  <a href="CHANGELOG.md">更新日志</a> ·
  <a href="README.md">English</a> | <strong>简体中文</strong>
</p>

<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/images/kova-dark.png" />
    <source media="(prefers-color-scheme: light)" srcset="docs/images/kova-light.png" />
    <img src="docs/images/kova-light.png" alt="Kova — 原生终端、SSH 管理与 SFTP 客户端" width="100%" />
  </picture>
</p>

---

**Kova** 基于 [Kero](https://github.com/egoist/kero) 二次开发，在保留 Kero 原生 Ghostty 渲染与 AI 智能体多会话管理能力的基础上，深度集成了**纯 Go 内置 SSH 客户端、系统钥匙串自动登录、多级跳板机与一体化 SFTP 文件浏览器**，把本地开发/Agent 工作流和日常服务器运维合二为一。

## 核心特性

### 内置 SSH、跳板机与 SFTP
- **SSH 服务器配置管理（纯 Go，零 CGO）。** 在 **设置 › SSH** 中按分组保存服务器配置，可通过快速连接（<kbd>⇧</kbd><kbd>⌘</kbd><kbd>S</kbd> / <kbd>Ctrl</kbd><kbd>Shift</kbd><kbd>S</kbd>）、侧边栏底部入口或命令面板（<kbd>⌘</kbd><kbd>P</kbd>）一键连接，并支持一键导入本机 `~/.ssh/config`。
- **系统钥匙串自动登录。** 密码与私钥口令安全存放在操作系统原生钥匙串（**macOS 钥匙串**、**Windows 凭据管理器**、**Linux Secret Service** 及加密文件回退），绝不以明文写入 `ssh.toml`。支持自动、密码、私钥文件及本地 SSH Agent 认证（含 `ForwardAgent`）。
- **多级跳板机（Jump Host）。** 可直接选择任意已保存的 SSH 配置作为跳板机串联登录（支持最多 8 级及环路检测），无需手写繁琐的 `ProxyCommand`。
- **TOFU 主机密钥校验与安全恢复。** 首次连接未知主机时弹出指纹确认并写入 `~/.ssh/known_hosts`，密钥不匹配时拒绝连接防止中间人攻击；重启应用后保留 SSH 标签页与历史输出，但不会静默自动重连，需要时按 <kbd>⌘</kbd><kbd>⇧</kbd><kbd>R</kbd> 手动重连。
- **一体化 SFTP 文件浏览器。** 在任意 SSH 窗口打开右侧边栏即可复用同一条 SSH 连接管理远程文件：
  - 终端内执行 `cd` 切换目录时，左侧边栏、顶部标题与右侧 SFTP 目录自动实时跟随（支持 OSC 7、OSC 9;9、OSC 0/2 标题及提示符解析）。
  - 支持直接在线编辑远程文件并 <kbd>⌘</kbd><kbd>S</kbd> 保存（带远端变更冲突检测）。
  - 支持文件与**整个文件夹**的上传（工具栏按钮或拖拽）、递归下载，以及新建、重命名与删除远程文件/目录。

### 原生多会话与 AI 智能体终端（继承自 Kero）
- **Ghostty 渲染引擎。** 基于 `libghostty` 原生渲染，直接兼容 Ghostty 的主题、字体与配置项。
- **后台守护进程持久化（`kovad`）。** 退出或重启应用不会中断正在运行的终端与 Claude Code / Codex 等智能体，重新打开即可恢复全部窗口与滚动历史。
- **状态一目了然。** 侧边栏实时展示每个会话处于运行中、等待输入、空闲、错误还是已退出；按 <kbd>⌘</kbd><kbd>J</kbd> 快速跳转到需要你处理的会话。
- **可编程 CLI 与远程主机。** 内置 `kova` 命令行工具可用于创建会话、分屏、发送输入和读取屏幕；也可在远程 Linux / macOS / Windows 机器上安装 `kova-server`，通过 SSH 或 Tailscale 在同一侧边栏管理远程持久化会话，详见 [远程主机文档](docs/zh/remote.md)。

## 界面预览

| 浅色模式（SSH + SFTP） | 深色模式（SSH + SFTP） |
|---|---|
| ![Kova 浅色模式 SSH 与 SFTP 界面](docs/images/kova-light.png) | ![Kova 深色模式 SSH 与 SFTP 界面](docs/images/kova-dark.png) |

<p align="center">
  <img src="docs/images/kova-ssh-quick-connect.png" alt="Kova SSH 快速连接弹窗" width="100%" />
  <br />
  <sub>SSH 快速连接弹窗（<kbd>⇧</kbd><kbd>⌘</kbd><kbd>S</kbd>），支持服务器分组与多级跳板机链路</sub>
</p>

## 安装

### 桌面客户端

前往 [Releases 页面](https://github.com/cuikaipeng/kova/releases/latest) 下载对应系统的安装包：

| 平台 | 安装包 |
|---|---|
| **macOS** | `kova-*-macos-arm64.dmg`（Apple Silicon）· `kova-*-macos-amd64.dmg`（Intel） |
| **Windows** | `kova-*-windows-amd64-setup.exe`（x64）· `kova-*-windows-arm64-setup.exe`（ARM64） |
| **Linux** | `kova-*-linux-{amd64,arm64}.deb` · `kova-*-linux-{x86_64,aarch64}.rpm` |

或使用一键安装脚本：

```sh
# macOS / Linux
curl -fsSL https://github.com/cuikaipeng/kova/releases/latest/download/install.sh | sh
```

```powershell
# Windows (PowerShell)
irm https://github.com/cuikaipeng/kova/releases/latest/download/install.ps1 | iex
```

> [!NOTE]
> **macOS 首次打开提示：** 当前 macOS 版本采用本地临时签名（未经 Apple 开发者证书公证）。首次将 **Kova.app** 拖入 `/Applications` 后，若系统提示“已损坏”或无法验证开发者，在终端执行一次以下命令即可正常打开：
> ```sh
> xattr -cr /Applications/Kova.app
> ```

安装后可在菜单栏选择 **Kova › 安装命令行工具…** 将 `kova` 加入 `PATH`：

```sh
kova new -n fix-login -- claude
```

### 远程主机服务端（`kova-server`）

如需在远程 Linux 服务器、Mac 或 Windows 电脑上运行持久化会话并在本地 Kova 中管理，可在目标机器安装服务端并在 **设置 › 主机** 中添加：

```sh
# Linux / macOS
curl -fsSL https://github.com/cuikaipeng/kova/releases/latest/download/install-server.sh | sh
```

```powershell
# Windows (PowerShell)
irm https://github.com/cuikaipeng/kova/releases/latest/download/install-server.ps1 | iex
```

## 常用快捷键

| 操作 | macOS | Windows / Linux |
|---|---|---|
| SSH 服务器（快速连接） | <kbd>⇧</kbd><kbd>⌘</kbd><kbd>S</kbd> | <kbd>Ctrl</kbd><kbd>Shift</kbd><kbd>S</kbd> |
| 新建本地会话 | <kbd>⌘</kbd><kbd>T</kbd> | <kbd>Ctrl</kbd><kbd>Shift</kbd><kbd>T</kbd> |
| 命令面板 / 切换会话 | <kbd>⌘</kbd><kbd>P</kbd> | <kbd>Ctrl</kbd><kbd>Shift</kbd><kbd>P</kbd> |
| 跳到需要关注的会话 | <kbd>⌘</kbd><kbd>J</kbd> | <kbd>Ctrl</kbd><kbd>Shift</kbd><kbd>J</kbd> |
| 切换文件 / SFTP 侧边栏 | <kbd>⌥</kbd><kbd>⌘</kbd><kbd>E</kbd> | <kbd>Ctrl</kbd><kbd>Shift</kbd><kbd>E</kbd> |
| 向右分屏 / 向下分屏 | <kbd>⌘</kbd><kbd>D</kbd> / <kbd>⇧</kbd><kbd>⌘</kbd><kbd>D</kbd> | <kbd>Alt</kbd><kbd>Shift</kbd><kbd>=</kbd> / <kbd>Alt</kbd><kbd>Shift</kbd><kbd>-</kbd> |
| 重启 / 重连当前窗格 | <kbd>⇧</kbd><kbd>⌘</kbd><kbd>R</kbd> | <kbd>Ctrl</kbd><kbd>Shift</kbd><kbd>R</kbd> |
| 打开设置 | <kbd>⌘</kbd><kbd>,</kbd> | <kbd>Ctrl</kbd><kbd>,</kbd> |

## 配置与数据隔离

Kova 使用完全独立的应用标识（`app.kova`）、后台守护进程（`kovad`）、CLI（`kova`）与配置目录，可与原版 Kero 并存且互不干扰：

- **应用配置**：`~/.config/kova/config`（可通过 `$KOVA_CONFIG` 覆盖）
- **SSH 服务器列表**：`~/.config/kova/ssh.toml`（仅存元数据，不含明文密码）
- **SSH 密码 / 私钥口令**：系统钥匙串（命名空间 `app.kova.ssh`）
- **主机指纹**：`~/.ssh/known_hosts`

更多说明请查看 [完整文档](docs/zh/index.md)。

## 本地开发

需要 Go 1.27+：

```sh
# 启动开发模式（使用独立的 kova-dev 配置与橙色开发图标）
go tool mygo dev

# 运行测试（纯 Go，零 CGO）
CGO_ENABLED=0 go test ./...
```

## 致谢与参考

- [**Kero**](https://github.com/egoist/kero)：本项目 Fork 自 EGOIST 的原生 AI 智能体终端 Kero。
- [**MyGo**](https://github.com/egoist/mygo) 与 [**Ghostty**](https://ghostty.org)：原生 Go UI 框架与 `libghostty` 终端引擎。
- [**Rex**](https://www.superlogical.com/rex/docs/installation)：Mitchell Hashimoto 打造的原生终端与会话复用器。
- [**Herdr**](https://github.com/herdrdev/herdr)：支持状态检测的多智能体终端复用器。

## 许可证

[MIT](LICENSE)
