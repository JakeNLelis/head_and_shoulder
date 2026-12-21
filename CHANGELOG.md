# Changelog

All notable changes to **head_and_shoulder** (`hs`) are documented in this file.
The format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [0.1.4] - 2026-12-21

### Added
- **Remote Voice & Text Instruction Channel (`internal/share/server.go`, `internal/ui/app.go`):**
  - Voice (`v`, local Whisper) and text (`i`) commands inside `hs` now work directly with **remote agents** (no local `hs run` agent required!), passing through the 5s Safety Gate before delivery.
  - Added `GET /next?wait=30` (long-poll returning JSON `{id, source, text, stop}` or `204` on timeout), `GET /instructions`, and `POST /reply` (live agent status replies displayed in the TUI), plus a live `● REMOTE LISTENING` indicator when a remote agent is polling `/next`.
  - Double-`Esc` emergency stop now wakes polling remote agents with `{"stop": true}` in addition to locking the session `READ-ONLY` (`403`) and interrupting any local agents.
- **Native `agent-browser`-style `@eN` Snapshot & Browser Ergonomics (`internal/share/dom_scripts.go`, `internal/share/server.go`):**
  - Added `GET /snapshot` returning a compact interactive semantic tree with stable `[ref=@e1]`, `[ref=@e2]`, … element handles (inspired by `vercel-labs/agent-browser`, built natively in pure Go with zero Node/Rust runtime).
  - `POST /click`, `/type`, `/select`, and `/scroll` accept `@eN` refs or CSS selectors, with visibility, disabled-state, and overlay-occlusion (`elementFromPoint`) actionability checks plus React/Vue-safe native value setters.
  - Added `POST /press` (keyboard events + form submit on `Enter`), `POST /scroll` (`up`/`down`/`top`/`bottom`/ref), and `POST /select` (dropdown selection by value or label) across Chrome, Edge, Brave, Chromium, Firefox BiDi, Safari, and custom browsers.

### Removed
- Stripped unused legacy code unrelated to browser/terminal sharing and voice control: dead `tmux` adapters (`internal/agent/tmux_*`), unused `--resume` / `resume_command` fallback (`internal/agent/resume*`), and unused legacy editor settings (`since`, `all`, `hide_done`, `signs`, `splits`, `editor`, `[keys]`, `log_parser`) from `internal/config`.

---

## [0.1.3] - 2026-12-21

### Fixed
- **Windows default transport & cross-environment connectivity (`internal/share`):**
  - Default transport on Windows is now **`localhost`** (`127.0.0.1:<port>` + 192-bit Bearer token) instead of Windows `AF_UNIX`, so local agents in PowerShell, CMD, Git Bash, **WSL 2**, Docker, and `ssh -N -R` work out of the box without Windows `AF_UNIX` kernel-boundary or OpenSSH `C:\` drive-letter colon failures. Linux and macOS continue to default to `unix`.
  - Emits `curl.exe` for local Windows commands so Windows PowerShell 5.1's `curl` (`Invoke-WebRequest`) alias never breaks copied snippets.
  - Removed host-side `ssh -N -R ... REMOTE` placeholders from `AgentPrompt()` (kept in the TUI for the human) so pasted prompts never trick AI agents into asking for `REMOTE`.
  - Added an automatic live HTTP `/status` self-health-check in `StartSession` before presenting a session as active.
- **End-to-end connectivity test suite (`internal/share/live_connectivity_test.go`):**
  - Added real `curl` / `curl.exe` end-to-end tests exercising Unix socket, localhost Bearer auth, LAN (`0.0.0.0`), read-only `403` enforcement, and `StartSession` self-checks on Linux, macOS, and Windows CI (plus opt-in `HS_LIVE_TAILCAT=1` live Tailcat tunnel test).

---

## [0.1.2] - 2026-12-19

### Added
- **Running browser detection, existing browser profiles & tab-scope isolation (`internal/share`):**
  - Auto-detects already-running Chrome, Edge, Brave, Chromium, and Firefox instances (`●live` when remote debugging is active via `DevToolsActivePort` or port `9222`, `(running)` when remote debugging is off) with `[R]` live refresh in the TUI.
  - Discovers real browser profiles from Chromium's `Local State` (respecting `profile.last_used`) and Firefox's `profiles.ini` (metadata only — never reads cookies, passwords, or history). Press `[p]` (or `--browser-profile`) to pick a real profile, or `[o]` (`--standalone`) for a persistent standalone sandbox browser.
  - Upgraded `CDPBrowser` to support **browser-level WebSocket CDP** (`ws://127.0.0.1:<port>/devtools/browser/...` with `Target.getTargets`, `Target.attachToTarget` flattened sessions, `Target.createTarget`, `Target.closeTarget`), enabling one-click attach to Chrome 136+/144+ (`chrome://inspect/#remote-debugging`), Edge (`edge://inspect/#remote-debugging`), and Brave (`brave://inspect/#remote-debugging`).
  - Added tab-scope isolation (`[m]` / `--tabs current|new|all`): `current` (default) shares only the active tab + agent-opened tabs, blocks access to unshared tabs, refuses to close the user's own tabs, and never kills an attached browser on exit.
