<p align="left">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="assets/logo/logo-white.svg">
    <source media="(prefers-color-scheme: light)" srcset="assets/logo/logo-full.svg">
    <img src="assets/logo/logo-full.svg" alt="Head &amp; Shoulder" height="56">
  </picture>
</p>

# head_and_shoulder (`hs`)

Share **one isolated terminal or browser** with any local or remote coding agent — and instruct your agent by text or local Whisper voice strictly inside that shared session.

A cross-platform, pure-Go terminal app for Linux, macOS, and Windows that combines:
1. **Isolated over-the-shoulder session sharing** — expose a single terminal or isolated browser (`Chrome`, `Firefox`, `Edge`, `Brave`, `Chromium`, `Safari` on macOS, or any custom browser in `config.toml`) over a **Unix socket** (with `ssh -N -R`), **localhost**, **LAN**, **Tailscale**, or **Tailcat** (ephemeral WireGuard P2P, no account required), with a live **read-only kill-switch** and real-time AI audit feed.
2. **Freefall-style voice & text control** — instruct `claude`, `codex`, `antigravity` (`agy`), `opencode`, `omp`, or any open-source CLI agent by text or local `whisper.cpp` voice, protected by a destructive-intent **safety gate** and **double-`Esc` emergency stop** (which interrupts agents AND locks the shared session `READ-ONLY`).

