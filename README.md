# amux — terminal multiplexer for human+agent workflows

[![CI](https://github.com/weill-labs/amux/actions/workflows/ci.yml/badge.svg)](https://github.com/weill-labs/amux/actions/workflows/ci.yml)

*Picture a terminal split into panes — each running an agent, possibly on a different machine. Can one agent reliably command another, wait for the result, and read it back, while the human watches it all happen?*

GUIs force screenshots and vision models. Headless APIs cut the human out. **amux** is a shared TUI grid where humans use keybindings and agents use CLI commands. Same panes, same state.

Structured JSON capture, blocking waits, and push-based events — no polling, no screen-scraping.

![amux demo](demo/hero.gif)

## How it works

The VT emulator's parsed state is the source of truth, rendered two ways:

```
PTY output (raw bytes)
       ↓
   VT emulator (parsed state) ← source of truth
       ↓                ↓
  ANSI rendering    structured output
  (for humans)      (for agents)
```

Retained pane history is server-owned. Clients hydrate that history on attach and keep their own local copy-mode state (scroll position, search, selection) on top of it. That means history survives detach/reattach, hot reload, and crash recovery, while each viewer can still browse independently. A hot reload keeps history whole, with its colors and soft wraps. Crash recovery restores a fresh shell for each local pane and the newest 5,000 lines of history as plain text, and the last visible screen is only replayed when the checkpointed pane was already idle at a shell prompt.

## Install

Install the latest release (macOS and Linux, amd64 and arm64) into `~/.local/bin`:

```bash
curl -fsSL https://raw.githubusercontent.com/weill-labs/amux/main/scripts/install-release.sh | bash
```

Pass `--version v0.6.0` to pin a release or `--bin-dir DIR` to install elsewhere. Or use Homebrew:

```bash
brew install weill-labs/tap/amux
```

On first server start, `amux` installs its `amux` terminfo entry into `~/.terminfo`.
This requires `tic` from ncurses. You can also run it explicitly:

```bash
amux install-terminfo
```

Then run `amux` to start a session, press `Ctrl-a ?` for the keyboard shortcuts, and run `amux doctor` if anything looks wrong.

### Build from source

To run the latest `main`, build it with Go 1.26 or newer (the version in `go.mod`):

```bash
git clone https://github.com/weill-labs/amux.git
cd amux
make install
```

`make install` runs `scripts/install.sh`, which:

- builds `amux`, stamping the commit and the nearest release tag, so `amux version` prints something like `amux 0.6.0-12-gabc1234 build: abc1234`
- on macOS, ad-hoc code-signs the binary so the system lets it run
- installs the `amux` terminfo entry
- replaces `~/.local/bin/amux` atomically; running clients and servers hot-reload onto the new binary, and it asks first if a live session cannot reload onto it

`go install github.com/weill-labs/amux@latest` does not work: amux depends on forks of `charmbracelet/ultraviolet` and `charmbracelet/x/ansi` through `replace` directives in `go.mod`, and `go install` refuses modules with `replace` directives. Use a release or build from a clone.

## Quick Start

**Human**

```bash
# Start or reattach to the main session
amux

# Or create a named session
amux new my-project

# Or target an existing named session directly
amux -s my-project
```

**Agent**

```bash
# Inspect the session as structured JSON
amux capture --format json

# Send a command to a pane and wait for it to finish
amux send-keys pane-1 "make test" Enter
amux wait exited pane-1

# Hand a task to an agent pane once its screen goes quiet
amux wait idle pane-31 --timeout 30s
amux send-keys pane-31 "Fix the auth timeout bug" Enter

# Broadcast the same command to multiple panes
amux broadcast --panes pane-1,pane-2 "make test" Enter

# Subscribe to state changes
amux events --filter idle
```

See the [CLI Reference](#agent-api-1) for the full command surface. Supervising other coding agents (Claude Code, Codex)? See [Monitoring agent panes](docs/monitoring-agent-panes.md).

## Agent API

Every operation is a single CLI call — no libraries, no SDK, language-agnostic.

### Structured Capture

Capture the full session state as structured JSON:

```bash
amux capture --format json
amux capture --history --format json
```

Full-session capture reads server-owned pane state by default and does not
require an attached interactive client. Use `--client` when you need the
attached client's displayed view, including client-local overlays. With
`--format json`, `--client` returns the client's JSON capture instead, which
adds client-local state the server does not track: the top-level `ui` object
(for example `display_panes` and `input_idle`) and each pane's `copy_mode`.

Returns a JSON object with session metadata, window info, and per-pane state:

```json
{
  "session": "my-project",
  "window": {"id": 1, "name": "main", "index": 1},
  "width": 200, "height": 50,
  "panes": [
    {
      "id": 1,
      "name": "pane-1",
      "active": true,
      "zoomed": false,
      "host": "local",
      "task": "",
      "meta": {
        "prs": [42],
        "issues": ["LAB-338"]
      },
      "color": "f5e0dc",
      "position": {"x": 0, "y": 0, "width": 100, "height": 49},
      "cursor": {"col": 12, "row": 24, "hidden": false, "style": "block", "blinking": true},
      "terminal": {
        "alt_screen": false,
        "foreground_color": "ffffff",
        "background_color": "000000",
        "cursor_color": "ffffff",
        "mouse": {"tracking": "none", "sgr": false}
      },
      "content": ["$ make test", "PASS", "ok  github.com/weill-labs/amux 5.432s", "$ ▊"],
      "exited": true,
      "exited_since": "2025-06-15T10:30:01Z",
      "idle": true,
      "idle_since": "2025-06-15T10:30:00Z",
      "current_command": "bash",
      "last_output": "2025-06-15T10:29:58Z"
    }
  ]
}
```

`terminal.palette` is left out by default; `--palette` adds it, with all 256 entries as hex in stable ANSI index order. Pane JSON also carries a nested `meta` object (raw kv store plus `task`, `git_branch`, `pr`, `tracked_prs`, `tracked_issues`); the legacy top-level `task`, `git_branch`, and `pr` fields remain for compatibility. Capture JSON is additive — ignore unknown fields so future releases can extend the schema without breaking parsers.

Each pane also lists its styled text in `styles`: one string per stretch of a row drawn with anything but the default style, as `"<row>:<col> <style>: <text>"`. `row` indexes `content` and `col` is the cell column, both from 0 (a wide character takes two columns but appears once in the text); the style is space-separated attributes (`bold`, `dim`, `italic`, `underline`, `reverse`, `strikethrough`) then `fg=` and `bg=` colours, each an ANSI name (`red`, `bright_black`) or six-digit hex (`cba6f7`). Text in the default style is not listed, so a plain pane has no `styles` key:

```json
"content": ["❯\u00a0 make install"],
"styles": ["0:8 dim: install"]
```

Here `make ` is typed and `install` is Claude Code's dim completion: without `styles` the two read the same. Default-style spaces between two stretches of one style join them (`"0:3 dim: take the symlink test"`), and blanks at the end of a row are not listed unless reverse video (a drawn cursor). The style never holds a colon, so the first `": "` ends it: `jq -r '.styles[]? | capture("^(?<row>\\d+):(?<col>\\d+) (?<style>[^:]*): (?<text>.*)$")'`. With `--history`, `history_styles` lists the styled text of `history`, and `--rewrap` lists none. `--no-styles` leaves both fields out, giving the JSON capture had before styles.

Single-pane, history, and per-pane scrollback variants follow the same pattern:

```bash
amux capture --format json pane-1     # one pane
amux capture --history pane-1         # retained scrollback + visible screen
amux capture --history --rewrap 120 pane-1   # reflow narrow rows to a wider width
```

`--history` prepends each pane's retained scrollback; `--rewrap` rewraps rows to another width, joining rows only where the text soft-wrapped. amux keeps up to `scrollback_limit_bytes` of history per pane (default 20 MB, at least 30,000 lines of 80 columns), evicting the oldest first. As in Ghostty, history and screen rewrap when a pane's width changes: soft-wrapped lines join up or wrap again, and hard line breaks stay. The [CLI Reference](#agent-api-1) lists every capture variant. Capture is server-side by default; `--client` captures what an attached client is currently displaying.

Because retained history is server-owned, `capture --history` works after detach/reattach, after `reload-server`, and after crash recovery, and it does not require an attached interactive client. Copy mode remains per-client UI state over that shared history.

### Wait Commands

Block until a condition is met — no polling. The signals come in two families:
**output quiescence** (`wait idle` — the pane's screen output has settled for
`--settle`, default `2s`) and **foreground process** (`wait exited` / `wait busy`,
read from the terminal's foreground process group). `wait ready` requires both;
`wait content` waits for a substring; and `wait layout` / `wait clipboard` /
`wait checkpoint` / `wait ui` block on generation counters. All accept
`--timeout`. See the [CLI Reference](#agent-api-1) for the full list with default
timeouts.

### Event Stream

Subscribe to real-time session events as NDJSON:

```bash
amux events [--filter layout,idle,busy,exited,client-connect,client-disconnect,display-panes-shown,choose-window-shown] [--pane pane-1] [--client client-1] [--throttle 50ms] [--no-reconnect]
```

Use `amux list-clients` to discover attached client IDs for `send-keys --client`, `--client` event filters, and `wait ui`. With several clients attached, `send-keys --via client` defaults to the one marked in the `OWNER` column; `wait ui` and `cursor ui` need `--client`.

```json
{"type":"layout","ts":"2025-06-15T10:30:00.123Z","generation":42,"active_pane":"pane-1"}
{"type":"terminal","ts":"2025-06-15T10:30:00.200Z","pane_id":1,"pane_name":"pane-1","host":"local","cursor":{"col":12,"row":24,"hidden":false,"style":"bar","blinking":false},"terminal":{"alt_screen":true,"foreground_color":"112233","background_color":"445566","cursor_color":"778899","hyperlink":{"url":"https://example.com"},"mouse":{"tracking":"none","sgr":false},"palette":["000000","800000","008000","808000","000080","800080","008080","c0c0c0"]}}
{"type":"idle","ts":"2025-06-15T10:30:01.456Z","pane_id":2,"pane_name":"pane-2","host":"local"}
{"type":"busy","ts":"2025-06-15T10:30:05.789Z","pane_id":2,"pane_name":"pane-2","host":"local"}
{"type":"exited","ts":"2025-06-15T10:30:07.850Z","pane_id":2,"pane_name":"pane-2","host":"local"}
{"type":"client-connect","ts":"2025-06-15T10:30:05.900Z","client_id":"client-2"}
{"type":"client-disconnect","ts":"2025-06-15T10:30:06.000Z","client_id":"client-2","reason":"explicit-detach"}
{"type":"reconnect","ts":"2025-06-15T10:30:06.000Z"}
```

The terminal-event example above abbreviates `terminal.palette`; the real event payload always includes all 256 entries.

Event types: `layout`, `output`, `terminal`, `idle`, `busy`, `exited`, `client-connect`, `client-disconnect`, plus a client-generated `reconnect`. `idle`/`busy` are screen-quiet transitions; `exited` is the process-based signal that no foreground process remains; `terminal` fires when preserved pane metadata changes (cursor style, colors, hyperlink, alt-screen, palette). New subscribers receive the current state as an initial snapshot (including attached clients as `client-connect` events), so nothing is missed between subscribe and the first event. Output events are throttled per pane (`--throttle`, default 50ms; `0s` disables); other events pass through immediately. The stream auto-reconnects with backoff unless `--no-reconnect` is set.

### Monitoring Agent Panes

`idle`/`busy` track screen output, so an agent TUI that finished its turn, one
blocked on a permission prompt, and one asking a question all read as `idle`.
To tell them apart, read the agent's screen;
[docs/monitoring-agent-panes.md](docs/monitoring-agent-panes.md) covers the
signals amux provides and how to parse an agent's screen.

### Agent Loop Example

```bash
#!/usr/bin/env bash
# Agent loop: run a command, wait for it to finish, inspect the result.

PANE="pane-1"

# 1. Send a command to the pane
amux send-keys "$PANE" "make test" Enter

# 2. Wait for the command to start (pane becomes busy)
amux wait busy "$PANE" --timeout 5s

# 3. Wait for it to finish (pane exits back to its shell)
amux wait exited "$PANE" --timeout 120s

# 4. Capture the result as structured JSON
output=$(amux capture --format json "$PANE")

# 5. Parse with jq and decide what to do next
exit_line=$(echo "$output" | jq -r '.panes[0].content[-2]')
if echo "$exit_line" | grep -q "FAIL"; then
  echo "Tests failed — reading output for diagnostics"
  echo "$output" | jq -r '.panes[0].content[]'
else
  echo "Tests passed"
fi
```

## Why amux?

**Why not tmux + scripts?**
`tmux capture-pane` returns raw text with ANSI escape codes. Parsing it requires regex heuristics that break across terminal widths and applications. amux returns structured JSON with metadata (idle state, cursor position, process info, layout coordinates).

**Why not tmux control mode?**
Control mode still delivers raw pane content and requires polling. amux has blocking waits (`wait idle`, `wait content`) and push-based events — an agent subscribes once and reacts to state changes without polling.

**Why not headless (expect/pexpect)?**
Headless tools cut the human out of the loop. Humans and agents work better on a shared screen. Both see the same panes, both can act on them.

**Does amux support all tmux features?**
No, and it doesn't aim to. amux implements what matters for human+agent pairing: splits, windows, zoom, searchable choosers, and the agent API. If you need tmux's full feature set (session groups, advanced hooks), use tmux.

## CLI Reference

All commands accept `-s <session>` to target a specific session. Panes are referenced by name (`pane-1`) or numeric ID (`1`). Prefix matches are also supported.
The public CLI keeps one command path per concept: target sessions with `-s`, create panes with `spawn`, inspect history with `log`, and reorder layouts with `move` or `swap`.

### Session

| Command | Description |
|---------|-------------|
| `amux` | Start or attach to the selected session (`main` by default) |
| `amux new [name]` | Start or attach to a named session |
| `amux status` | Show pane/window summary |
| `amux version` | Show build version |
| `amux reload-server` | Hot-reload the server (preserves panes) |
| `amux kill-server [--force]` | Stop the session's server and close its panes. The session is not recovered or resumed later, as it would be after a crash. Refuses while clients are attached unless `--force`, and fails if no server is running |

### Pane Management

| Command | Description |
|---------|-------------|
| `amux list [--no-cwd] [--json]` | List panes with metadata (including cwd by default, and the Claude Code, Codex or Antigravity agent in each pane) |
| `amux spawn [--auto] [--at <pane>] [--window <name\|id>] [--vertical\|--horizontal] [--root] [--focus] [--name NAME] [--task TASK] [--color COLOR]` | Create a new pane using default spawn, column-fill auto spawn, or targeted split placement |
| `amux focus <pane\|direction>` | Focus by name, ID, or direction (left/right/up/down/next) |
| `amux zoom [pane]` | Toggle zoom on a pane |
| `amux kill [pane]` | Kill a pane (default: active) |
| `amux send-keys (<pane>\|--window <index\|name>) [--via pty\|client] [--client <id>] [--wait ready\|ui=input-idle] [--timeout <duration>] [--delay-final <duration>] [--submit] [--hex] <keys>...` | Send keystrokes to a pane; `--submit` pastes the text, then presses Enter |
| `amux broadcast (--panes <pane,pane,...> \| --window <index\|name> \| --match <glob>) [--hex] <keys>...` | Send the same keystrokes to multiple panes |
| `amux swap <p1> <p2> [--tree]` | Swap two panes, or their root-level groups with `--tree` |
| `amux swap forward\|backward` | Swap active pane with neighbor |
| `amux move <pane> up\|down` | Move a pane one slot within its split group |
| `amux move <pane> --before\|--after <target>` | Move a pane before or after another, reordering siblings when they share a split group |
| `amux move <pane> --to-column <target>` | Move one pane into the target pane's column, appending at the bottom |
| `amux move <pane> --to-window <name\|index> [--auto]` | Move a running pane to another window without restarting it |
| `amux rotate [--reverse]` | Rotate pane positions |
| `amux equalize [--vertical\|--all]` | Rebalance root columns, rows within columns, or both |
| `amux respawn <pane>` | Restart a local pane with a fresh shell in the same slot |
| `amux copy-mode [pane] [--wait ui=copy-mode-shown] [--timeout <duration>]` | Enter copy/scroll mode |
| `amux lead [pane]` / `amux lead --clear` | Set or clear the lead pane |
| `amux meta set <pane> key=value...` | Set pane metadata |
| `amux meta get <pane> [key]` | Read pane metadata |
| `amux meta rm <pane> key...` | Remove pane metadata keys |
`move` first checks whether both panes are siblings in the same split group. When they are, it reorders only that group. Otherwise it falls back to the existing root-level-group behavior, so moving `pane-3` can still move an entire column or row when the panes are in different branches.
`move up` and `move down` are shorthand for nudging a pane one slot earlier or later within its current split group.
`move --to-column` instead moves exactly one pane into the target pane's logical column and appends it to the bottom of that stack.
`move --to-window` takes a pane from any window and adds it to the named one as a new column at the right edge, or, with `--auto`, where `spawn --auto --window` would put a new pane. Its process keeps running and sees only a resize. The active window and the target's focus and zoom stay as they are, except that moving the last pane out of a window closes that window, and if you were viewing it, shows the target. If the pane does not fit, the command fails and nothing moves.
`spawn` is the canonical pane-creation command. Use plain `spawn` for the default vertical split path, `spawn --auto` for column-fill placement that rebalances after each insert, `spawn --window ...` to target another window's active pane, and `spawn --auto --window ...` to run auto-placement in that window. Use `spawn --at ...` for targeted pane splits. These layout mutations keep focus unless you add `--focus`. When the active pane is zoomed, they preserve the zoom and keep the focused pane unchanged unless `--focus` is set.
Higher-level prompt delegation now lives at the script layer: compose `wait idle`, `send-keys`, `wait busy`, and `wait exited` or `wait ready` to match the workflow you want.

`broadcast` sends the same keys to several panes in one command. Choose the targets with exactly one selector: `--panes` takes a comma-separated list of pane names or IDs from any window, `--window` targets every pane in one window, and `--match` takes a shell glob matched against pane names (for example `--match 'worker-*'`). Keys are written as for `send-keys`, with `--hex` for raw bytes, and a pane named twice receives them once. It prints the byte count and the panes that received the keys. If a named pane or window does not exist, or nothing matches the glob, it fails and sends nothing.

`rotate` moves every pane in the active window one slot forward in layout order, and the last pane wraps to the first slot; `--reverse` goes the other way. The slots keep their sizes, so each pane is resized to fit its new slot.

### Agent API

| Command | Description |
|---------|-------------|
| `amux capture [pane]` | Capture screen output (text) |
| `amux capture --client [pane]` | Capture the attached client's displayed screen |
| `amux capture --client --format json [pane]` | JSON capture from the attached client, including its UI state (`ui`) and pane `copy_mode` |
| `amux capture --history <pane>` | Capture retained scrollback plus visible screen |
| `amux capture --history --rewrap <width> <pane>` | Best-effort rewrap retained history and visible content to a wider width |
| `amux capture --format json [pane]` | Structured JSON capture, with styled text listed in `styles` |
| `amux capture --format json --no-styles [pane]` | Structured JSON capture without `styles` |
| `amux capture --format json --palette [pane]` | Structured JSON capture with the 256-entry `terminal.palette` |
| `amux capture --history --format json` | Full-session JSON with separate `history` and visible `content` per pane |
| `amux capture --history --format json <pane>` | Pane JSON with separate `history` and visible `content` |
| `amux capture --history --rewrap <width> --format json <pane>` | Pane JSON rewrapped to the requested width |
| `amux capture --ansi [pane]` | Capture with ANSI escape codes |
| `amux capture --colors` | Capture border color map |
| `amux wait idle <pane> [--settle 2s] [--timeout 60s]` | Block until pane VT output quiesces |
| `amux wait ready <pane> [--timeout 10s]` | Block until pane VT output settles and no foreground process remains |
| `amux wait exited <pane> [--timeout 5s]` | Block until pane has no foreground process |
| `amux wait busy <pane> [--timeout 5s]` | Block until pane has a foreground process |
| `amux wait content <pane> <substring> [--timeout 10s]` | Block until substring appears in pane |
| `amux wait layout [--after N] [--timeout 3s]` | Block until layout generation > N |
| `amux wait clipboard [--after N] [--timeout 3s]` | Block until clipboard content changes |
| `amux wait checkpoint [--after N] [--timeout 15s]` | Block until a crash checkpoint write completes |
| `amux wait ui <event> [--client id] [--after N] [--timeout 5s]` | Block until a client-local UI state is reached |
| `amux cursor ui [--client id]` | Show current client UI generation counter |
| `amux cursor layout` | Show current layout generation counter |
| `amux cursor clipboard` | Show current clipboard generation counter |
| `amux events [--filter type,...] [--pane ref] [--client id] [--throttle 50ms] [--no-reconnect]` | Stream events as NDJSON (output throttled, auto-reconnect by default) |
| `amux list-clients` | List attached clients and client-local UI state |
| `amux log clients` | Show recent client attach/detach history |
| `amux log panes` | Show recent pane create/exit history with exit cwd, git branch, and reason |

`log clients` and `log panes` each keep the last 100 events in server memory, so they start empty again after the server restarts or hot-reloads. `log clients` lists attach and detach events with the client ID, terminal size, and the reason for each detach. `log panes` lists pane creation and exit with the pane's last working directory, git branch, and exit reason (for example `killed`), which helps work out what a pane was doing after it is gone.

### Windows

| Command | Description |
|---------|-------------|
| `amux new-window [--name NAME]` | Create a new window |
| `amux close-window` | Close the active window |
| `amux list-windows` | List all windows |
| `amux select-window <index\|name>` | Switch to a window |
| `amux next-window` | Switch to next window |
| `amux prev-window` | Switch to previous window |
| `amux last-window` | Switch to the previously active window |
| `amux rename-window <name>` | Rename the active window |
| `amux resize-window <cols> <rows>` | Resize window to given dimensions |

## Keybindings

Default prefix: `Ctrl-a`.

| Key | Action |
|-----|--------|
| `Ctrl-a \` | Root-level split left/right |
| `Ctrl-a -` | Split active pane top/bottom |
| `Ctrl-a \|` | Split active pane left/right |
| `Ctrl-a _` | Root-level split top/bottom |
| `Ctrl-a a` | Spawn pane in column-fill order |
| `Ctrl-a x` | Kill active pane |
| `Ctrl-a X` | Close active window |
| `Ctrl-a z` | Toggle zoom on active pane |
| `Ctrl-a }` / `Ctrl-a {` | Swap active pane with next/previous |
| `Ctrl-a o` | Cycle focus to next pane |
| `Ctrl-a h/j/k/l` | Focus left/down/up/right |
| `Ctrl-a arrow keys` | Focus in arrow direction |
| `Alt-h/j/k/l` | Focus left/down/up/right (no prefix) |
| `Ctrl-a H/J/K/L` | Resize pane left/down/up/right |
| `Ctrl-a =` | Equalize root column widths |
| `Ctrl-a [` | Enter copy/scroll mode |
| `Ctrl-a c` | Create new window |
| `Ctrl-a n` / `Ctrl-a p` | Next/previous window |
| `Ctrl-a ;` | Last active window |
| `Ctrl-a .` | Rename active pane |
| `Ctrl-a q` | Show pane labels for quick jump |
| `Ctrl-a ?` | Toggle the keyboard shortcuts panel (any key closes it) |
| `Ctrl-a 1-9` | Select window by number |
| `Ctrl-a r` | Hot reload (re-exec binary) |
| `Ctrl-a d` | Detach from session |
| `Ctrl-a Ctrl-a` | Send literal Ctrl-a |

## Configuration

Config file: `~/.config/amux/config.toml` (or set `AMUX_CONFIG` env var).

Theme icon modes, status styles, Nerd Font caveats, and fallback guidance are
covered in [docs/themes.md](docs/themes.md).

For attach-time terminal capability negotiation, you can override auto-detection
with `AMUX_CLIENT_CAPABILITIES`. Use a comma-separated list of capability names:
`kitty_keyboard`, `hyperlinks`, `rich_underline`, `cursor_metadata`,
`prompt_markers`, `graphics_placeholder`. Special values: `all`,
`legacy`/`none`, and `-name` or `!name` to disable a specific capability.
amux recognizes kitty, Ghostty, WezTerm, iTerm2 and VS Code (including forks
such as Cursor). In VS Code it turns on `hyperlinks` only, and drops this
machine's own name from `file://` links, which VS Code cannot open with it.

### Session

```toml
scrollback_limit_bytes = 20000000  # optional: memory each pane's history may hold (default: 20 MB; 0 keeps none; "unlimited")
scrollback_lines = 5000            # optional: also cap history at this many lines (default: no line cap, must be >= 1)
```

### Rendering

```toml
[render]
scroll_regions = "auto"    # optional: auto | off (default: auto)
```

With `auto`, when a full-width or zoomed pane scrolls, the client asks the
terminal to scroll those rows (DECSTBM + SU) and redraws only the new lines,
instead of redrawing every row. Set `off` if a terminal draws scrolling panes
wrongly; every row is then redrawn as before.

```toml
[theme]
busy_icon = "spinner"      # optional: spinner | static (default: spinner)
```

With `spinner`, a pane's status icon is a green animation while the pane is
producing output and returns to its normal icon and colors after 2 seconds of
quiet. Output that only answers your own clicks, pointer moves or typing does
not start it. Set `static` to keep the normal icons at all times. `amux capture`
always shows the static icons.

### Crash Recovery

```toml
[restore]
resume_agents = true       # optional: resume each pane's Claude Code or Codex session after a crash or reboot (default: false)
```

When the server crashes or the machine reboots, amux restores each session
from its crash checkpoint with fresh shells. With `resume_agents = true`, a
pane that was running Claude Code also gets `claude --resume <session>` typed
into its shell once the prompt is up, and a pane that was running Codex gets
`codex resume <session>`. The command keeps the original launch flags (such
as `--model`, `--dangerously-skip-permissions` or `--yolo`) but not the
prompt, and runs in the pane's directory. The resumed session waits at its
prompt: amux sends it no input. A hot reload never does this, because the
panes' processes keep running through it.

amux skips the resume, logs the reason in the server log (`"event":"agent_resume"`)
and leaves the plain shell when the session ID is unknown or its transcript no
longer exists.

Codex records no session ID per process, so amux matches a Codex pane to a
session from Codex's session logs (`$CODEX_HOME/sessions`, default
`~/.codex/sessions`): the pane's session is the only interactive Codex
session in its directory written to since the pane's `codex` started. Because
resuming the wrong session is worse than resuming none, amux leaves a Codex
pane unmatched, and skips its resume, when another interactive `codex`
process on the machine runs in the same directory, when two sessions there
qualify, or when none does (for example a session that has been idle since
`codex` started, unless it was started as `codex resume <id>`). Give each
Codex worker its own directory, such as a git worktree, to have it resumed.

Antigravity panes come back as plain shells; amux does not resume them.

### Debugging

```toml
[debug]
pprof = true               # optional: expose net/http/pprof on a per-session Unix socket
```

When enabled, the server listens on `/tmp/amux-$UID/<session>.pprof` with mode `0600`
and serves the standard `net/http/pprof` handlers over that Unix socket.

Interactive clients also publish pprof on per-process sockets at
`/tmp/amux-$UID/<session>.client.<pid>.pprof`. The most recently attached client
is aliased at `/tmp/amux-$UID/<session>.client.pprof`, which is what the CLI
debug wrappers use.

Useful wrappers:

```bash
amux debug goroutines
amux debug goroutines --summary
amux debug heap
amux debug heap --raw > heap.pprof
amux debug profile --duration 30s > cpu.pprof.gz
amux debug info
amux debug socket
amux debug scrollback
amux debug client-goroutines
amux debug client-heap
amux debug client-profile --duration 30s > client-cpu.pprof.gz
```

`amux debug scrollback` estimates how much memory each pane's scrollback uses. For every pane it shows the size, the byte and line limits, the history line count, and an estimated byte total, followed by session totals and a breakdown into history pages and screen buffers. Use it to find the pane responsible when the server's memory grows. Like the other wrappers, it needs `[debug] pprof = true`.


## AI Agent Support

### Let Claude Code or Codex drive amux

The repo ships an agent skill, [`.agents/skills/amux`](.agents/skills/amux/SKILL.md), that teaches a coding agent the amux CLI: capturing panes as JSON, sending keys to other agents, waiting for them, and watching events. Install it where your agent looks for user skills:

```bash
git clone --depth 1 https://github.com/weill-labs/amux.git /tmp/amux-src

# Claude Code
mkdir -p ~/.claude/skills && cp -R /tmp/amux-src/.agents/skills/amux ~/.claude/skills/

# Codex
mkdir -p ~/.agents/skills && cp -R /tmp/amux-src/.agents/skills/amux ~/.agents/skills/
```

Start the agent inside an amux pane and ask it to, for example, "split a pane, run the tests there, and tell me when they pass". Agents running inside amux see `AMUX_SESSION` and `AMUX_PANE` in their environment, which is how the skill knows it can reach the other panes. For Claude Code, the skill's optional SessionStart hook names each session after its pane; see [Opt-in: name Claude sessions after their pane](.agents/skills/amux/SKILL.md#opt-in-name-claude-sessions-after-their-pane).

### Working on amux with an agent

Shared repo guidance lives in [AGENTS.md](AGENTS.md). This is the instruction file for coding agents in this repo.

- Claude Code also loads repo automation from `.claude/settings.json` and `.claude/hooks/`.
- Codex reads `AGENTS.md` and can discover repo skills from `.agents/skills/`.
- `make setup` installs the repo Git hooks for everyone. It is not Claude-specific.
- Optional for Codex users: trust the repo, then install the OpenAI Docs MCP server with `codex mcp add openaiDeveloperDocs --url https://developers.openai.com/mcp`.

## License

MIT
