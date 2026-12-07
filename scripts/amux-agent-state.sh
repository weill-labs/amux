#!/usr/bin/env bash
#
# Publish a coding agent's state on its amux pane as agent_state=<state>,
# plus agent_state_at=<UTC RFC 3339 time> so watchers can detect a stale label.
# Intended to run from Claude Code or Codex lifecycle hooks; see
# docs/monitoring-agent-panes.md for the hook configuration.
#
# Outside an amux pane (AMUX_PANE unset) this is a no-op. A failed
# `amux meta set` is ignored so a missing or restarting server never
# breaks the agent's hook chain.

set -uo pipefail

usage() {
    echo "usage: scripts/amux-agent-state.sh <working|idle|waiting|done>" >&2
}

if [[ $# -ne 1 ]]; then
    usage
    exit 1
fi

case "$1" in
    working | idle | waiting | done) state="$1" ;;
    *)
        usage
        exit 1
        ;;
esac

if [[ -z "${AMUX_PANE:-}" ]]; then
    exit 0
fi

now="$(date -u +%Y-%m-%dT%H:%M:%SZ)"
amux meta set "$AMUX_PANE" "agent_state=$state" "agent_state_at=$now" >/dev/null 2>&1 || true
