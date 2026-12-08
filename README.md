# deckpilot

A CLI tool for programmatic control of AI agents (Claude Code, Codex, Gemini) running in Ghostty terminal. Provides session discovery, message sending, buffer retrieval, auto-approval, hang detection with auto-snapshot, and idle notification hooks via Named Pipe.

## Prerequisites

- **Ghostty for Windows** ([ghostty-win](https://github.com/YuujiKamura/ghostty-win)) or **Windows Terminal** (requires `wt-sidecar`).
- Go 1.21+
- Windows 10/11

## Web preview controls

Use `deckpilot web <session> [--tab T] [--edge right|bottom]` with a
Ghostty web preview that advertises `tab_web_cdp`. Without a tab selector,
the command uses the active tab. The default edge is `right`.

| Subcommand | Arguments |
| --- | --- |
| `shot` | `out.png` |
| `drag` | `x1 y1 x2 y2 [--steps 10]` |
| `click` | `x y [--right] [--count 2]` |
| `key` | `name [--ctrl] [--shift] [--alt]` |
| `type` | `text` |
| `cdp` | `method json` |

Mouse coordinates are CSS pixels relative to the preview viewport. They
match the PNG pixels at device scale factor 1. The `shot` command prints
both dimensions so you can convert PNG positions when the sizes differ.

## Installation

```bash
go build -o deckpilot.exe .
```

Dependency: `github.com/Microsoft/go-winio` only.

## Architecture

```
CLI (deckpilot.exe)
├── send / show / list / launch / watch / auto-approvals
├── hang-detect / notify / wait-idle / cleanup / shutdown
└── Daemon (\\.\pipe\deckpilot-daemon, ws://127.0.0.1:8080/ws)
    ├── Session Discovery (.session files + parallel process probing)
    ├── Per-session Watcher (500ms polling, status tracking, IsHungAppWindow)
    ├── Idle Hooks (~/.deckpilot/idle-hooks/, persisted across daemon restarts)
    └── IPC handlers (SEND / SHOW / LIST / PING) over pipe + JSON over WS
```

- **Daemon**: Singleton process. Auto-starts on first command execution.
- **Watcher**: 1 goroutine per session. Serializes all pipe I/O to prevent races.
- **IPC**: Pipe-delimited, Base64-encoded protocol over `\\.\pipe\deckpilot-daemon`. WebSocket mirror at `ws://127.0.0.1:8080/ws`.
- **Discovery**: ToolHelp32 enumerates `ghostty.exe` PIDs, then probes them concurrently — one goroutine per PID — so a single stuck ghostty cannot push `LIST` past the daemon's 10s IPC deadline.

## Commands

### Responsibility Matrix

Each command has a single, well-defined responsibility:

| Concern                       | `show` | `watch` | `auto-approvals` | `hang-detect` |
|-------------------------------|--------|---------|------------------|---------------|
| Single session detail         | Yes    | -       | -                | -             |
| Multi-session overview        | -      | Yes     | -                | -             |
| Auto-send Enter on approval   | -      | -       | Yes              | -             |
| Detect hang + dump evidence   | -      | -       | -                | Yes           |

- **`show`** — read a specific session's buffer (view-only).
- **`watch`** — live dashboard of all sessions and their approval status (view-only).
- **`auto-approvals`** — send Enter automatically on approval prompts.
- **`hang-detect`** — out-of-band non-destructive hang monitor; auto-snapshots evidence to disk when a session hangs.

### `send` — Send a message

```bash
deckpilot send <session> [--tab T] <message...>
```

`--tab T` (right after the session) types into the selected tab. It uses the same selectors as `show --tab`. The tab is checked against the window's tab list first. Sending to a background tab requires Ghostty to advertise `features=input_tab_routing` in CAPABILITIES.

Sends text + Enter to the specified session. Compares buffer hash before and after sending; reports `accepted` (previously idle), `queued` (previously active), or `no-effect` (the buffer did not move). Unconfirmed sends remain explicitly marked as unconfirmed.

- Pauses the Watcher before queuing the command (prevents pipe I/O races).
- Slash commands (`/`-prefixed) send Enter twice to bypass TUI autocomplete.
- Automatically reverses MSYS2/Git Bash path conversion.

### `show` — Get session buffer (view-only)

```bash
deckpilot show [session] [--tail N] [--history] [--follow] [--tab T | --tabs]
```

Retrieves an individual session's buffer. **Never sends input or performs auto-approval.**
For auto-approval, use `deckpilot auto-approvals <session>`.

- Session name optional: auto-selects the last session used by this caller.
- `--tail N`: Show last N lines (default: 50).
- `--history`: Retrieve full scrollback instead of live buffer.
- `--follow` / `-f`: Poll every 2 seconds and print updates. Display-only — no approval.
- `--tab T`: Read a tab by zero-based index (`6`), padded Ghostty number (`006`), or full tab ID from `--tabs` (`t_006` or `id=t_006`). Padded numbers require Ghostty with the `display_tab_ids` capability. For older windows, use the index or ID reported by `--tabs`. Use the full ID for numbers without padding (for example, `t_100`). Combines with `--tail`, `--history`, or `--follow`. An unknown tab is an error.
- `--tabs`: List the window's tabs with their index, ID, and working directory. `*` marks the active tab. The index can shift when a tab closes. Ghostty keeps each open tab's ID, so the IDs can have gaps.

### `list` / `ls` — List sessions

```bash
deckpilot list
```

```
NAME        RUNTIME   STATUS
claude-01   winui3    idle
codex-02    wt        active
ghostty-39   winui3   stalled
```

`stalled` indicates the daemon's `IsHungAppWindow(hwnd)` probe returned TRUE — the OS-authoritative hang signal that `hang-detect` consults as its fast path.

A window with several tabs gets one line per tab under it. STATUS describes the
active (`*`) tab; each tab line says whether it is `working` (an agent spinner),
`open` (something running, e.g. an agent waiting for input), `shell` (back at a
prompt) or `unknown` (not readable). Read a tab with `show <session> --tab <TAB-ID>`.

```
ghostty-26144   26144  winui3  8m  active  agy --model gemini-4-neon-low
  tabs (* = active; read a tab with: deckpilot show ghostty-26144 --tab <TAB-ID>):
     INDEX  TAB ID  STATE  CWD
   * 0  t_002  open     C:\Users\me
     1  t_003  working  C:\Users\me
```

A launched window is reported dead ("agent exited and returned to the command
prompt") only when every tab is at a shell prompt, and it comes back on the next
`list` once something runs in it again.
Sessions launched through deckpilot also show the recorded agent, cwd, and
launch time. `--json` includes the same fields. Dead sessions carry the last
watcher error and last three terminal lines.

### `launch` — Start an agent

`launch` sends the prompt and waits for idle or stalled by default, then prints the last 15 lines. Run it with `run_in_background` from the main agent for completion notification. Use `--no-wait` to return after sending, `--wait-timeout 90m` to set the deadline, and `--wait-tail N` to change the output length. A timeout exits nonzero and prints the last screen. With `--into`, the new tab is monitored.

```bash
deckpilot launch <agent> <prompt...> [--cwd DIR] [--into SESSION] [--ready-timeout DURATION] [--shared-cwd] [--no-meta-prompt] [--no-wait] [--wait-timeout DURATION] [--wait-tail N]
```

Checks the agent CLI and configured launch flags first, then starts a Ghostty
window, waits for the shell and agent to be ready, and sends the prompt. The
ready wait defaults to two minutes. Set `--ready-timeout 3m` or
`DECKPILOT_READY_TIMEOUT=3m` to override it; the command-line value takes
precedence. On failure it saves the last buffer and closes the new Ghostty
window only when its session PID and executable can be verified unambiguously.
Prints the session name to stdout on success.

| Agent  | Command                                      | Ready string |
|--------|----------------------------------------------|--------------|
| claude | `claude --dangerously-skip-permissions`      | `bypass permissions` |
| sonnet | `claude --dangerously-skip-permissions --model sonnet` | `bypass permissions` |
| haiku  | `claude --dangerously-skip-permissions --model haiku`  | `bypass permissions` |
| codex  | `codex --dangerously-bypass-approvals-and-sandbox` | `›`     |
| gemini | `gemini`                                     | `>`          |

When launched from inside a git repository, `deckpilot launch` creates a
detached worktree under `~/.deckpilot/worktrees/` and runs the agent there by
default. This keeps auto-approved sessions away from the shared dirty worktree.
Use `--shared-cwd` only when the session must operate in the original working
tree.

If shell or agent readiness times out, the last full terminal buffer and
readiness observations are saved under `~/.deckpilot/launch-fail/`. A verified
new Ghostty session is closed after saving diagnostics. `deckpilot list` shows
agent, cwd, and launch time when metadata exists; dead entries show the watcher
error and last three output lines. `deckpilot prune <session>` removes tracking
only when the session is marked dead; it does not kill Ghostty.

#### Prompt persistence and `--no-meta-prompt`

By default, `deckpilot launch` records the prompt verbatim in two places so a hung session can be reconstructed without operator spelunking:

- `~/.deckpilot/launch-meta/<session>.json` — the `prompt` field (read by hang-detect's snapshot action to synthesise a `# resume_command:` line).
- `~/.deckpilot/hang-dumps/<ts>-<session>.log` — the `# original_prompt:` and `# resume_command:` lines, only written when the session actually hangs.

Both files are created with mode `0o600` so other accounts on shared POSIX hosts cannot read them. NTFS does not derive ACLs from the Unix mode bits, so on Windows the mode is intent rather than enforcement — protect the home directory through normal Windows ACLs if untrusted users share the box.

If the prompt itself contains tokens / API keys / other secrets, pass `--no-meta-prompt` to suppress prompt persistence entirely:

```bash
deckpilot launch claude --no-meta-prompt "deploy with $TOKEN"
```

When the flag is set:

- The launch-meta JSON stores `"prompt": ""` and `"redacted": true` — the prompt body never reaches disk.
- A subsequent hang-dump emits `# original_prompt: <redacted>` and a `# resume_command:` whose prompt argument is the literal placeholder `<REDACTED — supply manually>`. The operator must retype the real prompt when respawning.

### `watch` — Monitor sessions (view-only)

```bash
deckpilot watch [session] [--once] [--json]
```

Displays a live dashboard of all active sessions. **Does not send Enter or perform any approval.**
For auto-approval, use `deckpilot auto-approvals <session>`.

The `PENDING` column shows which sessions are awaiting approval input:

```
NAME              STATUS   PENDING              LAST-CHANGE  TAIL
claude-01         active   YES(Y/n)             15:04:03     "Allow edit to foo.ts? (Y/n)"
codex-02          idle     -                    15:03:45     "› ready"
```

Flags:
- `--once`: Take a single snapshot and exit (useful in scripts).
- `--json`: Output JSON Lines for machine consumption.

**Deprecated alias**: `deckpilot watch <session>` (with a session name argument) now emits a deprecation warning and runs in monitor-only mode. Use `deckpilot auto-approvals <session>` for auto-approval behavior. Suppress the warning with `DECKPILOT_SUPPRESS_DEPRECATION=1`.

### `auto-approvals` — Auto-approve prompts (alias: `approve`)

```bash
deckpilot auto-approvals <session> [--interval 2s] [--dry-run] [--verbose]
```

Monitors a session and automatically sends Enter when an approval prompt is detected. **This is the only command that sends Enter on its own.**

Detection patterns:
- `Action Required`
- `Enter to select`
- `Y/n`
- `Allow`
- `trust`
- `Waiting`

Flags:
- `--interval <duration>`: Polling interval (default: `2s`). Examples: `1s`, `500ms`.
- `--dry-run`: Detect prompts and log them, but **do not send Enter**.
- `--verbose`: Log the matched pattern name (e.g., `Prompt detected (matched: "Y/n")`).

Stop with Ctrl+C.

### `hang-detect` — External non-destructive hang monitor

```bash
deckpilot hang-detect <session> \
  [--cpu-threshold N]      # default 1.0  (percent)
  [--stall-seconds N]      # default 60
  [--probe-interval DUR]   # default 5s
  [--sample-interval DUR]  # default 500ms (CPU sample window)
  [--on-hang ACTION]       # default snapshot
  [--include-children | --no-include-children]
  [--once]                 # one probe and exit (diagnostic)
```

Runs as a separate process alongside the daemon. The daemon owns infrastructure and per-session status; `hang-detect` enforces a specific health policy on a single session and reacts when it trips.

Hang signal sources, in order of authority:

1. **OS fast path** — daemon's watcher polls `IsHungAppWindow(hwnd)` and surfaces `status: "stalled"` in `LIST`. `hang-detect` consults this first; if the OS already says hung, no heuristic is needed.
2. **Heuristic path** — root process tree below `--cpu-threshold` percent CPU AND no buffer change for `--stall-seconds`.

Available `--on-hang` actions (all strictly non-destructive — no kill is exposed):

| Action     | Behaviour                                                                 |
|------------|---------------------------------------------------------------------------|
| `notify`   | Log to stderr and fire idle hooks.                                        |
| `snapshot` | Dump PTY tail + full history + resume context to `~/.deckpilot/hang-dumps/`. (Default.) |
| `ctrl-c`   | Send SIGINT to the agent (soft recovery, agent may resume on its own).    |
| `tiered`   | `notify` → `snapshot` → `ctrl-c` in sequence so evidence is preserved before the interrupt changes screen state. |

`Stop-Process` is one shell invocation away if termination is truly required; deckpilot intentionally does not automate it because killing a hung agent loses its reasoning chain and queued input.

Live evidence (today): `~/.deckpilot/hang-dumps/20260426-203735-ghostty-39964.log` and `…-211445-ghostty-39796.log` were emitted automatically when those sessions stuck on `winshot.exe`.

#### Hang dump format (snapshot v2)

Each dump is a plain-text file at `~/.deckpilot/hang-dumps/<YYYYMMDD-HHMMSS>-<session>.log`, mode `0o600`, with this header followed by buffer tail and full history:

```
# deckpilot hang snapshot v2
# session: ghostty-39964
# root_pid: 39964
# process_count: 7
# cpu_percent: 0.10
# stall_since: 2026-04-26T20:36:12+09:00
# detected_at: 2026-04-26T20:37:35+09:00
# inferred_agent: claude
# app_runtime: winui3
# uptime: 41m12s
# status: stalled
# pipe_path: \\.\pipe\ghostty-winui3-ghostty-39964-39964
# launched_agent: claude
# launched_cwd: C:\Users\yuuji\deckpilot
# launched_at: 2026-04-26T19:56:23+09:00
# original_prompt: <one-line preview of the prompt, or `<redacted>` when --no-meta-prompt was set>
# resume_command: deckpilot launch claude "<full prompt>" --cwd "C:\Users\yuuji\deckpilot"
# --- buffer tail (200 lines) ---
…
# --- full history (HISTORY|0) ---
…
```

For sessions started outside `deckpilot launch`, the launch-metadata block is replaced by `# launched_by: external` and a `# resume_hint:` pointing the operator at the buffer tail.

### `notify` — Idle notification hooks

```bash
deckpilot notify <add|remove|list> [args]
```

Registers persistent hooks fired by the daemon when a session transitions from `active` to `idle`. Hooks survive daemon restarts (`~/.deckpilot/idle-hooks/`).

Hook types:

| Type                                    | Action                                          |
|-----------------------------------------|-------------------------------------------------|
| `stdout [message]`                      | Print to stdout when the session goes idle.     |
| `http <url> [method] [headers...]`      | Send HTTP request (default `POST`).             |
| `send <target_session> [message]`       | Send a message to another session.              |

Each hook accepts `--session <name>` to scope it to one session; without the flag it fires for every session.

```bash
deckpilot notify add stdout "Task completed"
deckpilot notify add http https://hooks.slack.com/webhook POST
deckpilot notify add send main-session "Background task finished" --session ghostty-39964
deckpilot notify list
deckpilot notify inbox --tail 20
deckpilot notify remove          # removes all (currently bulk-only)
```

Callback notifications are stored in `~/.deckpilot/notifications.jsonl` and
read with `deckpilot notify inbox`; they are not typed into an agent's prompt.
The inbox is append-only and retains its history until manually removed.

### `wait-idle` — Block until a session goes idle

```bash
deckpilot wait-idle <session> [--timeout=DUR] [--poll=DUR] [--tail N]
```

Blocks the calling process until the named session transitions to `idle`. Pairs naturally with background-task push notifications:

```bash
deckpilot launch claude "long-running refactor"
deckpilot wait-idle <session> && curl -X POST $SLACK_HOOK -d '{"text":"done"}'
```

`--tail N` prints the last N terminal lines when the wait ends. Idle means the
terminal returned to an idle state; it does not prove that the task is done.

### `cleanup` — Sweep on-disk artefacts

```bash
deckpilot cleanup [--days N] [--dry-run]
```

Sweeps two directories under `~/.deckpilot/` with deliberately different retention policies in one pass:

| Directory                       | Policy                                                                                   |
|---------------------------------|------------------------------------------------------------------------------------------|
| `~/.deckpilot/hang-dumps/`      | **Age-based.** Default `--days 3`. These are operational evidence; the value is the audit trail, not session liveness. |
| `~/.deckpilot/launch-meta/`     | **Liveness-based.** A meta file is deleted only if its session is no longer in the daemon's `LIST`. Age is irrelevant — a long-running session legitimately keeps its meta for weeks. If the daemon is unreachable, the launch-meta sweep is a conservative no-op (issue #29). |
| `~/.deckpilot/idle-hooks/`      | **Not swept.** User configuration registered via `deckpilot notify add`; lifecycle is exclusively `deckpilot notify remove` (issue #31). |

Recommended: add `deckpilot cleanup` to a daily scheduled task or shell profile.

### `shutdown` — Stop the daemon

```bash
deckpilot shutdown
```

Asks the singleton daemon to exit cleanly. The next deckpilot command will auto-spawn a fresh one.

### `version`

```bash
deckpilot version
```

Prints the embedded version, commit, and build time.

To build and update the CLI manually, run
`DECKPILOT_SKIP_DEPLOY=1 bash scripts/build.sh`, then copy the resulting
`deckpilot.exe` to `~/bin/deckpilot.exe`. A running daemon stays on the code
version that started it. Restarting it interrupts session monitoring, so only
do that when the interruption is acceptable.

## Smoke-testing a new build next to the current one

`DECKPILOT_INSTANCE=<name>` runs a second deckpilot daemon beside the default one:
its own daemon pipe, singleton mutex, log (`%TEMP%/deckpilot-daemon-<name>.log`),
idle hooks and notification inbox (`~/.deckpilot/instances/<name>/`), and no
WebSocket bridge. Both read the same Ghostty sessions and launch metadata.
`scripts/canary.sh` wraps this:

```bash
bash scripts/canary.sh build        # build the working tree as the canary (+ deckpilot-canary wrappers in ~/bin)
deckpilot-canary list               # the new build; plain `deckpilot` is still the current one
bash scripts/canary.sh smoke        # same read-only commands through both builds, exit codes compared
bash scripts/canary.sh stop         # stop the canary daemon
```

`deckpilot version` shows the instance and the build of the daemon it talks to.
Smoke checks never send input to a session.

## Caller Identification

`show` can omit the session name because deckpilot identifies the calling terminal automatically. Resolution priority:

1. `DECKPILOT_CALLER` environment variable (explicit override).
2. `WT_SESSION` (Windows Terminal tab/pane GUID) → `wt:<guid>`.
3. `GHOSTTY_SESSION` → `ghostty:<guid>`.
4. PPID (parent process ID) → `pid:<ppid>`.
5. `default` fallback.

Each `send` records `lastUsed[caller] = session`; subsequent `show` calls without an argument reuse it.

## Session Discovery

Two-stage fallback:

### 1. `.session` files (preferred)

```
%LOCALAPPDATA%\ghostty\control-plane\{winui3,win32,web}\sessions\*.session
%LOCALAPPDATA%\WindowsTerminal\control-plane\winui3\sessions\*.session
```

`key=value` records carrying `session_name`, `pipe_path`, `pid`, `hwnd`. The daemon validates each file by checking process liveness and pipe responsiveness; invalid files are auto-deleted. Windows Terminal entries are produced by `wt-sidecar`.

### 2. Process probing (fallback)

Windows ToolHelp32 enumerates `ghostty.exe` and probes the canonical pipe name `\\.\pipe\ghostty-{runtime}-ghostty-<pid>-<pid>`. Probes run **concurrently** (one goroutine per PID), so a single stuck ghostty cannot block the rest of the sweep — see *Recent Performance Improvements* below.

## Known Issues & Workarounds

### Ghostty CP drain race
**Symptom**: After sending a message, Enter is dropped and the buffer is not updated.
**Mitigation**: Hash the buffer before and after; if it has not changed within 200ms, retry `\r` up to 3 times.

### Slash-command autocomplete
**Symptom**: For `/`-prefixed commands, the first Enter is consumed by the TUI autocomplete menu.
**Mitigation**: When the message starts with `/`, send a second Enter 200ms later.

### TUI agent idle detection
**Symptom**: TUI agents (Claude Code etc.) constantly redraw cursor blink and statusbar, so the buffer never stabilises into `idle`.
**Mitigation**: Before sending the prompt, `launch` waits for an agent-specific Ready string (`>` or `›`), rather than idle.

### Legacy `RAW_INPUT` rejection
**Symptom**: Older Ghostty builds reject the `RAW_INPUT` IPC verb.
**Mitigation**: On `PARSE_ERROR`, fall back to `INPUT` (text-encoded).

### MSYS2 / Git Bash path conversion
**Symptom**: Slash-prefixed arguments are silently rewritten by Git Bash (e.g. `/help` → `C:/Program Files/Git/help`).
**Mitigation**: Detect known prefixes and reverse the conversion before writing to the pipe.

### `ghostty -e <cmd>` flake
**Symptom**: Debug builds of Ghostty crash the IO thread when launched with `-e`.
**Mitigation**: Launch `ghostty` with no args, wait for the shell prompt, then deliver the command over the pipe.

## Recent Performance Improvements

**2026-04-26 — Parallel discovery (`aef6646`).** `pipe.Discover`, called by the daemon's `LIST` handler and by `cmd/launch`'s `waitForNewSession`, used to probe every ghostty PID **serially**. Each probe carried `dialTimeout=2s` + `readDeadline=5s`, so two stuck ghostty processes were enough to push `refreshSessions` past the 10s IPC handler deadline; clients then saw `list: no response from daemon` and the 15s `waitForNewSession` budget routinely missed freshly-launched sessions.

`probePIDsConcurrent` now fans out one goroutine per PID and preserves PID-input order so callers stay deterministic. Live smoke after the fix: `deckpilot ls` returns in **36ms** against the rebuilt binary, even with a previously-blocking ghostty in the set.

Coverage: `pipe/discovery_concurrent_test.go` exercises parallelism, slow-probe isolation, failure dropping, and the empty-input fast path. Full suite runs green under `-race`. Background: `logs/2026-04-26_bugfix.md`.

## IPC Protocol

The daemon listens on `\\.\pipe\deckpilot-daemon`:

| Command | Wire format                                  | Response                                  |
|---------|----------------------------------------------|-------------------------------------------|
| `PING`  | `PING`                                       | `PONG`                                    |
| `SEND`  | `SEND\|<name>\|<base64msg>\|<caller>`        | `OK\|ack\|<id>` or `OK\|sent\|no_ack`     |
| `LIST`  | `LIST`                                       | `OK\|<json>`                              |
| `SHOW`  | `SHOW\|<name>\|<mode>\|<caller>`             | `OK\|<base64content>\|<status>`           |
| `TAIL`  | `TAIL\|<lines>` (sent to the session pipe)   | streamed buffer tail                      |
| `HISTORY` | `HISTORY\|0` (sent to the session pipe)    | full scrollback                           |

## WebSocket Endpoint

The daemon also exposes a JSON WebSocket mirror.

- **URL**: `ws://127.0.0.1:8080/ws` (Localhost ONLY)
- **Flag**: `deckpilot daemon --ws-port <N>` (default `8080`, `0` to disable)
- **Protocol**: One JSON object per frame.

### Commands (Client → Server)

| Cmd      | Fields                                  | Description                       |
|----------|-----------------------------------------|-----------------------------------|
| `INPUT`  | `session`, `msg` (base64), `from`       | Send message + Enter              |
| `SHOW`   | `session`, `mode` (`buffer`/`history`)  | Get session buffer                |
| `STATE`  | `session`                               | Get session status                |
| `LIST`   | (none)                                  | List active sessions              |
| `PING`   | (none)                                  | Connection heartbeat              |

### Responses (Server → Client)

Always a JSON object with `cmd`, `ok` (bool), and a payload.

```json
{ "cmd": "LIST", "ok": true,
  "data": [ { "name": "ghostty-1234", "status": "idle" } ] }
```

```json
{ "cmd": "INPUT", "ok": false, "error": "session not found: foo" }
```

## Changelog

See [CHANGELOG.md](./CHANGELOG.md) for the full history of changes.

Recent highlights (2026-06-04):

- Daemon singleton + self-watchdog — defense-in-depth hang recovery (named `Global\` mutex blocks ghost siblings; an in-process watchdog exits a hung daemon so the next invocation respawns it).
- `cleanup --worktrees` — opt-in orphan worktree sweep under `~/.deckpilot/worktrees/` (daemon-gated, conservative no-op when the daemon is down).
- Launch retry with auto-kill — `deckpilot launch` no longer leaks Ghostty windows on `submit_failed_stuck`; failed exit paths kill the leaked PID so caller retries stay idempotent.
- `conduct` — watch a markdown checklist and dispatch a `deckpilot launch` per unchecked `- [ ]` line for markdown-driven agent dispatch.

## License

MIT

### Tabs

```powershell
deckpilot tab new ghostty-123
deckpilot launch codex "Inspect the project" --into ghostty-123 --cwd C:\project
deckpilot show ghostty-123 --tabs
deckpilot show ghostty-123 --tab id=t_001
deckpilot tab close ghostty-123 id=t_001
```
`--into` requires Ghostty `input_tab_routing`. Tab IDs or indices can be used to close tabs; the last tab cannot be closed. Launch leaves the new tab open if startup needs attention.
When a trust dialog appears during `--into`, startup stops for manual action in that tab. After upgrading, restart an older daemon before using the new commands.
