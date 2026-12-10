#!/usr/bin/env bash
# The fast pre-push gate (about 1-2 minutes): build, vet, unit tests, and a
# diff-coverage report measured from unit tests.
#
# Integration tests (./test, about a minute at -parallel 8) do not run here. They run after the
# push, on each new origin/main commit, in scripts/main-watcher.sh.
set -euo pipefail

echo "=== go build ./... ==="
go build ./...

echo "=== go vet ./... ==="
go vet ./...

# Unit tests block on failure. Diff coverage only warns: measured from unit
# tests alone, it counts lines covered only by integration tests as uncovered.
bash scripts/check-diff-coverage.sh --unit-only --warn-only
