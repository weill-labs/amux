#!/usr/bin/env bash
# Push the current branch onto origin/main without racing other agents.
#
# Pushes take turns on "$TMPDIR/amux-push.lock", and the fetch and rebase
# happen inside that lock. Rebasing before waiting for the lock leaves the
# branch behind main by the time the pre-push hook finishes, and the push is
# rejected. The hook no longer runs integration tests, so pushes do not need
# the integration-test lock (scripts/itest-lock.sh).
#
# Usage: scripts/push-main.sh   (from any worktree, with a clean tree)
set -euo pipefail

cd "$(git rev-parse --show-toplevel)"

push_lock="${TMPDIR:-/tmp}/amux-push.lock"
push='git fetch -q origin && git rebase origin/main && git push origin HEAD:main'
if ! command -v lockf >/dev/null 2>&1; then
  echo "warning: lockf not found; pushing without $push_lock" >&2
  exec bash -c "$push"
fi
echo "Waiting for $push_lock..." >&2
exec lockf -k "$push_lock" bash -c "$push"
