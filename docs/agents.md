---
title: Coding Agents
description: Teach Claude Code, Codex and other agents to run work beside themselves and report their progress in Kova.
---

# Coding Agents

Agents running in Kova can use the `kova` command like you do: start a dev server in a pane below them, hand a review to a second agent, wait for tests, and tell you when they're blocked.

## Install the skill

```sh
kova skill setup
```

This installs two things:

- A **skill** that teaches agents the CLI. Claude Code reads it from `~/.claude/skills/kova`, CodeBuddy Code from `~/.codebuddy/skills/kova`, and Codex, OpenCode and other agents from `~/.agents/skills/kova`.
- A **hook** that runs as an agent starts a session. It tells the agent which Kova session and pane it's in, so it doesn't spend time finding out, and tells it to leave a session you named alone. It also tells Kova the agent's own session, so that after kovad restarts, as after a reboot, the agent [picks up its conversation](./sessions.md#kovad).

The hook goes where each agent looks for one, for the agents you have installed:

| Agent          | Where the hook goes                                   |
| -------------- | ----------------------------------------------------- |
| Claude Code    | A `SessionStart` hook in `~/.claude/settings.json`    |
| CodeBuddy Code | A `SessionStart` hook in `~/.codebuddy/settings.json` |
| Codex          | A `SessionStart` hook in `~/.codex/hooks.json`        |
| Pi             | An extension, `~/.pi/agent/extensions/kova.ts`        |
| OMP            | An extension, `~/.omp/agent/extensions/kova.ts`       |
| PiG            | An extension, `~/.pig/agent/extensions/kova.ts`       |
| OpenCode       | A plugin, `~/.config/opencode/plugins/kova`           |

Kova follows `CLAUDE_CONFIG_DIR`, `CODEBUDDY_CONFIG_DIR`, `CODEX_HOME`, `PI_CODING_AGENT_DIR`, `PI_CONFIG_DIR`, `PIG_CODING_AGENT_DIR`, `PIG_HOME` and `XDG_CONFIG_HOME` when they move an agent's files, and leaves the rest of each settings file as it was.

Pass `--agent` with `claude`, `codebuddy`, `codex`, `pi`, `omp`, `pig`, `opencode` or `agents` to set up one agent only. Setup is once: the skill is a link to Kova's own copy, which follows Kova as it updates, and Kova keeps the Pi, OMP, PiG and OpenCode plugins current too. `kova skill status` tells you whether each part is current.

```sh
kova skill status    # what's installed, and whether it's current
kova skill show      # print the skill
kova skill remove    # uninstall the skill and the hooks
```

The hook works only in agent sessions started after setup, and agents may ask first:

- **Claude Code** runs hooks only in folders you trust.
- **Codex** asks you to approve a new hook: approve Kova's with `/hooks`.
- **OpenCode** loads plugins as its background service starts: run `opencode service restart` once, when no session is busy.

OpenCode runs an agent's commands in its background service rather than in the pane, so they don't have `KOVA_SESSION` and `KOVA_PANE`. Kova tells the agent its pane instead, for it to name as the target. For the same reason, `kova report` from an OpenCode agent doesn't reach its pane.

Outside Kova, the hook does nothing.

## What agents can do

Run something beside themselves:

```sh
kova split --down -- npm run dev
kova new -n review -- claude
```

Drive it and read the result:

```sh
kova prompt review "review the changes in src/auth"
kova wait tests --for idle,error --timeout 10m
kova read tests -n 60
```

Run tests beside themselves and read what failed:

```sh
pane=$(kova split --down -- go test ./...)
kova wait "$pane" --exit || kova read "$pane" -n 80
```

Tell you what's going on:

```sh
kova report working "Migrating the database" --progress 40
kova report blocked "Approve the production deploy?"
kova report done "Deployed to staging"
```

A `blocked` report turns the session to *waiting* and notifies you, so agents should use it only when they can't continue without you.

## Remote Control

With **Remote Control** on (the default, in **Settings › Agents**), agents can also drive the app itself: show a session with `kova focus`, run menu actions with `kova do`, or drive a browser pane with `kova browser`. Turn it off with `remote-control = false` to keep agents to their own sessions.

## Environment

Every pane gets:

| Variable       | Value                          |
| -------------- | ------------------------------ |
| `KOVA_SESSION` | The id of the pane's session   |
| `KOVA_PANE`    | The id of the pane             |

Check `$KOVA_PANE` to tell whether a script runs inside Kova.