> **Documentation:** [jakenlelis.github.io/head_and_shoulder](https://jakenlelis.github.io/head_and_shoulder/)
>
> **Credits & License:** MIT License (see [LICENSE](LICENSE)). The TOML config parser in `internal/config` originates from [bjarneo/shoulder](https://github.com/bjarneo/shoulder) (MIT; copyright preserved). Isolated session sharing (`internal/share`) is a 100% clean-room Go implementation. Voice push-to-talk, instant commands, safety gate, and double-`Esc` stop are inspired by [walidboulanouar/freefall](https://github.com/walidboulanouar/freefall) (MIT; ideas only). The `@e1` interactive snapshot-and-act browser loop and actionability checks are inspired by [vercel-labs/agent-browser](https://github.com/vercel-labs/agent-browser) (Apache-2.0; ideas only, implemented natively in pure Go).

---

## Why Isolate the Agent to One Shared Session?

When you ask an AI agent to run commands, debug a local app, or fill out web forms, you rarely want to hand it your entire desktop or your main logged-in browser profile. With `hs`:

- **Running browser attach & existing profiles:** Automatically detects running Chrome, Edge, Brave, Chromium, and Firefox instances and discovers your real browser profiles (`Local State` / `profiles.ini`, defaulting to your last-used profile). Share your already-running Chrome/Edge/Brave (Chrome 136+/144+ via `chrome://inspect/#remote-debugging`, `edge://inspect/#remote-debugging`, or `brave://inspect/#remote-debugging` — `hs` reads `DevToolsActivePort` and attaches over browser-level WebSocket without ever closing your browser or your tabs!) **or** press `o` (`--standalone`) to launch a persistent sandboxed browser with zero setup.
- **Tab-scope isolation (`[m]` / `--tabs`):** Choose `current` (default — shares **only** the active tab plus tabs the agent opens itself, hiding your private tabs and refusing to close your tabs), `new` (opens one fresh blank tab strictly for the agent), or `all`.
- **Terminal isolation:** Spawns a dedicated interactive PTY shell (`/screen`, `/send`, `/interrupt`, `/status`).
- **Agent-ergonomic `@eN` browser control (inspired by `vercel-labs/agent-browser`, pure Go):** `GET /snapshot` returns a compact semantic interactive tree with stable `[ref=@e1]`, `[ref=@e2]`, … handles; `POST /click`, `/type`, `/select` accept `@eN` refs or CSS selectors with visibility, enabled-state, and overlay-occlusion checks, plus `POST /press` and `POST /scroll` — all inside one binary with zero Node/Rust runtime needed.
- **Voice & text instructions for BOTH remote and local agents:** Press `v` (speak via local `whisper.cpp`) or `i` (type) inside `hs`. After passing the 5s Safety Gate, commands go straight to local agents OR wake any remote agent long-polling `GET /next?wait=30` (with status replies via `POST /reply`).
- **Live AI Audit Feed:** Every single `GET` and `POST` request the agent makes is logged live in your TUI (`15:04:05  POST /click  200  @e3`).
- **Instant Read-Only Kill-Switch (`r`):** Press `r` at any moment to block every mutating endpoint with `403 Forbidden` while still letting the agent read screens, tabs, or screenshots.
- **Double-`Esc` Emergency Stop:** Pressing `Esc` twice within 1 second interrupts every running local agent, wakes any remote agent polling `GET /next` with `{"stop": true}`, **and** immediately switches the shared session to `READ-ONLY`.

### Architecture

```mermaid
flowchart LR
    MIC["Voice (v) - ffmpeg to local whisper.cpp"] --> GATE["5s Safety Gate (Esc x2 = STOP + 403)"]
    TXT["Typed Input (i) - instant commands or text"] --> GATE
    GATE --> HS["hs Isolated Session Server and TUI (/next, /reply, /snapshot @eN)"]
    HS <-->|"tailcat / tailscale / localhost / LAN / unix"| AGENT["Remote or Local Agent (Antigravity, Claude, Codex, opencode)"]
    HS <-->|"CDP / BiDi / AppleScript / PTY"| TARGET["ONE Isolated Browser or Terminal (Chrome, Firefox, Edge, Brave, Safari, PTY)"]
```

---

## Shareable Targets & Transports

### Targets (`--share` or keys `1`–`9` in the TUI)

| Target | Protocol | Platforms | Notes |
|---|---|---|---|
| **terminal** | PTY (`go-pty`) | Linux, macOS, Windows | Dedicated shell (`$SHELL`, `pwsh`, `powershell`, or `cmd`) |
| **Chrome** | Chrome DevTools Protocol (CDP) | Linux, macOS, Windows | Isolated profile dir (or `--cdp-url`) |
| **Firefox** | W3C WebDriver BiDi | Linux, macOS, Windows | Launched with `--remote-debugging-port` + isolated `-profile` |
| **Edge** | CDP | Linux, macOS, Windows | Isolated profile dir |
| **Brave** | CDP | Linux, macOS, Windows | Isolated profile dir |
| **Chromium** | CDP | Linux, macOS, Windows | Isolated profile dir |
| **Safari** | AppleScript (`osascript`) | macOS only | Requires *Allow JavaScript from Apple Events* for `/text`, `/click`, `/type`, `/eval` |
| **Custom browser** | `cdp` or `bidi` | Linux, macOS, Windows | Add `[share.browsers.<name>]` in `config.toml` (e.g. Vivaldi, Arc, Zen, Opera) |

### Transports (`--via` or keys `u`, `h`, `*`, `t`, `k` in the TUI)

| Key | Transport | Auth | Remote / Cross-Device Access |
|---|---|---|---|
| `u` | **Unix socket** (`unix`, default on Linux/macOS) | `0600` local file | Local OS only (on Linux/macOS prints `ssh -N -R`; on Windows use `localhost` for WSL/SSH) |
| `h` | **Localhost** (`localhost`, default on Windows) | 192-bit Bearer token | Binds `127.0.0.1:<port>` — works across native Windows, WSL 2, Docker, and `ssh -N -R <port>:127.0.0.1:<port> REMOTE` |
| `*` | **All interfaces** (`all`) | 192-bit Bearer token | Binds `0.0.0.0:<port>` for agents on your LAN |
| `t` | **Tailscale** (`tailscale`) | 192-bit Bearer token | Detects your Tailscale IPv4 (`100.x.y.z`) and binds exclusively to it |
| `k` | **Tailcat** (`tailcat`) | Ephemeral WireGuard + 256-bit PSK **and** Bearer token | Runs `tailcat serve --key=new <port>` — P2P encrypted across NATs with **no Tailscale account required**. Remote agents use `tailcat socks <tc-addr> curl ...` or `tailcat forward <tc-addr> <port>`. |

> **Installing `tailcat` (optional, only needed for `--via tailcat`):**
> - macOS: `brew install tailcat`
> - Windows: `scoop install tailcat`
> - Linux / any OS: `go install github.com/tailscale/tailcat/cmd/tailcat@latest` or [tailscale/tailcat releases](https://github.com/tailscale/tailcat/releases)

---

## Install

### Download a release binary
Download the latest prebuilt binary (`hs` / `hs.exe`) and `checksums.txt` from [GitHub Releases](https://github.com/JakeNLelis/head_and_shoulder/releases/latest) (see [CHANGELOG.md](CHANGELOG.md)):
- `linux/amd64`, `linux/arm64` (`.tar.gz`)
- `darwin/amd64`, `darwin/arm64` (`.tar.gz`)
- `windows/amd64` (`.zip`)

### Install with Go (Go 1.24+)
```bash
go install github.com/JakeNLelis/head_and_shoulder/cmd/hs@latest
```

### Update `hs` in place
Once installed, update directly from GitHub Releases (SHA-256 verified against `checksums.txt`, atomic replacement on Linux, macOS, and Windows):
```bash
hs update            # download, verify SHA-256, and replace the running hs binary
hs update --check    # check if a newer release exists without installing
hs update --tag v0.1.2
```

### Build from source
```bash
git clone https://github.com/JakeNLelis/head_and_shoulder.git
cd head_and_shoulder
go build -trimpath -o hs ./cmd/hs
```

> **Pure Go:** Every dependency is pure Go (no C compiler or cgo needed). CI and GoReleaser enforce `CGO_ENABLED=0` automatically for all five targets.

---

## Quick Start

```bash
# 1. Open the interactive setup picker (choose target, transport, and read-write/read-only)
hs

# 2. Skip the setup picker and immediately share Firefox over Tailcat
hs --start --share firefox --via tailcat

# 3. Share an isolated terminal over a Unix socket in read-only mode
hs --start --share terminal --via unix --read-only

# 4. Launch an agent directly into an isolated shared session (auto-sends the connection prompt)
#    If the agent CLI is missing on your device, hs asks [y/N] before running its official installer.
hs run --profile codex --share chrome --via unix
hs run --profile antigravity --share firefox --via tailcat
hs run --profile claude --share terminal --via localhost

# 5. Launch ANY custom/open-source CLI agent into the shared session
hs run -- aider --no-auto-commits

# 6. Inspect built-in & custom agent profiles and whether each CLI is installed
hs run --list

# 7. List audio input devices for voice setup (especially Windows DirectShow)
hs devices

# 8. Check for or install the latest verified hs release
hs update --check
hs update
```

### Consent-Gated Agent Auto-Install (`[y/N]`)

When you run `hs run --profile codex` (or `claude`, `antigravity`, `opencode`, or a custom profile with `install_linux`/`install_darwin`/`install_windows`), if the binary is not found on `PATH`, `hs` displays the exact official vendor install command and prompts:

```text
Agent "codex" (command: codex) was not found in PATH.
Official install command:
  curl -fsSL https://chatgpt.com/codex/install.sh | sh
Download and install "codex" now? [y/N]:
```

Nothing is ever downloaded or executed unless you explicitly type `y` or `yes`.

---

## TUI Keybindings

### Setup Picker
| Key | Action |
|---|---|
| `1`–`9` | Select share target (`terminal`, `Chrome ●live`, `Firefox`, `Edge`, `Brave`, `Chromium`, `Safari`, custom browsers) |
| `p` | Cycle discovered real browser profiles (`Default`, `Work`, …) |
| `o` | Toggle **standalone** sandbox browser (persistent profile, no remote-debugging setup required) |
| `m` | Cycle shared tab scope: `current tab` → `new tab` → `all tabs` |
| `u` / `h` / `*` / `t` / `k` | Select transport: `unix socket` / `localhost` / `all interfaces` / `tailscale` / `tailcat` |
| `r` | Toggle initial `read-write` / `read-only` access |
| `R` | Refresh running browser & remote-debugging detection live |
| `c` | Copy preview connection snippet to clipboard |
| `Enter` | Start or attach to the isolated shared session |
| `q` | Quit |

### Active Isolated Session
| Key | Action |
|---|---|
| `i` | Open the text instruction input bar (for local agents attached via `hs run`) |
| `v` | Toggle voice recording (`● REC` → `STT…` → routed instruction) |
| `r` | Live kill-switch: toggle `READ-WRITE` ↔ `READ-ONLY` (`403` on all writes) |
| `c` | Copy the complete agent connection prompt to clipboard |
| `1`–`9` | Focus local agent `A1`–`A9` |
| `I` | Interrupt the focused local agent |
| `Esc` `Esc` (≤1s) | **EMERGENCY STOP** — interrupts all local agents **and** locks the shared session `READ-ONLY` |
| `q` | Close the shared session and quit |

---

## Adding Custom Browsers & Agents (No Recompilation)

Add custom browsers under `[share.browsers.<name>]` and custom agents under `[agents.<name>]` in `config.toml` (path shown by `hs -h`, override with `HS_CONFIG` or `HEAD_AND_SHOULDER_CONFIG`):

```toml
[share]
target = "firefox"       # terminal, chrome, firefox, edge, brave, chromium, safari, or custom name
via = "unix"             # unix, localhost, all, tailscale, tailcat
read_only = false
port = 0                 # 0 = ephemeral port for TCP/tailcat transports
cdp_url = ""             # optional: attach to an existing Chromium CDP endpoint

[share.browsers.vivaldi]
command = "vivaldi"
args = ["--no-first-run"]
protocol = "cdp"         # "cdp" or "bidi"

[agents.aider]
command    = "aider"
args       = ["--no-auto-commits"]
paste      = "raw"       # "bracketed" or "raw"
submit     = "\r"
interrupt  = "\u0003"    # Ctrl+C
install_linux   = "pipx install aider-chat"
install_darwin  = "pipx install aider-chat"
install_windows = "pipx install aider-chat"

[gate]
countdown = "5s"
# keywords = ["rm ", "delete", "force push", "reset --hard", "deploy", "publish", "pay", "submit"]

[voice]
stt_url = "http://127.0.0.1:8178/v1"
model = "whisper-1"
language = ""
device = ""              # required on Windows (run `hs devices`)
allow_remote = false
api_key_env = ""         # optional env var name for bearer auth
```

Unknown config keys fail fast with exact line numbers. Command-line flags always override `config.toml`.

---

## Voice Setup (`ffmpeg` + Local `whisper.cpp`)

Terminals report key presses but never releases, so voice uses **toggle recording**: press `v` to start (`● REC`), press `v` again to stop and transcribe (`STT…`), or `Esc` to cancel.

### 1. Install `ffmpeg`
- **Linux:** `sudo apt install ffmpeg` (PulseAudio `-f pulse -i default`)
- **macOS:** `brew install ffmpeg` (AVFoundation `-f avfoundation -i ":0"`)
- **Windows:** `winget install Gyan.FFmpeg` (DirectShow `-f dshow -i audio=<device>`)

On Windows (or to choose a specific mic), run `hs devices` and set `device = "..."` under `[voice]` in `config.toml`.

### 2. Run a Local `whisper.cpp` Server (Default: `127.0.0.1:8178`)
Audio never leaves your machine by default. Because `whisper-server` defaults to port `8080` and path `/inference`, pass explicit flags to match `/v1/audio/transcriptions`:

```bash
whisper-server -m ggml-base.en.bin \
  --host 127.0.0.1 \
  --port 8178 \
  --inference-path /v1/audio/transcriptions
```

Remote STT URLs are rejected unless you explicitly set `allow_remote = true` under `[voice]` (which displays a one-time UI notice when recording starts).

---

## Router, Instant Commands & Safety Gate

- **Routing:** `A2, open the staging URL` targets `A2`; `codex, check tabs` targets the running `codex` agent; plain text targets the focused agent.
- **Instant commands** (case-insensitive, local, no model): `stop`, `stop all`, `approve`, `deny`, `focus A2` / `focus 2`, `status`.
- **Safety gate:** Before sending, instructions are checked against configurable destructive/sensitive keywords (`delete`, `remove`, `rm`, `force push`, `reset --hard`, `drop`, `deploy`, `publish`, `pay`, `purchase`, `checkout`, `submit`, `send`, `password`, `credit card`, `2fa`, `token`, `credentials`, `secrets`, etc.). Matches open a confirmation modal with a countdown (default `5s`; no answer = cancel). Voice `approve` always asks for confirmation.
- **Never speak passwords, credit card numbers, 2FA codes, or API keys.** Even though `hs` never logs audio or transcripts, use test accounts, sandbox data, or a password manager when automating forms.

---

## Per-Agent and Per-OS Support & Honest Verification Matrix

> **Honesty policy:** Built-in agent profiles ship with `verified = false` until tested against the real installed CLI binary on that OS. Only items actually compiled, executed, or checked against upstream docs/source are marked verified below.

### Core Capabilities

| Capability | Linux (`amd64`/`arm64`) | macOS (`amd64`/`arm64`) | Windows (`amd64`) | Verification Notes |
|---|---|---|---|---|
| `go vet`, `go test`, 5-target `CGO_ENABLED=0` build | **Verified** (CI) | **Verified** (CI) | **Verified** (local Win 11 + CI) | All 9 Go packages green; zero agent names in core packages enforced in CI |
| Self-Update (`hs update`, SHA-256 verified) | **Verified** (CI) | **Verified** (CI) | **Verified** (local + CI) | Tested with `.tar.gz` + Windows `.zip`, checksum mismatch rejection, and atomic replacement against fake release server |
| Isolated HTTP Server + Live `403` Read-Only + Audit Feed | **Verified** (CI) | **Verified** (CI) | **Verified** (local + CI) | Tested over Unix socket & localhost with constant-time Bearer auth |
| Unix Socket + `ssh -N -R` / Localhost / LAN / Tailscale | **Verified** (Unix + localhost) | **Verified** (Unix + localhost) | **Verified** (Unix + localhost) | Live Tailscale daemon not installed on CI host |
| Tailcat Transport (`--via tailcat`, `--key=new`) | **Unit-tested** | **Unit-tested** | **Unit-tested** | Verified flags/output against `tailscale/tailcat` source; tested via mock runner + parser (live DERP relay unverified) |
| Browser CDP (`Chrome`/`Edge`/`Brave`/`Chromium`) | **Unit-tested** (mock HTTP+WS) | **Unit-tested** (mock HTTP+WS) | **Unit-tested** (mock HTTP+WS) | Live browser process launch unverified on headless CI |
| Browser BiDi (`Firefox`) & `Safari` (AppleScript) | **Compiled** (BiDi) | **Compiled** (BiDi + Safari) | **Compiled** (BiDi) | Live Firefox BiDi & macOS Safari AppleScript unverified |
| Consent-Gated `[y/N]` Auto-Install | **Verified** (CI) | **Verified** (CI) | **Verified** (local + CI) | Unit-tested decline/accept paths; vendor install URLs checked against docs |
| PTY / ConPTY (`go-pty v0.2.3`) & Router / Gate / Double-`Esc` | **Verified** (CI) | **Verified** (CI) | **Verified** (local + CI) | Tested with real fake CLIs and double-`Esc` locking session `READ-ONLY` |
| Voice STT Client (`/v1/audio/transcriptions`) | **Verified** (fake HTTP) | **Verified** (fake HTTP) | **Verified** (fake HTTP) | Live `ffmpeg` mic capture & live `whisper-server` unverified |

### Built-In Agent Profiles (`hs run --profile <name>`)

| Profile | CLI Command | Auto-Install Source (verified in vendor docs) | Profile Key Sequences |
|---|---|---|---|
| `antigravity` | `agy` | `antigravity.google/cli/install.{sh,ps1}` | **Unverified** (`verified = false`) |
| `claude` | `claude` | `claude.ai/install.{sh,ps1}` | **Unverified** (`verified = false`) |
| `codex` | `codex` | `chatgpt.com/codex/install.{sh,ps1}` | **Unverified** (`verified = false`) |
| `opencode` | `opencode` | `opencode.ai/v2/install` / `@opencode/cli` | **Unverified** (`verified = false`) |
| `omp` | `omp` | Configure in `config.toml` | **Unverified** (`verified = false`) |
| Custom (`aider`, `goose`, …) | Any CLI | Optional `install_*` in `config.toml` | Generic or user-configured |

---

## Security, Privacy & WSL Caveat

- **Isolation by design:** Agents only receive access to the single terminal or browser session you start, protected by `0600` Unix socket permissions or a fresh 192-bit Bearer token (plus WireGuard + 256-bit PSK on `tailcat`).
- **No telemetry & no credential access:** `hs` never collects telemetry and never reads or copies any coding agent's OAuth tokens or API keys.
- **No secret logging:** Audio buffers and voice transcripts are never written to disk or log files.
- **WSL 2 note:** If your coding agent runs inside WSL 2, you can either run `hs` inside WSL 2 or connect the WSL 2 agent to a Windows `hs` session via `--via localhost` (with Bearer token) or `--via tailcat`.

---

## License

MIT License — see [LICENSE](LICENSE).
