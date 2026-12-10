#!/usr/bin/env bash
# Collect merged root + unit + integration test coverage (used by CI and `make coverage`).
#
# Integration tests launch amux as a subprocess inside tmux, so normal
# -coverprofile can't track what the binary executes. This script uses
# GOCOVERDIR for binary-level coverage, then merges all profiles.
#
# Usage:
#   scripts/coverage.sh              # local: run tests, print summary, clean up
#   scripts/coverage.sh --keep-files # local: keep coverage artifacts for reuse
#   scripts/coverage.sh --ci         # CI: also emit JSON test results, keep files
#   scripts/coverage.sh --unit-only  # unit tests only (./internal/..., ./cmd/...): the
#                                    # fast pre-push run; skips root and ./test
set -uo pipefail

CI_MODE=false
KEEP_FILES=false
UNIT_ONLY=false
for arg in "$@"; do
  case "$arg" in
    --ci)
      CI_MODE=true
      KEEP_FILES=true
      ;;
    --keep-files)
      KEEP_FILES=true
      ;;
    --unit-only)
      UNIT_ONLY=true
      ;;
    *)
      echo "usage: scripts/coverage.sh [--ci] [--keep-files] [--unit-only]" >&2
      exit 1
      ;;
  esac
done

# Run every go subprocess with the toolchain go.mod selects. When the go on
# PATH is older than go.mod's version it switches toolchains, but cmd/go
# starts child go processes by PATH lookup; for packages without test files
# under -coverprofile those children are the old go paired with the new
# GOROOT, and every compile fails with "version ... does not match go tool
# version". Putting the selected toolchain's bin first avoids the mismatch.
if goroot=$(go env GOROOT) && [[ -n "$goroot" ]]; then
  PATH="$goroot/bin:$PATH"
  export PATH
fi

COVDIR=$(mktemp -d)
if [[ "$KEEP_FILES" == true ]]; then
  # CI needs coverage files for Codecov upload and JSON for timing summary
  trap 'rm -rf "$COVDIR"' EXIT
else
  trap 'rm -rf "$COVDIR" root-coverage.txt unit-coverage.txt integration-coverage.txt merged-coverage.txt coverage-summary.txt' EXIT
fi

# Track exit codes so both suites always run and coverage merges
# even when one suite fails (matching the old CI behavior where
# unit and integration tests were independent workflow steps).
root_rc=0
unit_rc=0
integ_rc=0

# --- Root package tests ---
# Skipped when the root package has no tests: `go test -coverprofile` on a
# package without test files fails to build, which made every run report a
# failing suite.
if [[ "$UNIT_ONLY" != true ]] && compgen -G "*_test.go" >/dev/null; then
  echo "=== Root package tests (poisoned ambient env) ==="
  root_args=(-race -coverprofile=root-coverage.txt -covermode=atomic . -timeout 60s)
  root_env=(
    "AMUX_SESSION=ambient-default"
    "AMUX_PANE=99"
    "TMUX=/tmp/fake-tmux,123,0"
    "SSH_CONNECTION=203.0.113.1 12345 203.0.113.2 22"
    "SSH_CLIENT=203.0.113.1 12345 22"
    "SSH_TTY=/dev/pts/9"
    "TERM=amux-ci-poison"
  )
  if [[ "$CI_MODE" == true ]]; then
    env "${root_env[@]}" go test -json "${root_args[@]}" | tee root-results.json || root_rc=$?
  else
    env "${root_env[@]}" go test "${root_args[@]}" || root_rc=$?
  fi
fi

# --- Unit tests ---
echo ""
echo "=== Unit tests ==="
unit_args=(-race -coverprofile=unit-coverage.txt -covermode=atomic ./internal/... ./cmd/... -timeout 60s)
if [[ "$CI_MODE" == true ]]; then
  go test -json "${unit_args[@]}" | tee unit-results.json || unit_rc=$?
else
  go test "${unit_args[@]}" || unit_rc=$?
fi

# --- Integration tests ---
if [[ "$UNIT_ONLY" != true ]]; then
  echo ""
  echo "=== Integration tests (GOCOVERDIR) ==="
  # -parallel 8: the suite passed repeatedly at 8, 12 and 16 on the shared
  # 18-core machine; 8 leaves headroom for other agents' load. No -race on the
  # integration test binary, and no AMUX_TEST_RACE in the spawned amux
  # subprocesses. Turning on both coverage and
  # race instrumentation here balloons CI wall time because each test harness
  # rebuilds and runs a race-enabled amux binary under GOCOVERDIR.
  integ_args=(-parallel 8 -timeout 300s ./test/)
  # Take the shared integration-test lock so this run does not overlap other
  # agents' runs on the same machine (see scripts/itest-lock.sh).
  # shellcheck source=scripts/itest-lock.sh
  source "$(dirname "$0")/itest-lock.sh"
  if [[ "$CI_MODE" == true ]]; then
    GOCOVERDIR="$COVDIR" run_with_itest_lock go test -json "${integ_args[@]}" | tee integration-results.json || integ_rc=$?
  else
    GOCOVERDIR="$COVDIR" run_with_itest_lock go test "${integ_args[@]}" || integ_rc=$?
  fi
fi

# --- Merge coverage ---
echo ""
echo "=== Merging coverage ==="
# ServerHarness writes coverage to per-test subdirectories under GOCOVERDIR
# to avoid races between parallel processes. covdata textfmt doesn't recurse,
# so we must list all directories (parent + subdirs) explicitly.
covdirs=$(find "$COVDIR" -type d | paste -sd, -)
if find "$COVDIR" -name 'cov*' -print -quit | grep -q .; then
  go tool covdata textfmt -i="$covdirs" -o=integration-coverage.txt
fi

profiles=()
[[ -f root-coverage.txt ]] && profiles+=(root-coverage.txt)
[[ -f unit-coverage.txt ]] && profiles+=(unit-coverage.txt)
[[ -f integration-coverage.txt ]] && profiles+=(integration-coverage.txt)

if [[ ${#profiles[@]} -gt 0 ]]; then
  # Deduplicate overlapping entries by taking the max count per block.
  # Without this, Codecov undercounts because it sees duplicate entries
  # where one profile has count=0 for a block the other profile covers.
  {
    echo "mode: atomic"
    grep -h -v '^mode:' "${profiles[@]}" \
      | sort -t' ' -k1,1 \
      | awk '{key=$1" "$2; if (key==prev) {if ($3+0 > max) max=$3+0} else {if (NR>1) print prev, max; prev=key; max=$3+0}} END {print prev, max}'
  } > merged-coverage.txt

  go tool cover -func merged-coverage.txt > coverage-summary.txt
  echo ""
  tail -1 coverage-summary.txt
  echo ""
  # Note: this Go-native summary will usually be higher than Codecov's
  # reported percentage for the same uploaded profile. go tool cover reports
  # statement/block coverage, while Codecov normalizes to line coverage and
  # counts partial lines separately.
  awk '!/0.0%/ {print; if (++n == 40) exit}' coverage-summary.txt
fi

# Propagate test failures
if (( root_rc != 0 || unit_rc != 0 || integ_rc != 0 )); then
  exit 1
fi
