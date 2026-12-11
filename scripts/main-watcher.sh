#!/usr/bin/env bash
# Run the integration suite on each new origin/main commit, after the push.
#
# The pre-push hook only builds, vets and runs unit tests. This watcher
# fetches origin/main every minute and runs `go test ./test` on the newest
# commit in its own worktree (.claude/worktrees/main-watcher), under the
# shared integration-test lock. Failing tests rerun alone to tell a break
# from a flake; when several commits landed, breaks are bisected to the
# first bad commit. It never modifies main or any other checkout.
#
# It also reports diff coverage, never blocking: the suite runs with
# GOCOVERDIR, the unit tests run once more without -race and with
# -coverprofile (so the randomized tests that scale down under -race run in
# full), and the merged coverage of the lines changed since the last tested
# commit is checked against the 70% target. Turn it off with -coverage=false.
#
# Results: appended to $TMPDIR/amux-main-watcher.log. Inside an amux pane,
# the pane's task shows the status in `amux list` (with "; diff cov N%",
# "LOW" under the target, and "UNIT TESTS FAILED" when the non-race unit run
# fails), and the pane meta keys watcher_status (green|flaky|red),
# watcher_commit, watcher_diff_coverage (percent|none|error),
# watcher_coverage_base and watcher_unit_tests (pass|fail) hold the details.
#
# Usage: scripts/main-watcher.sh [-interval 60s] [-once] [-reruns 3] ...
#        (see `scripts/main-watcher.sh -h`)
set -euo pipefail

repo_root="$(git rev-parse --show-toplevel)"
bin="${TMPDIR:-/tmp}/amux-main-watcher-bin"
(cd "$repo_root" && go build -o "$bin" ./cmd/mainwatcher)
exec "$bin" "$@"
