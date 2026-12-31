---
name: amux
description: >
  Interact with amux, an agent-centric terminal multiplexer. Use this skill whenever
  the user mentions amux panes, capturing pane output, delegating tasks to agents in
  panes, monitoring agent progress, typing keys into panes, or managing terminal
  layouts. Also trigger when AMUX_SESSION is set in the environment and the user
  wants to interact with other panes or agents, or when the agent needs to know
  which pane or agent session it runs in. Covers: JSON capture for structured
  pane inspection, send-keys for delegating to agents (codex, claude, grok),
  wait primitives for monitoring, orchestration scripts, and event streaming.
---

# amux — Agent Orchestration Skill

amux is a terminal multiplexer designed for AI agents. It runs a background server that owns PTYs, while clients connect over a Unix socket. This skill covers using amux as an orchestration layer — capturing pane content, delegating tasks, and monitoring agent progress.

## You Are Running Inside amux

If `AMUX_SESSION` is set, you are an agent in amux session `$AMUX_SESSION`, pane `$AMUX_PANE` (the numeric pane ID; `amux list` shows its name).

- `amux list` shows every pane: name, branch, cwd, and the agent in it (`agent=claude:<id>` in META). `amux list --json` adds `agent_session_id`, `agent_session_name` and `agent_state` per pane, so you can tell which session runs where. For Codex it reports `agent_session_id` and `agent_session_path` (the session log), and leaves both out when it cannot tell which session is the pane's, such as two Codex panes in one directory. For Antigravity it reports only `agent`.

### Messaging the agent in another pane

1. **The target runs Claude Code and has a session name:** read the pane's `agent_session_name` from `amux list --json`, then send to that name with the `SendMessage` tool (Claude Code's cross-session messaging). The message never touches the target's input box. A busy session reads it between tool calls, and an idle session starts a new turn with it. When several sessions share a name, `ListAgents` gives each one a short identifier to address instead. Match the right one by the pane's cwd and `agent_session_id`.
2. **Otherwise** (no `agent_session_name`, or the target is codex or another agent): `amux send-keys <pane> --submit "message"`. It pastes the text into that pane's input box and presses Enter, so it mixes with any draft a person has typed there. Read the pane first (`amux capture <pane>`) and don't send while someone is typing.

### Opt-in: name Claude sessions after their pane

`hooks/claude-session-start.sh` (next to this file) is a Claude Code SessionStart hook. Inside an amux pane it names the session `<amux session>/<pane name>`, for example `amux-dev/pane-2`, and adds the facts above to Claude's context. Outside amux it does nothing. It leaves a session alone if it already has a custom title (from `--name`, `/rename`, or an earlier run being resumed). It falls back to the numeric pane ID when amux can't report the pane name, and it needs `jq`. Pane names can change later, so `amux list --json` stays the live pane-to-session mapping.

To opt in, add this to `~/.claude/settings.json`, using the absolute path of your amux checkout:

```json
{
  "hooks": {
    "SessionStart": [
      {
        "matcher": "",
        "hooks": [
          {
            "type": "command",
            "command": "/path/to/amux/.agents/skills/amux/hooks/claude-session-start.sh",
            "timeout": 10
          }
        ]
      }
    ]
  }
}
```

The names contain `/`, so quote them in an `@` mention (`@"amux-dev/pane-2"`). `SendMessage` takes the name as is.

## Critical Rules

**Read before write.** Always read pane scrollback (`amux capture --history <pane> | grep -v '^$' | tail -30`) before sending keys or taking any action on a pane. Never assume a pane's state — check it.

**Use `wait idle` for agent readiness.** `wait exited` checks for child processes, which is useless for persistent agents (codex, claude, grok are always running). `wait idle` checks if the screen stopped producing output — this works for both shells and agents.

**Always start codex with `--yolo`.** Without it, codex stalls at permission prompts that are invisible to the orchestrator.

**Use `amux list` for status sweeps.** The branch column shows what workers are working on. Then use `wait idle` to check which are actively producing output vs sitting screen-quiet.

**Resolve pane refs from `amux list`, not `pane-$AMUX_PANE`.** `AMUX_PANE` is the numeric pane ID, not a guaranteed pane name. Use the numeric ref directly (`amux capture --history 65`) or the exact pane name shown in `amux list`, especially when the visible session is zoomed to another pane and `amux capture --format json` is showing that pane instead of the worker you need.

