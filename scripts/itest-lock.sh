# shellcheck shell=bash
# Shared lock for integration test runs.
#
# Several agents share one machine, and each `go test ./test` run starts
# hundreds of amux servers. Agents take turns by holding
# "$TMPDIR/amux-itest.lock" with lockf while their integration tests run.
#
# A caller that already holds the lock (for example an agent running
# `lockf -k "$TMPDIR/amux-itest.lock" git push`, whose pre-push hook reaches
# this code) sets AMUX_ITEST_LOCK_HELD=1. A nested lockf on the same file
# would wait for its own parent forever, so we skip locking then.

itest_lock_path() {
  printf '%s/amux-itest.lock\n' "${TMPDIR:-/tmp}"
}

# run_with_itest_lock CMD [ARGS...] runs CMD holding the shared lock, with
# AMUX_ITEST_LOCK_HELD=1 exported so nested callers do not lock again.
run_with_itest_lock() {
  if [[ "${AMUX_ITEST_LOCK_HELD:-}" == "1" ]]; then
    "$@"
    return
  fi
  if ! command -v lockf >/dev/null 2>&1; then
    echo "warning: lockf not found; running integration tests without $(itest_lock_path)" >&2
    "$@"
    return
  fi
  echo "Waiting for $(itest_lock_path) (shared integration-test lock)..." >&2
  AMUX_ITEST_LOCK_HELD=1 lockf -k "$(itest_lock_path)" "$@"
}
