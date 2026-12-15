#!/usr/bin/env bash
# Verify a published amux release the way a new user installs it.
#
# Runs scripts/install-release.sh for VERSION into a fresh temporary HOME
# and bin dir, checks that `amux version` reports that version, then starts
# a throwaway server in a private socket dir and checks that `amux doctor`
# finds no failures (warnings, such as pprof being off, are fine).
#
# It downloads the release from GitHub, so it needs network and is not
# part of the hermetic test suite. Run it after every release:
#
#   make verify-release VERSION=v0.6.0
#
# AMUX_INSTALL_BASE_URL is passed through to install-release.sh, so tests
# can point it at a local server.
set -euo pipefail

usage() {
	echo "usage: verify-release.sh VERSION   (for example v0.6.0)" >&2
}

version="${1:-${VERSION:-}}"
if [[ -z "$version" ]]; then
	usage
	exit 2
fi

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
installer="${AMUX_VERIFY_INSTALLER:-$repo_root/scripts/install-release.sh}"

# Short paths: the server's Unix socket path must stay under ~104 bytes.
work="$(mktemp -d /tmp/amux-verify.XXXXXX)"
home="$work/home"
bin_dir="$work/bin"
socket_dir="$work/s"
session="verify-$$"
server_pid=""
mkdir -p "$home" "$socket_dir"

cleanup() {
	if [[ -n "$server_pid" ]]; then
		kill "$server_pid" 2>/dev/null || true
		wait "$server_pid" 2>/dev/null || true
	fi
	rm -rf "$work"
}
trap cleanup EXIT

fail() {
	echo "verify-release: FAIL: $*" >&2
	exit 1
}

run_amux() {
	HOME="$home" AMUX_SOCKET_DIR="$socket_dir" "$bin_dir/amux" "$@"
}

echo "verify-release: installing $version into $bin_dir"
HOME="$home" bash "$installer" --version "$version" --bin-dir "$bin_dir" ||
	fail "install-release.sh failed for $version"

want="amux ${version#v} build:"
got="$(run_amux version)" || fail "amux version exited non-zero"
if [[ "$got" != "$want"* ]]; then
	fail "amux version printed '$got', want it to start with '$want'"
fi
echo "verify-release: $got"

# Started directly, not through run_amux, so $! is the server and cleanup
# stops it rather than a subshell.
HOME="$home" AMUX_SOCKET_DIR="$socket_dir" "$bin_dir/amux" _server "$session" </dev/null >"$work/server.log" 2>&1 &
server_pid=$!
for _ in $(seq 1 100); do
	[[ -e "$socket_dir/$session" ]] && break
	if ! kill -0 "$server_pid" 2>/dev/null; then
		cat "$work/server.log" >&2
		fail "amux server exited before creating its socket"
	fi
	sleep 0.1
done
[[ -e "$socket_dir/$session" ]] || fail "amux server did not create its socket within 10s"

set +e
run_amux -s "$session" doctor
doctor_rc=$?
set -e
# doctor exits 0 for ok, 1 for warnings and 2 for failures.
if ((doctor_rc > 1)); then
	cat "$work/server.log" >&2
	fail "amux doctor reported failures (exit $doctor_rc)"
fi

echo "verify-release: $version OK"