## Quick Reference

### Capture (inspect pane content)

```bash
# Full session JSON — all visible panes with metadata, positions, agent status
amux capture --format json

# Single pane JSON — one pane's content, cursor, metadata
amux capture --format json pane-1

# Plain text — composited screen without escape codes
amux capture

# Single pane plain text
amux capture pane-1

# With ANSI escape codes preserved
amux capture --ansi pane-1

# Scrollback history (server-side, includes content above viewport)
# IMPORTANT: filter blank lines before tail — buffer has trailing padding
amux capture --history pane-1 | grep -v '^$' | tail -30

# Scrollback as JSON: `history` (scrollback) is separate from `content` (screen)
amux capture --history --format json pane-1
```

The JSON capture is the primary interface for agents. It includes pane content lines, cursor position, active/lead/zoomed state, host, task, color, cwd, git branch, and agent-status fields (`exited`, `idle`, `current_command`) as top-level keys on each pane.

`styles` lists text drawn in a non-default style, one string per stretch: `"<row>:<col> <style>: <text>"`, row indexing `content`. Use it to tell a Claude Code prompt suggestion from typed text: `"content": ["❯\u00a0 make install"], "styles": ["0:8 dim: install"]` means `make ` was typed and `install` is a dim suggestion, not unsent input. `--no-styles` leaves it out.

`terminal` holds the alt-screen flag, default colors and mouse mode. Its 256-entry `palette` is left out unless you pass `--palette`.

With `--history`, JSON capture adds `history` (the scrollback) and `history_styles` (its styled text) to each pane, and `content` stays the visible screen. Without a pane it does this for every pane.

**Pane-ref note:** when a workflow starts from `AMUX_PANE`, prefer the numeric ref directly or resolve the real pane name via `amux list`. Do not assume `pane-$AMUX_PANE` exists.

### Send Input to Panes

```bash
# Send a message to an agent: paste the text, then press Enter as a separate key
amux wait idle pane-31 --settle 2s --timeout 30s
amux send-keys pane-31 --submit 'Fix the bug in auth.go'

# Run a command in a shell pane, once its prompt is back
amux send-keys pane-1 --wait ready --timeout 30s 'make test' Enter

# Special keys
amux send-keys pane-1 Escape
amux send-keys pane-1 C-c        # Ctrl-C
amux send-keys pane-1 C-u        # Clear line
amux send-keys pane-1 C-a        # Beginning of line

# Trigger an amux client keybinding (here zoom; acts on that client's active pane)
amux send-keys pane-1 --via client C-a z
```

`send-keys` is the canonical input command. Options go before the keys.

- `--submit` sends the text as one bracketed paste and then Enter. Use it for messages instead of a trailing `Enter`, so an agent's input box doesn't take the Enter as part of the text.
- `--wait ready` waits, before sending, until the pane is screen-quiet **and** has no foreground process, so it is for shell panes. In an agent pane the agent is the foreground process: the wait times out and nothing is sent. Run `wait idle` first instead.
- `--wait ui=input-idle` sends through the client (it implies `--via client`) and then waits until the client has handled the keys.
- `--timeout` (default 10s) needs one of the `--wait` forms.
- `--via client` sends keys through an attached client, which interprets amux keybindings. With several attached it uses the size owner (`OWNER` in `amux list-clients`) unless you pass `--client <id>`. Everything else, special keys included, works without it.

### Wait Primitives

```bash
# Block until screen output quiesces (use this for agent readiness)
amux wait idle pane-1 --settle 2s --timeout 60s

# Block until pane has no child processes
amux wait exited pane-1 --timeout 300s

# Block until specific text appears in pane
amux wait content pane-1 "Tests passed" --timeout 60s

# Block until screen output quiesces and no child process remains (shell at its prompt)
amux wait ready pane-1 --timeout 30s

# Block until pane has child processes (command started)
amux wait busy pane-1 --timeout 5s

# Block until layout changes (split, close, resize)
amux wait layout --after 42 --timeout 3s
```

