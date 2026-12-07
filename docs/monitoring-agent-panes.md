# Monitoring agent panes

This guide is for an agent (or script) that supervises other coding agents —
Claude Code, Codex, or similar — running in amux panes. It covers what amux
can tell you on its own, where that falls short for agent TUIs, and how a
worker agent can publish its own state.

## Signals amux provides out of the box

| Signal | Command | Meaning |
|--------|---------|---------|
| Output quiescence | `amux wait idle <pane>`, `amux events --filter idle,busy` | The pane printed nothing for `--settle` (default `2s`). |
| Foreground process | `amux wait exited <pane>`, `amux wait busy <pane>` | Whether any process besides the shell is in the foreground. |
| Screen content | `amux wait content <pane> <substring>`, `amux capture --format json <pane>` | What is drawn on screen right now. |
| Pane exit | `amux events --filter exited` | The pane's foreground process exited. |

`amux list` shows output quiescence in the `IDLE` column: `--` means the pane
printed something within the settle window; `42s ago` means it has been quiet
since then. `amux capture --format json` exposes the same thing as `idle`,
`idle_since`, and `last_output`.

Watch these as a stream rather than polling:

```bash
amux events --filter idle,busy,exited --pane pane-3
```

Each line is one JSON object; new subscribers get the current state first, so
nothing is missed between subscribing and the first transition.

## Why these signals are not enough for agent TUIs

An agent TUI is a long-lived foreground process, so `wait exited` never fires
while it runs. Output quiescence tracks the agent's screen, not its intent:

- A working agent usually redraws a timer or spinner (for example Codex's
  `Working (12s • esc to interrupt)`), so it reads as busy. That part is
  reliable.
- An agent that finished its turn, an agent blocked on a permission prompt, and
  an agent asking a clarifying question all go quiet. amux reports all three as
  `idle`; it cannot tell them apart.

Two ways to close the gap: have the agent publish its own state through hooks
(preferred), or parse the screen.

## Publishing agent state from hooks

Both Claude Code and Codex run commands on lifecycle events. Point those hooks
at `scripts/amux-agent-state.sh`, which sets `agent_state` in the pane's
metadata:

```bash
scripts/amux-agent-state.sh working   # amux meta set "$AMUX_PANE" agent_state=working
```

Accepted states are `working`, `idle`, `waiting`, and `done`. Each update
also records `agent_state_at` (UTC, RFC 3339) so watchers can tell how old the
label is. The script
uses `$AMUX_PANE`, which amux sets in every pane, and does nothing outside
amux. It ignores a failed `amux meta set`, so a restarting server never breaks
the agent's hooks.

The hooks below map events to states:

| Agent event | `agent_state` |
|-------------|---------------|
| `UserPromptSubmit` (a turn starts) | `working` |
| `PostToolUse` (a tool finished, including after an approval) | `working` |
| `PermissionRequest` (the agent is blocked on approval) | `waiting` |
| `Stop` (the turn ended) | `idle` |

`done` is not set by any hook; reserve it for an orchestrator or a worker
prompt that explicitly declares the task complete.

Replace `/path/to/amux` below with the absolute path to your amux checkout (or
copy the script onto `PATH` and call it by name). Do not rely on `~`
expansion in hook commands.

### Claude Code

Add to `~/.claude/settings.json` (all projects) or a project's
`.claude/settings.json`:

```json
{
  "hooks": {
    "UserPromptSubmit": [{"hooks": [{"type": "command", "command": "/path/to/amux/scripts/amux-agent-state.sh working", "timeout": 10}]}],
    "PostToolUse":      [{"hooks": [{"type": "command", "command": "/path/to/amux/scripts/amux-agent-state.sh working", "timeout": 10}]}],
    "PermissionRequest":[{"hooks": [{"type": "command", "command": "/path/to/amux/scripts/amux-agent-state.sh waiting", "timeout": 10}]}],
    "Stop":             [{"hooks": [{"type": "command", "command": "/path/to/amux/scripts/amux-agent-state.sh idle", "timeout": 10}]}]
  }
}
```

Merge these entries into any hooks you already have; each event takes a list.
The `timeout` caps how long a wedged amux server can delay the agent.

