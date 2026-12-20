<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="resources/icon-dark.png" />
    <source media="(prefers-color-scheme: light)" srcset="resources/icon.png" />
    <img src="resources/icon.png" width="96" height="96" alt="Kova icon" />
  </picture>
</p>

<h1 align="center">Kova</h1>

<p align="center">
  A native terminal, SSH manager, and SFTP client for developers and coding agents — on macOS, Windows, and Linux.
</p>

<p align="center">
  <a href="https://github.com/cuikaipeng/kova/releases/latest">Latest Release</a> ·
  <a href="docs/index.md">Docs</a> ·
  <a href="CHANGELOG.md">Changelog</a> ·
  <strong>English</strong> | <a href="README.zh-CN.md">简体中文</a>
</p>

<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/images/kova-dark.png" />
    <source media="(prefers-color-scheme: light)" srcset="docs/images/kova-light.png" />
    <img src="docs/images/kova-light.png" alt="Kova — Native Terminal, SSH Manager & SFTP Client" width="100%" />
  </picture>
</p>

---

**Kova** is forked from [Kero](https://github.com/egoist/kero) and extends its native Ghostty-powered terminal with a **built-in pure-Go SSH client, OS keychain auto-login, multi-hop Jump Hosts, and an integrated SFTP file browser** — combining local agent workflows and daily remote server management in one fast, lightweight native app.

## Features

### Built-in SSH, Jump Hosts & SFTP
- **SSH Server Manager (pure Go, zero CGO).** Save and organize SSH servers by group in **Settings › SSH**, connect in a keystroke from Quick Connect (<kbd>⇧</kbd><kbd>⌘</kbd><kbd>S</kbd> / <kbd>Ctrl</kbd><kbd>Shift</kbd><kbd>S</kbd>), the sidebar footer, or Command Palette (<kbd>⌘</kbd><kbd>P</kbd>), and import existing hosts from `~/.ssh/config` in one click.
- **OS Keychain Auto-Login.** Passwords and private-key passphrases are stored securely in the system keychain (**macOS Keychain**, **Windows Credential Manager**, or **Linux Secret Service** with encrypted fallback) — never written in plaintext to `ssh.toml`. Supports Auto, Password, Private Key, and local SSH Agent authentication (`ForwardAgent` included).
- **Multi-Hop Jump Hosts.** Chain any saved SSH profile as a bastion/jump host (up to 8 hops, with cycle detection) directly in profile settings.
- **TOFU Host Key Verification & Safe Restore.** Unknown host fingerprints prompt for Trust-On-First-Use confirmation into `~/.ssh/known_hosts`, and mismatched keys are blocked. After app restarts, SSH tabs and scrollback are preserved without silently auto-reconnecting — reconnect on demand with <kbd>⌘</kbd><kbd>⇧</kbd><kbd>R</kbd>.
- **Integrated SFTP File Browser.** Open the right sidebar on any SSH pane to browse remote files over the same multiplexed SSH connection:
  - Automatically follows your terminal `cd` working directory (OSC 7, OSC 9;9, OSC 0/2 titles, and prompt fallback) across the sidebar, header, and SFTP panel.
  - Edit remote files inline with <kbd>⌘</kbd><kbd>S</kbd> (with remote change conflict detection).
  - Upload files and entire folders (via toolbar buttons or drag-and-drop), download files/folders recursively, and create, rename, or delete remote entries.

### Native Agent Terminal (from Kero)
- **Ghostty under the hood.** Terminals render natively with `libghostty`, supporting Ghostty themes, fonts, and config keys.
- **Sessions outlive the window.** Sessions run inside `kovad`, a lightweight background daemon, so quitting Kova leaves shells and coding agents running.
- **Agent status at a glance.** The sidebar tracks whether each pane is working, waiting, idle, error, or exited. Press <kbd>⌘</kbd><kbd>J</kbd> to jump straight to the next session that needs your attention.
- **Scriptable CLI & Remote Hosts.** Use the `kova` CLI to create sessions, split panes, send input, and read screens — or install `kova-server` on remote machines to manage their sessions over SSH or Tailscale. See [Remote Hosts](docs/remote.md).

## Screenshots

| Light Mode (SSH + SFTP) | Dark Mode (SSH + SFTP) |
|---|---|
| ![Kova Light Mode with SSH and SFTP](docs/images/kova-light.png) | ![Kova Dark Mode with SSH and SFTP](docs/images/kova-dark.png) |

<p align="center">
  <img src="docs/images/kova-ssh-quick-connect.png" alt="Kova SSH Quick Connect" width="100%" />
  <br />
  <sub>SSH Quick Connect (<kbd>⇧</kbd><kbd>⌘</kbd><kbd>S</kbd>) with grouped profiles and multi-hop Jump Host chains</sub>
</p>

## Install

### Desktop App

Download the installer for your platform from the [Releases page](https://github.com/cuikaipeng/kova/releases/latest):

| Platform | Installers |
|---|---|
| **macOS** | `kova-*-macos-arm64.dmg` (Apple Silicon) · `kova-*-macos-amd64.dmg` (Intel) |
| **Windows** | `kova-*-windows-amd64-setup.exe` (x64) · `kova-*-windows-arm64-setup.exe` (ARM64) |
| **Linux** | `kova-*-linux-{amd64,arm64}.deb` · `kova-*-linux-{x86_64,aarch64}.rpm` |

Or install via command line:

```sh
# macOS / Linux
curl -fsSL https://github.com/cuikaipeng/kova/releases/latest/download/install.sh | sh
```

```powershell
# Windows (PowerShell)
irm https://github.com/cuikaipeng/kova/releases/latest/download/install.ps1 | iex
```

> [!NOTE]
> **macOS Gatekeeper:** Kova macOS builds are ad-hoc signed (not notarized with an Apple Developer certificate). On first install, drag **Kova.app** to `/Applications` and run once before launching:
> ```sh
> xattr -cr /Applications/Kova.app
> ```

After installing, choose **Kova › Install Command Line Tool…** to put `kova` on your `PATH`:

```sh
kova new -n fix-login -- claude
```

### Remote Host Server (`kova-server`)

To monitor and run persistent sessions on a remote Linux server, Mac, or Windows PC, install `kova-server` on the remote host and add it under **Settings › Hosts**:

```sh
# Linux / macOS
curl -fsSL https://github.com/cuikaipeng/kova/releases/latest/download/install-server.sh | sh
```

```powershell
# Windows (PowerShell)
irm https://github.com/cuikaipeng/kova/releases/latest/download/install-server.ps1 | iex
```

## Key Shortcuts

| Action | macOS | Windows / Linux |
|---|---|---|
| SSH Servers (Quick Connect) | <kbd>⇧</kbd><kbd>⌘</kbd><kbd>S</kbd> | <kbd>Ctrl</kbd><kbd>Shift</kbd><kbd>S</kbd> |
| New Local Session | <kbd>⌘</kbd><kbd>T</kbd> | <kbd>Ctrl</kbd><kbd>Shift</kbd><kbd>T</kbd> |
| Command Palette / Go to Session | <kbd>⌘</kbd><kbd>P</kbd> | <kbd>Ctrl</kbd><kbd>Shift</kbd><kbd>P</kbd> |
| Jump to Session Needing You | <kbd>⌘</kbd><kbd>J</kbd> | <kbd>Ctrl</kbd><kbd>Shift</kbd><kbd>J</kbd> |
| Toggle Files / SFTP Panel | <kbd>⌥</kbd><kbd>⌘</kbd><kbd>E</kbd> | <kbd>Ctrl</kbd><kbd>Shift</kbd><kbd>E</kbd> |
| Split Right / Split Down | <kbd>⌘</kbd><kbd>D</kbd> / <kbd>⇧</kbd><kbd>⌘</kbd><kbd>D</kbd> | <kbd>Alt</kbd><kbd>Shift</kbd><kbd>=</kbd> / <kbd>Alt</kbd><kbd>Shift</kbd><kbd>-</kbd> |
| Restart / Reconnect Pane | <kbd>⇧</kbd><kbd>⌘</kbd><kbd>R</kbd> | <kbd>Ctrl</kbd><kbd>Shift</kbd><kbd>R</kbd> |
| Settings | <kbd>⌘</kbd><kbd>,</kbd> | <kbd>Ctrl</kbd><kbd>,</kbd> |

## Configuration & Data Isolation

Kova uses its own bundle identity (`app.kova`), daemon (`kovad`), CLI (`kova`), and config directories, so it runs completely isolated alongside Kero:

- **App settings:** `~/.config/kova/config` (override with `$KOVA_CONFIG`)
- **SSH profiles:** `~/.config/kova/ssh.toml` (metadata only — no plaintext secrets)
- **SSH credentials:** OS Keychain under namespace `app.kova.ssh`
- **Host keys:** `~/.ssh/known_hosts`

See the [docs](docs/index.md) for full documentation.

## Development

Requires Go 1.27+:

```sh
# Run in development mode (uses isolated kova-dev config & dev icon)
go tool mygo dev

# Run tests (pure Go, zero CGO)
CGO_ENABLED=0 go test ./...
```

## Credits & Prior Art

- [**Kero**](https://github.com/egoist/kero): upstream native terminal for coding agents by EGOIST, from which Kova is forked.
- [**MyGo**](https://github.com/egoist/mygo) & [**Ghostty**](https://ghostty.org): native Go UI framework and `libghostty` terminal engine.
- [**Rex**](https://www.superlogical.com/rex/docs/installation): Mitchell Hashimoto's native terminal and multiplexer with persistent server sessions and a scriptable CLI.
- [**Herdr**](https://github.com/herdrdev/herdr): terminal multiplexer for running multiple coding agents with status detection.

## License

[MIT](LICENSE)
