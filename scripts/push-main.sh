#!/usr/bin/env bash
# Push the current branch onto origin/main without racing other agents.
#
# The pre-push hook runs the full test suite (~10 min) under the shared
# integration-test lock. Rebasing before waiting for that lock leaves the
# branch behind main by the time the hook finishes, and the push is
# rejected. This script fetches, rebases and pushes all inside the lock.
#
# Usage: scripts/push-main.sh   (from any worktree, with a clean tree)
set -euo pipefail

# shellcheck source=scripts/itest-lock.sh
source "$(dirname "$0")/itest-lock.sh"
cd "$(git rev-parse --show-toplevel)"

# run_with_itest_lock exports AMUX_ITEST_LOCK_HELD=1, so the pre-push hook's
# integration run does not try to take the lock this script already holds.
run_with_itest_lock bash -c 'git fetch -q origin && git rebase origin/main && git push origin HEAD:main'