### Codex

Codex reads hooks from `~/.codex/hooks.json` (all projects) or a trusted
project's `.codex/hooks.json`, in the same shape:

```json
{
  "hooks": {
    "UserPromptSubmit": [{"hooks": [{"type": "command", "command": "/path/to/amux/scripts/amux-agent-state.sh working", "timeout": 10}]}],
    "PostToolUse":      [{"hooks": [{"type": "command", "command": "/path/to/amux/scripts/amux-agent-state.sh working", "timeout": 10}]}],
    "PermissionRequest":[{"hooks": [{"type": "command", "command": "/path/to/amux/scripts/amux-agent-state.sh waiting", "timeout": 10}]}],
    "Stop":             [{"hooks": [{"type": "command", "command": "/path/to/amux/scripts/amux-agent-state.sh idle", "timeout": 10}]}]
  }
}
```

Codex asks you to trust a new or changed hook the next time the interactive TUI
starts, and records the approval in `~/.codex/config.toml` under
`[hooks.state]`. Until you approve it in the TUI, the hook does not run,
including under `codex exec`. Prefer hooks over Codex's `notify` setting:
`notify` holds a single command, which another integration may already use.

### Reading the state

```bash
amux meta get pane-3 agent_state          # agent_state=idle
amux meta get pane-3 agent_state_at       # agent_state_at=2026-12-07T08:00:00Z
amux list                                 # META column shows agent_state=...
amux capture --format json pane-3 | jq -r '.meta.kv.agent_state'
```

There is no event for metadata changes yet, so a supervisor has to poll
`agent_state` (LAB-2031 tracks adding one). A cheap pattern is to wake on
`idle` events and then read `agent_state` to classify the stop:

```bash
amux events --filter idle --pane pane-3 | while read -r _; do
  case "$(amux meta get pane-3 agent_state)" in
    agent_state=waiting) echo "pane-3 needs approval" ;;
    agent_state=idle)    echo "pane-3 finished its turn" ;;
  esac
done
```

### Treat agent_state as a claim, not a fact

`agent_state` changes only when a hook runs. If the agent crashes, is killed,
or hangs mid-turn, no hook fires and the label keeps its last value — usually
`working`. The script also drops updates silently when amux is unreachable
(for example during a server restart), so a transition can be lost. A
supervisor that trusts the label alone will miss exactly the stalled agents it
is meant to catch.

Cross-check the label against amux's own signals:

| Label | amux signal | Likely situation |
|-------|-------------|------------------|
| any | `exited` event, or the pane's `current_command` is back to the shell | The agent process is gone; the label is stale. |
| `working` | pane `idle` for well past the settle window (for example 2+ minutes) | Agents redraw a timer or spinner while working, so a long quiet stretch means the agent is hung or crashed without a `Stop`. |
| `working` | `agent_state_at` is old and the screen has no `esc to interrupt` | A `Stop` update was probably lost; re-read the screen. |
| `idle` / `waiting` | pane `busy` | The agent resumed; a `working` update may have been lost or is about to land. |

```bash
state=$(amux meta get pane-3 agent_state)
idle=$(amux capture --format json pane-3 | jq -r '.idle')
if [ "$state" = "agent_state=working" ] && [ "$idle" = "true" ]; then
  echo "pane-3 claims working but its screen is quiet; check it"
fi
```

## Fallback: parsing the screen

Without hooks, read the bottom of the screen. For Codex, the
`esc to interrupt` text is present only while a turn is running; poll for its
**absence**. Do not key on the input placeholder (`Ask Codex to do anything`
or similar): it is drawn even mid-task.

```bash
amux capture --format json pane-3 | jq -r '.content[-6:][]' | grep -q 'esc to interrupt' \
  && echo working || echo stopped
```

Screen parsing breaks whenever the agent changes its UI, and it still cannot
tell "finished" from "asking a question" without agent-specific matching, so
treat it as a fallback.

## Limits of capture

`amux capture` returns what is drawn. Detail an agent hides behind a keypress
(for example Codex's `⚠ 1 warning · f2 to view`) is not on screen and cannot
be captured; read the agent's own logs for it. Retained history is bounded by
`scrollback_lines` (default `5000`).
