# Monitoring agent panes

This guide is for an agent (or script) that supervises other coding agents —
Claude Code, Codex, or similar — running in amux panes. It covers what amux
can tell you on its own, where that falls short for agent TUIs, and how to
read an agent's state from its screen.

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

## Which agent session is in a pane

`amux list --json` reports the agent session running as each pane's foreground
process:

| Field | Meaning |
|-------|---------|
| `agent` | `claude`, `codex` or `antigravity`; omitted when no agent is detected. |
| `agent_session_id` | Session ID (pass it to `claude --resume` or `codex resume`). |
| `agent_session_name` | Claude Code session name. |
| `agent_session_path` | Codex session log (`rollout-*.jsonl`). |
| `agent_state` | Claude Code's own status, verbatim (`idle`, `busy`, `shell`). |

`amux list` shows the same as `agent=<agent>:<first 8 chars of the ID>` in the
`META` column. Claude Code panes are identified from the per-process file
Claude Code writes under `~/.claude/sessions/` (or `$CLAUDE_CONFIG_DIR`).
Codex keeps no per-process session record, so amux matches a Codex pane to a
log under `~/.codex/sessions/` (or `$CODEX_HOME`): the pane's must be the only
Codex TUI running in its directory, and the log the only one there written
since it started. When that is ambiguous (two Codex panes in one directory, or
a second session after `/new`), or Codex has not written its log yet, the pane
reports `agent: codex` without `agent_session_id` and `agent_session_path`.
An Antigravity pane is identified by its process name and reports only
`agent: antigravity`.
amux refreshes these fields with cwd and branch, each time the
pane's output settles, so they can lag a `/clear` or `/resume` until the
pane's next output.

Crash checkpoints record the same agent session for each pane, so that with
`[restore] resume_agents = true` crash recovery can resume it (see
[Crash Recovery](../README.md#crash-recovery)). For Codex panes the checkpoint
also matches each pane to a session from Codex's session logs, when it can
tell which one is the pane's. Antigravity panes are not recorded or resumed.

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

To tell them apart, read the agent's screen.

## Parsing the screen

Read the bottom of the screen. For Codex, the
`esc to interrupt` text is present only while a turn is running; poll for its
**absence**. Do not key on the input placeholder (`Ask Codex to do anything`
or similar): it is drawn even mid-task.

```bash
amux capture --format json pane-3 | jq -r '.content[-6:][]' | grep -q 'esc to interrupt' \
  && echo working || echo stopped
```

### Typed text and suggestions

Claude Code draws a suggested prompt in the input box as dim text, and dims
the completion it offers after what the user typed. In `content` both read
like typed text. Check `styles`, which lists every stretch drawn with a
non-default style as `"<row>:<col> <style>: <text>"`:

```json
"content": ["❯\u00a0 make install"],
"styles": ["0:8 dim: install"]
```

Here the user typed `make ` and `install` is a suggestion. A prompt row with
no unstyled text after `❯` is empty, whatever it shows. To find the dim text on
the prompt row:

```bash
amux capture --format json pane-3 \
  | jq -r '. as $p | .styles[]? | select(test("^\\d+:\\d+ [^:]*\\bdim\\b"))
           | select(($p.content[(split(":")[0] | tonumber)] | startswith("❯")))'
```

Screen parsing breaks whenever the agent changes its UI, and it still cannot
tell "finished" from "asking a question" without agent-specific matching.
Cross-check it against `idle` and `exited`.

## Limits of capture

`amux capture` returns what is drawn. Detail an agent hides behind a keypress
(for example Codex's `⚠ 1 warning · f2 to view`) is not on screen and cannot
be captured; read the agent's own logs for it. Retained history is bounded by
`scrollback_limit_bytes` (default 20 MB per pane) and, when set,
`scrollback_lines`.
