# Changelog

All notable changes to **head_and_shoulder** (`hs`) are documented in this file.
The format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [0.1.0] - 2026-12-19

Initial cross-platform release of **head_and_shoulder** (`hs`), forked from [bjarneo/shoulder](https://github.com/bjarneo/shoulder) (MIT) with voice, routing, safety-gate, and double-`Esc` emergency stop ideas inspired by [walidboulanouar/freefall](https://github.com/walidboulanouar/freefall) (MIT; zero code copied).

### Added
- **Cross-platform baseline & Windows fixes:** Pure-Go (`CGO_ENABLED=0`) build for `linux/amd64`, `linux/arm64`, `darwin/amd64`, `darwin/arm64`, and `windows/amd64`. Fixed symlink and Windows 8.3 short-path canonicalization, Git slash paths, `USERPROFILE` home lookup, `core.autocrlf`, and `os.UserConfigDir()` config resolution (`HS_CONFIG` / `HEAD_AND_SHOULDER_CONFIG` / `SHOULDER_CONFIG`).
- **Agent-agnostic control abstraction (`internal/agent`):**
  - Core `Agent` / `Controlled` interface with zero agent names in core packages (`router`, `gate`, `voice`, `ui`, `config`, `watch/generic`), enforced in CI.
  - Data-driven `[agents.<name>]` TOML profiles merged over built-in defaults (`claude`, `codex`, `gemini`, `opencode`, `omp`, all marked `verified = false` until confirmed against real installed CLIs). Adding any open-source CLI agent requires only a `config.toml` entry.
  - Cross-platform `PTYAgent` via `github.com/aymanbagabas/go-pty` (Unix PTY + Windows ConPTY), with profile-driven bracketed/raw paste, submit bytes, byte-based interrupt (no signals), approve/deny keys, and live resize.
  - `hs run [--profile NAME] [--worktrees] [--resume] -- <command...>` and `hs run --list`.
- **Router, instant commands, safety gate & emergency stop (`internal/router`, `internal/gate`):**
  - Route typed or spoken instructions by tag (`A2, ...`), profile name (`aider, ...` with disambiguation), or focused agent.
  - Local case-insensitive instant commands (`stop`, `stop all`, `approve`, `deny`, `focus A3` / `focus 3`, `status`).
  - Configurable destructive/sensitive intent safety gate with countdown modal (default `5s`; timeout cancels without sending) and mandatory confirmation for voice `approve`.
  - Double-`Esc` within 1 second interrupts every running controllable agent.
- **Tier-2 generic watching & `--read-only` (`internal/watch/generic`):**
  - Safe ANSI/control-sequence stripping for raw PTY output, recursive `fsnotify` file-change detection attributed to running Tier-2 agents as estimates, and output-idle heuristic state detection (`working (est.)` / `waiting (est.)` / `done (est.)`).
  - Tier badges (`T1`, `T2`, `T3`), `no control` markers, and bottom target indicator (`next → A1 ...`).
  - Strict `--read-only` mode that disables all control adapters and never opens the microphone.
- **Local-first voice control (`internal/voice`):**
  - Toggle recording (`v`) with `● REC` / `STT…` indicators, per-OS `ffmpeg` subprocess capture (Linux PulseAudio, macOS AVFoundation, Windows DirectShow) finalized via `q\n`.
  - `hs devices` subcommand for audio input device discovery and config snippet output.
  - OpenAI-compatible `/v1/audio/transcriptions` STT client defaulting to local `http://127.0.0.1:8178/v1` (loopback no-proxy/no-redirect; remote endpoints require explicit `allow_remote = true` opt-in with one-time UI notice; transcripts are never logged).
- **Shared workspace, worktrees, Unix tmux & resume fallback (`internal/repo`, `internal/agent`, `internal/ui`):**
  - Real-time file conflict warnings across all tiers (`⚠ N conflict` status pill, winbar `⚠ A1,A2`, sidebar file marker, and flash alert).
  - Optional `--worktrees` isolation creating per-agent `git worktree` branches (`hs/<name>-<N>`) outside the main tree with multi-root log/file watching and `[branch]` display in the sidebar.
  - Unix `TmuxAgent` (`//go:build !windows`) using `tmux send-keys -l/-H` to upgrade external Tier-3 agents in tmux panes (auto-discovery or `--tmux-pane`).
  - Optional `ResumeAgent` fallback driven by quote-safe `{text}` profile templates without shell interpolation.
- **Documentation, brand identity & releases:**
  - Comprehensive [README.md](README.md) with WSL caveat, voice setup (`whisper-server --host 127.0.0.1 --port 8178 --inference-path /v1/audio/transcriptions`), Playwright & Freefall MCP form-filling guide, honest verification matrix, and security/provider terms.
  - Interactive GitHub Pages documentation site ([https://jakenlelis.github.io/head_and_shoulder/](https://jakenlelis.github.io/head_and_shoulder/)) and `Head & Shoulder` SVG/PNG brand asset kit (`assets/logo/`).
  - GoReleaser v2 release pipeline producing all 5 platform archives and `checksums.txt`.

### Verification Notes
- **Verified on Linux, macOS, and Windows CI (+ local Windows 11):** `go vet ./...`, `go test ./...` across all 10 packages, 5-target `CGO_ENABLED=0` cross-builds, zero agent names in core packages, real PTY/ConPTY + fake CLI control, real `fsnotify` Tier-2 watching, real `git worktree` lifecycle, and fake-HTTP-server STT tests.
- **Not yet verified live:** Built-in agent CLI key sequences (`claude`, `codex`, `gemini`, `opencode`, `omp`, `aider`, `goose` remain `verified = false`), live `ffmpeg` hardware/dshow capture, live `whisper-server`, and live `tmux` server panes.

[0.1.0]: https://github.com/JakeNLelis/head_and_shoulder/releases/tag/v0.1.0