- **SHA-256 verified self-update (`hs update`, `internal/update`):**
  - `hs update` checks GitHub Releases for a newer version, downloads the matching platform archive (`.tar.gz` on Linux/macOS, `.zip` on Windows), verifies its SHA-256 digest against `checksums.txt` before extracting, and atomically replaces the running executable (including safe `.old` rename-and-swap on Windows with automatic cleanup on next startup).
  - Supports `--check` (check without installing), `--force` (reinstall current version), and `--tag vX.Y.Z` (install a specific release tag).
  - Zero network calls unless you explicitly run `hs update`.

### Fixed
- Fixed Windows Unix-socket `curl` preview quoting so paths render cleanly as `"C:\Users\..."` instead of double-escaped `"C:\\Users\\..."`.

### Verification Notes
- **Verified on Linux, macOS, and Windows CI (+ local Windows 11):** All 9 Go packages green, 5-target `CGO_ENABLED=0` cross-builds, zero agent names in core packages (including `internal/update`), `DevToolsActivePort` + Chromium `Local State` + Firefox `profiles.ini` parsing, mock browser-level WebSocket CDP + `TabScopeCurrent` isolation tests, and end-to-end mock GitHub Release tests for `hs update`.

---

## [0.1.1] - 2026-12-19

Major architectural pivot aligning **Head & Shoulder** (`hs`) with its intended **isolated terminal/browser sharing + Freefall-style voice/text agent control** workflow. Removed the old code-editor / diff-viewer TUI (`internal/repo`, `internal/watch`, and old editor `internal/ui`) and built a clean-room `internal/share` isolation layer paired with voice/text control, safety gate, and double-`Esc` stop.

### Added
- **Isolated Terminal & Multi-Browser Session Sharing (`internal/share` — 100% clean-room Go):**
  - Interactive setup picker and live session monitor TUI (`internal/ui/app.go`).
  - **Shareable targets (`1`–`9` or `--share`):** `terminal` (isolated PTY shell), `Chrome` (CDP), `Firefox` (W3C WebDriver BiDi), `Edge` (CDP), `Brave` (CDP), `Chromium` (CDP), `Safari` (macOS AppleScript), plus any custom browser via `[share.browsers.<name>]` in `config.toml`.
  - **Five selectable transports (`u`, `h`, `*`, `t`, `k` or `--via`):**
    - **Unix socket** (`unix`, default, `0600` permissions) with ready-to-copy `ssh -N -R` remote forwarding command.
    - **Localhost** (`localhost`, `127.0.0.1:<port>` + 192-bit constant-time Bearer token + `ssh -N -R`).
    - **All interfaces** (`all`, `0.0.0.0:<port>` LAN + Bearer token).
    - **Tailscale** (`tailscale`, Tailscale IPv4 `100.x.y.z:<port>` + Bearer token).
    - **Tailcat** (`tailcat`, ephemeral `tailcat serve --key=new <port>` WireGuard + 256-bit PSK P2P tunnel with no Tailscale account needed + Bearer token, printing both `tailcat socks` and `tailcat forward` commands).
  - **Live Read-Only Kill-Switch (`r`):** Instantly toggles `READ-WRITE` ↔ `READ-ONLY`, blocking all mutating HTTP endpoints (`/send`, `/interrupt`, `/open`, `/navigate`, `/click`, `/type`, `/eval`, `/close`) with `403 Forbidden`.
  - **Real-time AI Audit Feed:** Every read, write, and blocked action taken by local or remote agents inside the shared session streams live in the TUI.
  - **Self-describing agent guide (`GET /`):** Prints exact endpoints and isolation rules; `hs run` automatically sends the connection prompt to attached agents (`--no-prompt` to skip).
