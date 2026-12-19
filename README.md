# Kova

A native terminal & SSH/SFTP client for developers and coding agents, on macOS, Windows and Linux (forked from [Kero](https://github.com/egoist/kero)).

Run Claude Code, Codex, dev servers, or built-in SSH sessions each in its own session. Kova groups sessions by project in a sidebar that shows which are working, which need you and which are done.

- **Built-in SSH, Jump Hosts & SFTP.** Save SSH server profiles with OS keychain password/passphrase auto-login, multi-hop Jump Host (bastion) chaining, `~/.ssh/config` import, TOFU host key verification, and an integrated SFTP file browser with inline editing and upload/download.
- **Sessions outlive the window.** They run in `kovad`, a small daemon, so quitting Kova leaves them running. Reopen it and every pane and its scrollback is back.
- **Status at a glance.** Each pane is working, waiting, idle, error or exited. <kbd>⌘</kbd> <kbd>J</kbd> jumps to the one that needs you, and Kova notifies you when an agent finishes, fails or is blocked.
- **A CLI agents can drive.** `kova` starts sessions, splits panes, types into them, waits on them and reads their screens.
- **Remote hosts.** Run agents on a Linux box, a cloud VM, a Mac, a Windows PC or WSL and see them in the same sidebar, over SSH or Tailscale. They keep running when your laptop sleeps. See [Remote Hosts](docs/remote.md).
- **Ghostty under the hood.** Terminals render with libghostty, so Ghostty themes, fonts and config keys just work.

## Install

Download Kova from the [releases page](https://github.com/cuikaipeng/kova/releases), then choose **Kova › Install Command Line Tool…** to put `kova` on your `PATH`.

> [!NOTE]
> **macOS:** Kova releases are ad-hoc signed (not Apple-notarized). If macOS warns that the app is damaged or cannot be verified on first launch, drag **Kova.app** to `/Applications` and run:
> ```sh
> xattr -cr /Applications/Kova.app
> ```

```sh
kova new -n fix-login -- claude
```

To run sessions on a Linux server, a Mac or a Windows PC, install the server build there, then add the machine in **Settings › Hosts**:

```sh
curl -fsSL https://github.com/cuikaipeng/kova/releases/latest/download/install-server.sh | sh
```

On Windows, in PowerShell:

```powershell
irm https://github.com/cuikaipeng/kova/releases/latest/download/install-server.ps1 | iex
```

See the [docs](docs/index.md) for more.

## Credits & Prior art

- [**Kero**](https://github.com/egoist/kero): upstream native terminal for coding agents by EGOIST, from which Kova is forked.
- [**Rex**](https://www.superlogical.com/rex/docs/installation): Mitchell Hashimoto's terminal and multiplexer in one native app, with sessions that persist through a server and a scriptable CLI.
- [**Herdr**](https://github.com/herdrdev/herdr): a terminal multiplexer for running many coding agents in one terminal, with agent status detection.

## License

MIT
