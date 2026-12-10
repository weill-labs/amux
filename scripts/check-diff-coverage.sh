#!/usr/bin/env bash
set -euo pipefail

BASE_REF="origin/main"
PROFILE="merged-coverage.txt"
RUN_COVERAGE=true
FETCH_BASE=true
TARGET=""
UNIT_ONLY=false
WARN_ONLY=false

usage() {
  cat <<'EOF'
usage: scripts/check-diff-coverage.sh [--base ref] [--profile path] [--target percent] [--reuse-existing] [--no-fetch] [--unit-only] [--warn-only]

  --unit-only  measure coverage from unit tests only (fast; the pre-push mode)
  --warn-only  report low diff coverage as a warning instead of failing
EOF
}

while [[ $# -gt 0 ]]; do
  case "$1" in
    --base)
      BASE_REF="$2"
      shift 2
      ;;
    --profile)
      PROFILE="$2"
      shift 2
      ;;
    --target)
      TARGET="$2"
      shift 2
      ;;
    --reuse-existing)
      RUN_COVERAGE=false
      shift
      ;;
    --no-fetch)
      FETCH_BASE=false
      shift
      ;;
    --unit-only)
      UNIT_ONLY=true
      shift
      ;;
    --warn-only)
      WARN_ONLY=true
      shift
      ;;
    --help|-h)
      usage
      exit 0
      ;;
    *)
      usage >&2
      exit 1
      ;;
  esac
done

if [[ "$FETCH_BASE" == true ]]; then
  git fetch origin main >/dev/null
fi

if ! git rev-parse --verify "$BASE_REF" >/dev/null 2>&1; then
  echo "missing base ref: $BASE_REF" >&2
  exit 1
fi

if ! git diff --name-only "${BASE_REF}...HEAD" | grep -qE '\.go$'; then
  echo "Diff coverage check: no changed Go files against ${BASE_REF}"
  exit 0
fi

if [[ -z "$TARGET" ]]; then
  TARGET=70
fi

coverage_outputs=(
  root-coverage.txt
  unit-coverage.txt
  integration-coverage.txt
  merged-coverage.txt
  coverage-summary.txt
)
declare -A had_file=()
for file in "${coverage_outputs[@]}"; do
  if [[ -e "$file" ]]; then
    had_file["$file"]=1
  else
    had_file["$file"]=0
  fi
done

cleanup_generated_outputs() {
  if [[ "$RUN_COVERAGE" != true ]]; then
    return
  fi
  for file in "${coverage_outputs[@]}"; do
    if [[ "${had_file[$file]}" == "0" ]]; then
      rm -f "$file"
    fi
  done
}
trap cleanup_generated_outputs EXIT

if [[ "$RUN_COVERAGE" == true ]]; then
  coverage_args=(--keep-files)
  if [[ "$UNIT_ONLY" == true ]]; then
    coverage_args+=(--unit-only)
    echo "Running unit-test coverage before diff coverage check..."
  else
    echo "Running merged coverage before diff coverage check..."
  fi
  coverage_rc=0
  bash scripts/coverage.sh "${coverage_args[@]}" || coverage_rc=$?
  if [[ "$coverage_rc" -ne 0 && ! -f "$PROFILE" ]]; then
    echo "coverage generation failed and did not produce $PROFILE" >&2
    exit "$coverage_rc"
  fi
fi

MODULE_PATH=$(go list -m)
diff_rc=0
go run ./cmd/diffcoverage \
  --base "$BASE_REF" \
  --module "$MODULE_PATH" \
  --profile "$PROFILE" \
  --target "$TARGET" || diff_rc=$?

if [[ "$diff_rc" -ne 0 && "$WARN_ONLY" == true ]]; then
  echo "warning: diff coverage is below ${TARGET}% (not blocking)." >&2
  if [[ "$UNIT_ONLY" == true ]]; then
    echo "  Measured from unit tests only: lines covered only by integration tests count as uncovered." >&2
    echo "  Run 'make diff-coverage' for the merged unit + integration number." >&2
  fi
  diff_rc=0
fi

# Failing tests block the push even when diff coverage passes.
if [[ "${coverage_rc:-0}" -ne 0 ]]; then
  echo "ERROR: test suites failed (scripts/coverage.sh exit $coverage_rc); see the test output above" >&2
  exit "$coverage_rc"
fi
exit "$diff_rc"