**Which wait to use:**
- **`wait idle`** — screen stopped changing. Use for: "is the agent at its prompt?", "did it finish rendering?"
- **`wait exited`** — no child processes. Useless for persistent agent panes (codex/claude are always a child process). Useful for bare shell panes and short-lived commands.
- **`wait ready`** — `wait idle` and `wait exited` together. Like `wait exited`, it never succeeds while an agent is running in the pane.
- **`wait content`** — specific text appeared. Use for: "did the test output `PASS`?"
- **`wait busy`** — child processes started. Use for: "did the command begin?"

### Event Streaming

```bash
# Stream all events as NDJSON
amux events

# Filter to specific pane
amux events --pane pane-1

# Filter by event type
amux events --filter idle,busy,exited
```

### Pane Management

```bash
amux list                    # List all panes with metadata
amux status                  # Pane/window summary
amux focus pane-1            # Focus a pane
amux zoom pane-1             # Toggle zoom (maximize)
amux spawn --name my-agent   # Create a new pane
amux kill pane-1             # Kill a pane
amux spawn --at pane-1 --horizontal  # Split a pane
amux equalize                # Equalize column widths
amux equalize --vertical     # Equalize row heights within columns
amux equalize --all          # Equalize both dimensions
```

### Window Management

```bash
amux list-windows            # List all windows
amux new-window              # Create a new window
amux select-window 2         # Switch to window by index
amux next-window             # Next window
amux prev-window             # Previous window
```

### Server Administration

```bash
amux reload-server               # Hot-reload server binary (preserves all panes)
amux debug goroutines            # Goroutine dump from server pprof endpoint
amux debug heap                  # Heap profile summary
amux debug profile --duration 30s > cpu.pprof.gz  # CPU profile
amux debug socket                # Print the pprof Unix socket path
amux debug frames                # Client render frame stats
```

`reload-server` re-execs the server from the current binary, preserving all panes and shells via checkpoint/restore. Use after `make install` or config changes. The `debug` subcommands (except `frames` and `scrollback`) require `[debug].pprof = true` in `~/.config/amux/config.toml`.

**If amux freezes**, capture a goroutine dump before killing the server -- the dump is the only evidence for deadlock diagnosis and is destroyed on kill:

```bash
# 1. Try pprof first (works if the debug socket is responsive)
amux debug goroutines > /tmp/amux-goroutine-dump-$(date +%s).txt 2>&1

# 2. If pprof is unresponsive, send SIGQUIT. Go prints all goroutines to
#    stderr and exits. Find where stderr goes so you can retrieve the dump:
SERVER_PID=$(pgrep -f "amux _server ${AMUX_SESSION:-main}$")
readlink /proc/"$SERVER_PID"/fd/2   # shows stderr destination
# If stderr is a log file, tail it before sending the signal:
#   tail -f /path/to/logfile > /tmp/amux-goroutine-dump-$(date +%s).txt &
# If stderr is a TTY, the dump prints to that terminal — copy from scrollback.
kill -QUIT "$SERVER_PID"
# SIGQUIT terminates the process after dumping — no separate kill needed.
```

### Pane Metadata

```bash
amux meta set pane-1 issue=LAB-123    # Tag pane with Linear issue
amux meta set pane-1 pr=456           # Tag pane with PR number
amux meta set pane-1 task="fix auth"  # Set task description
amux meta rm pane-1 issue             # Remove metadata
amux list                             # Shows metadata in META column
```

## Delegating Tasks to Codex Workers

### The read-before-write rule

Before sending anything to a pane, always check what it's doing:

```bash
# Read scrollback (filter blank padding)
amux capture --history pane-31 | grep -v '^$' | tail -30
```

### Spawning and delegating

```bash
amux spawn --at pane-109 --horizontal --name worker-499
# ... set up worktree, start codex --yolo, etc.
```

### Sending a task

```bash
# Check the pane is ready first
amux wait idle pane-31 --settle 2s --timeout 30s

# Send the task
amux send-keys pane-31 --submit "Fix the black screen bug (LAB-468). TDD approach. Open a PR when done."

# Verify it started working (idle should timeout = output flowing)
amux wait idle pane-31 --settle 2s --timeout 5s
# exit 1 (timeout) = good, it's working
# exit 0 (idle) = bad, it didn't start — check the pane
```

