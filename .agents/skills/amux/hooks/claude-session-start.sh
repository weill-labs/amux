#!/usr/bin/env bash
# Opt-in Claude Code SessionStart hook for agents running in amux panes.
#
# Inside an amux pane (AMUX_SESSION and AMUX_PANE set) it:
#   - names the session "<amux session>/<pane name>" through the hook's
#     sessionTitle output, on startup, resume and fork, unless the session
#     already has a custom title (from --name, /rename or an earlier run), and
#   - adds a short "you are in amux" hint to Claude's context.
# Outside amux, or without jq, it prints nothing and exits 0, so it never
# breaks a session. See the amux guide (SKILL.md) for the settings.json
# snippet that enables it.
set -u

[ -n "${AMUX_SESSION:-}" ] && [ -n "${AMUX_PANE:-}" ] || exit 0
command -v jq >/dev/null 2>&1 || exit 0

input=$(cat)
source=$(printf '%s' "$input" | jq -r '.source // empty' 2>/dev/null)
existing_title=$(printf '%s' "$input" | jq -r '.session_title // empty' 2>/dev/null)

# AMUX_PANE is the numeric pane ID; prefer the pane's name from amux.
pane_name=$(amux list --json 2>/dev/null |
	jq -r --arg id "$AMUX_PANE" 'first(.[] | select((.pane_id | tostring) == $id) | .name) // empty' 2>/dev/null)
if [ -n "$pane_name" ]; then
	pane_label="$pane_name"
	pane_desc="pane $pane_name (pane ID $AMUX_PANE)"
else
	pane_label="$AMUX_PANE"
	pane_desc="pane ID $AMUX_PANE"
fi

title=""
case "$source" in
startup | resume | fork)
	[ -n "$existing_title" ] || title="$AMUX_SESSION/$pane_label"
	;;
esac

context="You are running inside amux session $AMUX_SESSION, $pane_desc. \`amux list --json\` shows every pane with its name, branch, cwd and the agent session in it (agent, agent_session_name, agent_session_id). To reach the Claude in another pane, send to its agent_session_name with SendMessage. If the pane has no session name or runs another agent, \`amux send-keys <pane> --submit \"...\"\` types into that pane's input box and mixes with any draft there, so check it with \`amux capture <pane>\` first."

jq -n --arg title "$title" --arg ctx "$context" '{
	hookSpecificOutput: ({hookEventName: "SessionStart", additionalContext: $ctx}
		+ (if $title == "" then {} else {sessionTitle: $title} end))
}'
