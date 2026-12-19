<p align="left">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="assets/logo/logo-white.svg">
    <source media="(prefers-color-scheme: light)" srcset="assets/logo/logo-full.svg">
    <img src="assets/logo/logo-full.svg" alt="Head &amp; Shoulder" height="56">
  </picture>
</p>

# head_and_shoulder

Watch any coding agent work and talk to it in real time via the `hs` CLI. A cross-platform, pure-Go terminal UI for Claude Code, Codex, Gemini CLI, opencode, omp, and any other CLI coding agent — with live diffs, text and local-Whisper voice control, a safety gate for destructive instructions, and double-`Esc` emergency stop.

> **Credits & License:** Forked from [bjarneo/shoulder](https://github.com/bjarneo/shoulder) (MIT License; copyright preserved in [LICENSE](LICENSE)). Push-to-talk local Whisper voice control, instant commands, destructive-action safety gate, and double-`Esc` stop are inspired by [walidboulanouar/freefall](https://github.com/walidboulanouar/freefall) (MIT; ideas only — no Freefall code was copied).

---

## Features

- **Agent-agnostic by construction:** Core packages (`router`, `gate`, `voice`, `ui`, `config`, generic watcher) contain zero agent names. Per-agent differences live strictly in session log parsers (`internal/watch`) and data-driven profiles in `config.toml`.
- **Three clear support tiers** shown as badges (`T1`, `T2`, `T3`) in the UI:
  - **Tier 1 (`T1`, Full):** Built-in session log parser + interactive PTY (or Unix `tmux`) control.
  - **Tier 2 (`T2`, Generic):** Any CLI agent started with `hs run -- <command...>`. Captures raw PTY output safely and detects project file changes via filesystem watch + `git diff` (honestly labeled `output + file changes` and `(est.)`).
  - **Tier 3 (`T3`, Watch-only):** Agents started outside `head_and_shoulder` whose logs are parsed read-only (marked `no control`). On Linux/macOS, panes running inside `tmux` can be upgraded to control automatically or via `--tmux-pane`.
- **Mixed fleets in a shared workspace:** Run multiple agents of different kinds together (`A1`..`A9`), see visible file-conflict warnings when two agents touch the same file, or isolate each agent in its own `git worktree` and branch with `--worktrees`.
- **Text & local voice instructions:** Route by tag (`A2, add tests`), by profile name (`aider, fix lint`), or to the focused agent. Instant commands (`stop`, `stop all`, `approve`, `deny`, `focus A3`, `status`) execute locally without any model.
- **Safety gate & emergency stop:** Destructive or irreversible instructions trigger a confirmation prompt with a countdown (default `5s`; timeout = cancel). Press `Esc` twice within 1 second to interrupt every running controllable agent.
- **Strict `--read-only` mode:** Disables all agent control and never opens the microphone — behaves identically to `shoulder`.
- **Cross-platform, pure Go:** Single self-contained binary (no C compiler or cgo required) for Linux (`amd64`, `arm64`), macOS (`amd64`, `arm64`), and Windows (`amd64`).

---

## Install

### Download a release binary
Download the latest prebuilt binary (`hs` / `hs.exe`) and `checksums.txt` from [GitHub Releases](https://github.com/JakeNLelis/head_and_shoulder/releases/latest) (see [CHANGELOG.md](CHANGELOG.md) for release notes):
- `linux/amd64`, `linux/arm64` (`.tar.gz`)
- `darwin/amd64`, `darwin/arm64` (`.tar.gz`)
- `windows/amd64` (`.zip`)

### Install with Go (Go 1.24+)
```bash
go install github.com/JakeNLelis/head_and_shoulder/cmd/hs@latest
```

### Build from source
```bash
git clone https://github.com/JakeNLelis/head_and_shoulder.git
cd head_and_shoulder
go build -trimpath -o hs ./cmd/hs
```

> **Note:** Every dependency is pure Go (no C compiler needed). CI and GoReleaser enforce `CGO_ENABLED=0` automatically for all five release targets.

---

## Quick Start

```bash
# Watch all coding agent sessions in the current git repo (auto-attaches matching tmux panes on Unix)
hs

# Pure watch-only mode (disables all control and microphone, like shoulder)
hs --read-only

# Launch ANY CLI agent inside a PTY (Tier 2 generic watching + full control)
hs run -- aider --no-auto-commits

# Launch a configured profile (Tier 1 or Tier 2)
hs run --profile codex

# Launch multiple agents, each isolated in its own git worktree & branch
hs run --worktrees --profile codex --profile claude

# Launch using a profile's non-interactive resume_command template fallback
hs run --profile codex --resume

# Attach explicitly to an existing tmux pane (Linux/macOS only)
hs --tmux-pane %3

# List configured agent profiles and their verification status
hs run --list

# List audio input devices for voice setup (especially Windows dshow)
hs devices

# Print a one-line status summary (for tmux / status bars)
hs status
```

### TUI Controls (additions on top of shoulder's keymap)

| Key | Action |
|---|---|
| `i` | Open the instruction input bar |
| `v` | Toggle voice recording (`● REC` → `STT…` → routed instruction) |
| `I` | Interrupt the focused controllable agent |
| `Esc` `Esc` (≤1s) | Emergency stop — interrupt **all** running controllable agents |
| `1`–`9` | Focus agent `A1`–`A9` |
| `?` | Show full key help |

---

## Adding Any Open-Source Agent (No Recompilation)

Add a `[agents.<name>]` table to your `config.toml` (path printed by `hs -h`, via `os.UserConfigDir()` or `HS_CONFIG` / `HEAD_AND_SHOULDER_CONFIG`):

```toml
[agents.aider]
command    = "aider"
args       = ["--no-auto-commits"]
log_parser = "none"      # Tier 2: PTY output + filesystem/git file changes
paste      = "raw"       # "bracketed" or "raw"
submit     = "\r"
interrupt  = "\u0003"    # Ctrl+C

[agents.goose]
command    = "goose"
args       = ["session"]
log_parser = "none"
paste      = "raw"
submit     = "\r"
interrupt  = "\u0003"
```

Then run `hs run --profile aider` or `hs run -- aider`.

---

## Per-Agent and Per-OS Support & Verification Matrix

> **Honesty policy:** Default profiles ship with `verified = false` until tested against the real installed CLI binary on that OS. Only items actually compiled, executed, or checked against upstream source/docs are marked verified below.

### Core App & Cross-Platform Status

| Component | Linux (`amd64`/`arm64`) | macOS (`amd64`/`arm64`) | Windows (`amd64`) | Notes |
|---|---|---|---|---|
| `go vet`, `go test`, `CGO_ENABLED=0` build | **Verified** (CI) | **Verified** (CI) | **Verified** (local Win 11 + CI) | All 10 Go packages green |
| PTY / ConPTY (`go-pty v0.2.3`) | **Verified** (CI) | **Verified** (CI) | **Verified** (local Win 11 + CI) | Tested with real fake CLI subprocesses & two distinct profiles (bracketed vs raw, Esc vs Ctrl+C) |
| Tier-2 generic watcher (`fsnotify` + ANSI strip) | **Verified** (CI) | **Verified** (CI) | **Verified** (local Win 11 + CI) | Tested E2E with a real fake CLI writing files and ANSI output |
| Git worktrees (`--worktrees`) & conflict warnings | **Verified** (CI) | **Verified** (CI) | **Verified** (local Win 11 + CI) | Tested with real `git worktree add/list/remove` |
| `TmuxAgent` (`tmux send-keys -l/-H`) | **Unit-tested** (mock runner in CI) | **Unit-tested** (mock runner in CI) | **Excluded by design** | External agents on Windows are watch-only (`T3`) |
| `ResumeAgent` (`{text}` template) | **Unit-tested** (CI) | **Unit-tested** (CI) | **Unit-tested** (local + CI) | Quote-safe argv splitting without shell; `Interrupt`/`Approve` return `ErrUnsupported` |
| Voice STT client (`/v1/audio/transcriptions`) | **Verified** (fake HTTP server) | **Verified** (fake HTTP server) | **Verified** (fake HTTP server) | Live `ffmpeg` hardware capture & live `whisper-server` **unverified** (not installed on test host) |

### Agent Profiles & Vendor Compatibility

| Agent | Tier | Session Log Parser | Default Control Profile (`paste`/`submit`/`interrupt`/`approve`) | Native Windows vs. WSL (per vendor docs) | MCP Support (per vendor docs) |
|---|---|---|---|---|---|
| **Claude Code** (`claude`) | T1 | Inherited from shoulder (unit-tested on synthetic logs) | **Unverified** (`verified = false`) — not installed on test host | Native Windows supported (Git Bash recommended); WSL 2 officially supported | Native (`claude mcp add`, `~/.claude.json`, `.mcp.json`) |
| **Codex** (`codex`) | T1 | Inherited from shoulder (unit-tested on synthetic logs) | **Unverified** (`verified = false`) — not installed on test host | Native Windows supported (AppContainer sandbox); WSL 2 officially documented (WSL 1 unsupported) | Native (`codex mcp add`, `~/.codex/config.toml`) |
| **Gemini CLI** (`gemini`) | T1 | Inherited from shoulder (unit-tested on synthetic logs) | **Unverified** (`verified = false`) — not installed on test host | Native Windows supported (Node.js 18+); WSL 2 often recommended for sandboxing/path parity | Native (`mcpServers` JSON config) |
| **opencode** (`opencode`) | T1 | Inherited from shoulder (unit-tested on synthetic logs) | **Unverified** (`verified = false`) — not installed on test host | Native Windows binaries available; WSL 2 explicitly recommended by docs | Native (`opencode mcp add`, `opencode.json` / `~/.config/opencode/opencode.json`) |
| **omp** (`omp`) | T1 | Inherited from shoulder (unit-tested on synthetic logs) | **Unverified** (`verified = false`) — not installed on test host | **Unverified** | **Unverified** |
| **Goose** (`goose`) | T2 | None (generic PTY + file watch) | **Unverified** against real binary (generic profile) | Native Windows CLI & app supported | Native (core MCP extensions via `goose configure` / `--with-extension`) |
| **Aider** (`aider`) | T2 | None (generic PTY + file watch) | **Unverified** against real binary (generic profile) | Runs via Python/pipx on Windows or WSL (WSL/Git Bash often smoother for shell commands) | Not built into core Aider CLI (requires wrappers or forks) |

### Non-Interactive Resume Templates (`resume_command`)
Built-in profiles leave `resume_command = ""` until you confirm the exact flags against your installed CLI's `--help` output. Per vendor documentation (**not locally verified with `--help`**):
- Claude Code: `claude -p --continue {text}` (or `claude -p --resume <id> {text}`)
- Codex: `codex exec resume --last {text}`
- Gemini CLI: `gemini --resume -p {text}`
- opencode: `opencode run --continue {text}`

After confirming with `<cli> --help`, add `resume_command = "..."` under `[agents.<name>]` in `config.toml` and run `hs run --profile <name> --resume`.

---

## WSL Caveat (Windows)

If your coding agents run **inside WSL 2**, run `head_and_shoulder` **inside the same WSL 2 distribution** (using the Linux binary), not from native Windows PowerShell/CMD. Otherwise, the Linux session log paths (`~/.claude`, `~/.codex`, etc.) and working directories (`/home/...`) will not match Windows paths (`C:\...`).

Conversely, if your agents run natively on Windows, run the native `windows/amd64` `hs.exe` binary.

---

## Voice Setup (`ffmpeg` + Local `whisper.cpp`)

Terminals report key presses but never key releases, so voice uses **toggle recording**: press `v` to start recording (`● REC`), press `v` again to stop and transcribe (`STT…`), or `Esc` to cancel.

### 1. Install `ffmpeg`
- **Linux:** `sudo apt install ffmpeg` (uses PulseAudio `-f pulse -i default`)
- **macOS:** `brew install ffmpeg` (uses AVFoundation `-f avfoundation -i ":0"`)
- **Windows:** `winget install Gyan.FFmpeg` (uses DirectShow `-f dshow -i audio=<device>`)

On **Windows** (or to pick a specific mic on any OS), list your capture devices:
```bash
hs devices
```
Copy the exact device name into `config.toml`:
```toml
[voice]
device = "Microphone (Your Mic Name)"
```

### 2. Run a Local `whisper.cpp` Server (Recommended — Audio Never Leaves Your Machine)
`head_and_shoulder` defaults to `http://127.0.0.1:8178/v1` and POSTs 16 kHz mono WAV audio to `/v1/audio/transcriptions`.

> **Important (verified against `ggml-org/whisper.cpp` `examples/server/server.cpp`):** `whisper-server`'s own defaults are port `8080` and path `/inference`. You **must** pass `--port 8178 --inference-path /v1/audio/transcriptions` to match the OpenAI-compatible path:

```bash
whisper-server -m ggml-base.en.bin \
  --host 127.0.0.1 \
  --port 8178 \
  --inference-path /v1/audio/transcriptions
```

### 3. Optional Remote STT Endpoint (Explicit Opt-In)
By default, non-loopback URLs are rejected so audio is never sent off-machine by accident. To opt in to a remote OpenAI-compatible transcription endpoint:
```toml
[voice]
stt_url = "https://api.example.com/v1"
model = "whisper-1"
allow_remote = true
api_key_env = "STT_API_KEY"   # name of env var holding the bearer token (never put secrets in config.toml)
```
The UI shows a one-time notice the first time recording starts with a remote STT host.

---

## Routing, Instant Commands, Safety Gate & Emergency Stop

- **Target routing:**
  - `A2, add tests for the parser` → sends to tag `A2`.
  - `aider, fix formatting` → sends to the running agent with profile name `aider` (if multiple share the name, asks which tag).
  - Plain text with no prefix → sends to the currently focused agent.
- **Instant commands** (matched locally, case-insensitive, work by text or voice):
  - `stop` (interrupt focused agent), `stop all` (interrupt all running controllable agents)
  - `approve`, `deny` (voice `approve` always prompts confirmation showing what is being approved; if a profile has no approve key, the UI tells you instead of guessing)
  - `focus A3` / `focus 3`
  - `status`
- **Safety gate:** Before sending, instructions are checked against configurable destructive/sensitive intent keywords (`delete`, `remove`, `rm`, `force push`, `reset --hard`, `drop`, `deploy`, `publish`, `pay`, `purchase`, `checkout`, `submit`, `send`, `password`, `credit card`, `2fa`, `token`, `credentials`, `secrets`, etc.). Matches open a modal showing the exact instruction and a countdown (default `5s`). Pressing `y`/`Enter` confirms; `n`/`Esc` or letting the countdown expire cancels without sending.
- **Emergency stop:** Pressing `Esc` twice within 1 second interrupts every running controllable agent.

---

## Form Filling (Done by the Agent, Not by This App)

`head_and_shoulder` **does not** implement screen capture, mouse/keyboard automation, ScreenCaptureKit, or browser automation. It relays your text or voice instructions to your coding agent, and the agent uses its own tools (such as MCP servers or scripts).

### Web Forms (Recommended — All 3 OSes)
Give your agent the official **Playwright MCP server** (`@playwright/mcp@latest`), which interacts with DOM form fields directly across Linux, macOS, and Windows.

- **Claude Code** *(verified against Playwright & Claude Code docs; not executed locally)*:
  ```bash
  claude mcp add playwright npx @playwright/mcp@latest
  ```
- **Codex** (`~/.codex/config.toml`) *(verified against Playwright & Codex docs; not executed locally)*:
  ```bash
  codex mcp add playwright npx "@playwright/mcp@latest"
  ```
  or in `~/.codex/config.toml`:
  ```toml
  [mcp_servers.playwright]
  command = "npx"
  args = ["@playwright/mcp@latest"]
  ```
- **Gemini CLI / Cursor / standard `mcpServers` JSON clients** *(verified against Playwright docs; not executed locally)*:
  ```json
  {
    "mcpServers": {
      "playwright": {
        "command": "npx",
        "args": ["@playwright/mcp@latest"]
      }
    }
  }
  ```
- **opencode** (`opencode.json` or `~/.config/opencode/opencode.json`) *(verified against opencode docs; not executed locally)*:
  ```json
  {
    "mcp": {
      "servers": {
        "playwright": {
          "type": "local",
          "command": ["npx", "@playwright/mcp@latest"]
        }
      }
    }
  }
  ```
- **Goose:** Configure via `goose configure` or `--with-extension` *(verified in Goose docs; not executed locally)*.
- **Aider:** Core Aider CLI does not have built-in MCP client support; use Playwright scripts directly or an MCP-capable agent.

### Desktop-App Forms (Freefall MCP Server)
For native desktop applications, agents that support MCP can use [Freefall](https://github.com/walidboulanouar/freefall) as an MCP server (Freefall is macOS-first, with Windows and Linux in preview). Snippets below were **verified against Freefall's README** (not executed locally):

- **Claude Code:**
  ```bash
  claude mcp add freefall -- freefall mcp
  ```
- **Codex** (`~/.codex/config.toml`):
  ```toml
  [mcp_servers.freefall]
  command = "freefall"
  args = ["mcp"]
  ```
- **Cursor** (`.cursor/mcp.json`):
  ```json
  {
    "mcpServers": {
      "freefall": {
        "command": "freefall",
        "args": ["mcp"]
      }
    }
  }
  ```
- **Other agents:** Consult that agent's MCP documentation; not every open-source agent supports MCP.

### Form-Filling Safety Rules
- **Never speak passwords, credit card numbers, 2FA codes, or API keys.** Even though `head_and_shoulder` never logs audio or transcripts, spoken secrets can leak via microphone pickup or terminal history.
- **Use a password manager or environment-backed test fixtures** instead of dictating credentials.
- **Use test accounts and sandbox data** while setting up form-filling workflows — form submissions (sending emails, placing orders, making payments) are often irreversible.
- The **safety gate** catches form-submission and sensitive keywords (`submit`, `send`, `pay`, `purchase`, `checkout`, `password`, `credit card`, `2fa`, `token`, `credentials`, `secrets`) and requires explicit confirmation before sending the instruction.

---

## Configuration (`config.toml`)

Location: `<os.UserConfigDir()>/head_and_shoulder/config.toml` (override with `HS_CONFIG` or `HEAD_AND_SHOULDER_CONFIG`). Unknown keys produce a clear error with line number. Command-line flags override the file.

```toml
# Watch / display defaults (inherited from shoulder)
since = "1h"
all = false
hide_done = false
signs = false
splits = false
editor = "nvim"

[keys]
# Override any keybinding
voice = "v"
input = "i"
interrupt = "I"

[gate]
countdown = "5s"
# Optional: replace the built-in destructive/sensitive keyword list
# keywords = ["rm ", "delete", "force push", "reset --hard", "deploy", "publish", "pay", "submit"]

[voice]
stt_url = "http://127.0.0.1:8178/v1"
model = "whisper-1"
language = ""
device = ""            # required on Windows (run `hs devices`)
allow_remote = false
api_key_env = ""       # optional env var name for bearer auth

[agents.codex]
command = "codex"
args = []
log_parser = "codex"
paste = "bracketed"
submit = "\r"
interrupt = "\u001b"
approve_yes = "y"
approve_no = "n"
resume_command = ""
verified = false
```

---

## Security, Privacy, and Provider Terms

- **No telemetry and no network listeners.** The only outbound HTTP request `head_and_shoulder` can ever make is the voice STT POST to `voice.stt_url` (loopback `127.0.0.1` by default; remote hosts require `allow_remote = true`).
- **No credential access.** `head_and_shoulder` never reads, copies, or stores OAuth tokens, API keys, or login files of any coding agent. It only spawns the official CLI you are already signed into and talks to its terminal.
- **No secret logging.** Audio buffers and voice transcripts are never written to disk or log files.
- **`--read-only` guarantee.** In `--read-only` mode, no keystrokes are sent to any process, tmux attachment is disabled, and the microphone is never opened.
- **Provider Terms & Subscription Limits:** Review each AI provider's Terms of Service before running automated or multi-agent workflows. Consumer subscriptions (such as Claude Pro/Max, ChatGPT Plus/Pro, or personal Google accounts) enforce rolling session/daily usage limits and typically disallow unattended/high-volume automated loops; for heavy or continuous automation, providers recommend commercial API-key billing with spend caps.

---

## License

MIT License — see [LICENSE](LICENSE).