### Monitoring progress

```bash
# Check if a worker is active or idle
amux wait idle pane-31 --settle 2s --timeout 3s
# exit 0 = idle (screen quiet)
# exit 1 = working (output flowing)

# For a status sweep across all workers, use amux list + idle:
amux list  # check branches
for pane in 47 51 54; do
  amux wait idle pane-$pane --settle 2s --timeout 3s 2>&1 | sed "s/^/pane-$pane: /"
done
```

### Resuming interrupted codex sessions

If codex was interrupted (Escape, context ran out, error):

```bash
# Send "." to continue — do NOT re-send the full task
amux send-keys pane-31 --submit "."
```

If codex needs a full restart:

```bash
# Exit cleanly first — Escape to cancel any prompt, then /exit
amux send-keys pane-31 Escape
amux wait idle pane-31 --settle 2s --timeout 10s
amux send-keys pane-31 "/exit" Enter
amux wait idle pane-31 --settle 3s --timeout 15s
# Restart with --yolo and resume the session
amux send-keys pane-31 "codex --yolo resume" Enter
amux wait idle pane-31 --settle 3s --timeout 30s
# Select the session (Enter) then continue with "."
amux send-keys pane-31 Enter
amux wait idle pane-31 --settle 3s --timeout 15s
amux send-keys pane-31 --submit "."
```

## Post-Delegation Cleanup

Agents (especially codex) may leave artifacts that need cleanup before committing:

```bash
# Check for staged junk files
git diff --cached --name-only | grep -E '\.claude/worktrees/|\.context/'

# Unstage and remove if found
git reset HEAD .claude/worktrees/ .context/ 2>/dev/null
rm -rf .claude/worktrees/ .context/ 2>/dev/null
```

## JSON Capture Structure

The `--format json` output looks like:

```json
{
  "session": "default",
  "window": {"id": 1, "name": "main", "index": 1, "zoomed": false},
  "width": 200,
  "height": 50,
  "panes": [
    {
      "id": 1,
      "name": "pane-1",
      "active": true,
      "lead": true,
      "zoomed": false,
      "host": "local",
      "task": "",
      "color": "f5e0dc",
      "column_index": 0,
      "cwd": "/path/to/project",
      "git_branch": "main",
      "cursor": {"col": 0, "row": 24},
      "position": {"x": 0, "y": 0, "width": 100, "height": 25},
      "content": ["line 1", "line 2", "..."],
      "exited": false,
      "current_command": "go test ./...",
      "idle": false,
      "last_output": "2026-05-26T19:05:00Z"
    }
  ]
}
```

The agent-status fields are top-level keys on each pane (not nested under an `agent_status` object). Key fields for agent orchestration:
- `exited` — true when no foreground command is running in the pane (shell sitting at its prompt). Corresponds to `wait exited`, not `wait idle`.
- `exited_since` — RFC3339 timestamp of the last busy→exited transition; omitted while busy.
- `current_command` — the foreground process name when busy, or the shell name (e.g. `bash`) when exited.
- `idle` — true when pane output has been quiet for the settle window. Corresponds to `wait idle`.
- `idle_since` — RFC3339 timestamp when the pane most recently became screen-quiet; omitted while output is still active. (`exited_since` and `idle_since` are both omitted in the example above because the pane is busy.)
- `last_output` — RFC3339 timestamp of the most recent pane output edge.
- `lead` — true for the window's lead pane. (There is no `minimized` field; minimized panes are simply absent from the visible layout.)
- `content` — array of strings, one per visible line (viewport only; `--history` adds the scrollback as `history`)
- `active` — whether this is the focused pane

## CI-Style Commands Inside amux

Never run `make install` from a worker agent. It installs the shared amux binary and can hot-reload unrelated sessions. When running compile checks or tests from within an amux session, strip `AMUX_SESSION` and `TMUX`:

```bash
env -u AMUX_SESSION -u TMUX go build ./...
env -u AMUX_SESSION -u TMUX go test ./...
```

## Pane References

Panes can be referenced by:
- Name: `pane-1`, `my-agent`, `worker-499`
- Numeric ID: `1`, `31`
- Prefix match: `pane-` matches `pane-1` if unambiguous