- **Antigravity (`agy`) profile & consent-gated `[y/N]` auto-install (`internal/agent`):**
  - Replaced the `gemini` built-in profile with **`antigravity`** (`command = "agy"`).
  - Added `install_linux`, `install_darwin`, and `install_windows` fields to `[agents.<name>]` profiles with verified official vendor install commands for `antigravity`, `claude`, `codex`, and `opencode`.
  - Running `hs run --profile <name>` when the CLI is missing on `PATH` displays the exact official install command and downloads **only if the user explicitly confirms `[y/N]`**.
- **Emergency stop enhancement:** Double-`Esc` within 1 second now interrupts all local controllable agents **and** immediately locks the shared session to `READ-ONLY`.
- **Configuration (`internal/config`):** Added `[share]` (`target`, `via`, `read_only`, `port`, `cdp_url`) and `[share.browsers.<name>]` (`command`, `args`, `protocol`) TOML tables.

### Changed
- **Core agent-agnostic CI enforcement:** Extended `.github/workflows/ci.yml` grep check to include `internal/share` and `antigravity`.
- **Documentation & GitHub Pages site:** Rebuilt [README.md](README.md) and [site/index.html](site/index.html) around isolated session sharing, all 5 transports (including Tailcat), multi-browser support, Antigravity, and `[y/N]` auto-install.

### Removed
- Removed the legacy `bjarneo/shoulder` code-editor / diff-viewer / session-log watcher packages (`internal/repo`, `internal/watch`, `hs status`, and `--worktrees` editor views) that were mistakenly shipped in `v0.1.0`.
- Removed the built-in `gemini` agent profile in favor of `antigravity`.

### Verification Notes
- **Verified on Linux, macOS, and Windows CI (+ local Windows 11):** `go vet ./...`, `go test ./...` across all 8 packages, 5-target `CGO_ENABLED=0` cross-builds, zero agent names in core packages, Unix socket + `ssh -N -R` hint, localhost constant-time Bearer auth, live `403` read-only toggle, Tailcat mock transport + address parser, mock CDP HTTP+WS browser tests, `[y/N]` auto-install consent tests, PTY/ConPTY, router, safety gate, double-`Esc`, and fake-HTTP STT tests.
- **Not verified live:** Real Chrome/Firefox/Edge/Brave/Safari browser process launches, live `tailcat` DERP relay & live Tailscale daemon, live `antigravity`/`claude`/`codex`/`opencode`/`omp` CLIs (`verified = false`), live `ffmpeg` mic capture, and live `whisper-server`.

---

## [0.1.0] - 2026-12-19

Initial cross-platform release of **head_and_shoulder** (`hs`), forked from [bjarneo/shoulder](https://github.com/bjarneo/shoulder) (MIT) with voice, routing, safety-gate, and double-`Esc` emergency stop ideas inspired by [walidboulanouar/freefall](https://github.com/walidboulanouar/freefall) (MIT; zero code copied).

[0.1.4]: https://github.com/JakeNLelis/head_and_shoulder/releases/tag/v0.1.4
[0.1.3]: https://github.com/JakeNLelis/head_and_shoulder/releases/tag/v0.1.3
[0.1.2]: https://github.com/JakeNLelis/head_and_shoulder/releases/tag/v0.1.2
[0.1.1]: https://github.com/JakeNLelis/head_and_shoulder/releases/tag/v0.1.1
[0.1.0]: https://github.com/JakeNLelis/head_and_shoulder/releases/tag/v0.1.0
