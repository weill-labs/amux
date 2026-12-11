package reload

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/fsnotify/fsnotify"
)

func fakeVersionedBinaryScript(build string) string {
	return fmt.Sprintf(`#!/usr/bin/env bash
set -euo pipefail

if [[ "${1:-}" == "version" && "${2:-}" == "--json" ]]; then
	printf '{"build":"%s","checkpoint_version":2}\n'
	exit 0
fi

if [[ "${1:-}" == "version" ]]; then
	printf 'amux build: %s (checkpoint v2)\n'
	exit 0
fi

if [[ "${1:-}" == "install-terminfo" ]]; then
	exit 0
fi

printf 'unexpected args: %%s\n' "$*" >&2
exit 1
`, build, build)
}

func writeFakeVersionedBinary(tb testing.TB, path, build string) {
	tb.Helper()

	script := fakeVersionedBinaryScript(build)
	if err := os.WriteFile(path, []byte(script), 0755); err != nil {
		tb.Fatalf("write fake binary %s: %v", path, err)
	}
}

func newInstallScriptToolDir(tb testing.TB, newBuild string) string {
	tb.Helper()

	goPath, err := exec.LookPath("go")
	if err != nil {
		tb.Fatalf("look up go: %v", err)
	}
	idPath, err := exec.LookPath("id")
	if err != nil {
		tb.Fatalf("look up id: %v", err)
	}

	dir := tb.TempDir()
	writeTool := func(name, body string) {
		tb.Helper()
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(body), 0755); err != nil {
			tb.Fatalf("write fake %s: %v", name, err)
		}
	}

	writeTool("go", fmt.Sprintf(`#!/usr/bin/env bash
set -euo pipefail

if [[ "${1:-}" == "build" ]]; then
	out=""
	while [[ $# -gt 0 ]]; do
		case "$1" in
			-o)
				out="$2"
				shift 2
				;;
			*)
				shift
				;;
		esac
	done

	if [[ -z "$out" ]]; then
		echo "fake go build: missing -o" >&2
		exit 1
	fi

	cat >"$out" <<'EOF'
%s
EOF
	chmod +x "$out"
	exit 0
fi

exec %q "$@"
`, fakeVersionedBinaryScript(newBuild), goPath))
	writeTool("codesign", "#!/usr/bin/env bash\nexit 0\n")
	writeTool("xattr", "#!/usr/bin/env bash\nexit 0\n")
	// install.sh probes every socket in /tmp/amux-$(id -u) for live sessions.
	// Point it at a directory that does not exist so the test neither talks to
	// the developer's real sessions nor pays for probing their stale sockets.
	writeTool("id", fmt.Sprintf(`#!/usr/bin/env bash
set -euo pipefail

if [[ "${1:-}" == "-u" ]]; then
	printf '%%s\n' %q
	exit 0
fi

exec %q "$@"
`, "reload-test-"+filepath.Base(dir), idPath))

	return dir
}

func installScriptEnv(home, toolDir string) []string {
	env := append([]string{}, os.Environ()...)
	replacedHome := false
	replacedPath := false
	for i, e := range env {
		switch {
		case strings.HasPrefix(e, "HOME="):
			env[i] = "HOME=" + home
			replacedHome = true
		case strings.HasPrefix(e, "PATH="):
			env[i] = "PATH=" + toolDir + string(os.PathListSeparator) + strings.TrimPrefix(e, "PATH=")
			replacedPath = true
		}
	}
	if !replacedHome {
		env = append(env, "HOME="+home)
	}
	if !replacedPath {
		env = append(env, "PATH="+toolDir)
	}
	return env
}

func TestResetDebounceTimerCreatesTimer(t *testing.T) {
	t.Parallel()

	timer := resetDebounceTimer(nil, 20*time.Millisecond)
	defer func() {
		if !timer.Stop() {
			select {
			case <-timer.C:
			default:
			}
		}
	}()

	select {
	case <-timer.C:
	case <-time.After(500 * time.Millisecond):
		t.Fatal("expected debounce timer to fire")
	}
}

func TestResetDebounceTimerDrainsExpiredUnreadTimer(t *testing.T) {
	t.Parallel()

	timer := time.NewTimer(20 * time.Millisecond)
	time.Sleep(50 * time.Millisecond)

	timer = resetDebounceTimer(timer, 80*time.Millisecond)
	defer func() {
		if !timer.Stop() {
			select {
			case <-timer.C:
			default:
			}
		}
	}()

	select {
	case <-timer.C:
		t.Fatal("debounce timer should not fire immediately after reset")
	case <-time.After(30 * time.Millisecond):
	}
}

func TestResetDebounceTimerHandlesExpiredDrainedTimer(t *testing.T) {
	t.Parallel()

	timer := time.NewTimer(20 * time.Millisecond)
	select {
	case <-timer.C:
	case <-time.After(500 * time.Millisecond):
		t.Fatal("expected timer to expire before reset")
	}

	timer = resetDebounceTimer(timer, 80*time.Millisecond)
	defer func() {
		if !timer.Stop() {
			select {
			case <-timer.C:
			default:
			}
		}
	}()

	select {
	case <-timer.C:
		t.Fatal("debounce timer should not fire immediately after drained reset")
	case <-time.After(30 * time.Millisecond):
	}
}

func TestWatchEventMatchesTarget(t *testing.T) {
	t.Parallel()

	if !watchEventMatchesTarget(fsnotify.Event{Name: "/tmp/amux", Op: fsnotify.Write}, "amux", false) {
		t.Fatal("write event for target binary should match")
	}
	if !watchEventMatchesTarget(fsnotify.Event{Name: "/tmp/amux", Op: fsnotify.Create}, "amux", false) {
		t.Fatal("create event for target binary should match")
	}
	if !watchEventMatchesTarget(fsnotify.Event{Name: "/tmp/amux", Op: fsnotify.Rename}, "amux", false) {
		t.Fatal("rename event for target binary should match")
	}
	if watchEventMatchesTarget(fsnotify.Event{Name: "/tmp/amux", Op: fsnotify.Chmod}, "amux", false) {
		t.Fatal("chmod event for a regular target binary should not match")
	}
	if !watchEventMatchesTarget(fsnotify.Event{Name: "/tmp/amux", Op: fsnotify.Chmod}, "amux", true) {
		t.Fatal("chmod event for a symlink target binary should match")
	}
	if watchEventMatchesTarget(fsnotify.Event{Name: "/tmp/other", Op: fsnotify.Write}, "amux", false) {
		t.Fatal("write event for a different file should not match")
	}
	if watchEventMatchesTarget(fsnotify.Event{Name: "/tmp/amux", Op: fsnotify.Remove}, "amux", true) {
		t.Fatal("remove event for target binary should not match")
	}
}

func TestNormalizeExecutablePathPreservesSymlinkPath(t *testing.T) {
	t.Parallel()

	linkPath := filepath.Join(t.TempDir(), "amux-test")
	if err := os.Symlink(os.Args[0], linkPath); err != nil {
		t.Fatalf("symlink test binary: %v", err)
	}

	got, err := NormalizeExecutablePath(linkPath)
	if err != nil {
		t.Fatalf("NormalizeExecutablePath(%q): %v", linkPath, err)
	}
	if got != linkPath {
		t.Fatalf("NormalizeExecutablePath(%q) = %q, want %q", linkPath, got, linkPath)
	}
}

func TestNormalizeExecutablePathRejectsEmptyPath(t *testing.T) {
	t.Parallel()

	if _, err := NormalizeExecutablePath(""); err == nil {
		t.Fatal("NormalizeExecutablePath(\"\") should fail")
	}
}

func TestNormalizeExecutablePathRejectsMissingPath(t *testing.T) {
	t.Parallel()

	missingPath := filepath.Join(t.TempDir(), "missing-amux")
	if _, err := NormalizeExecutablePath(missingPath); err == nil {
		t.Fatalf("NormalizeExecutablePath(%q) should fail", missingPath)
	}
}

func TestResolveExecutablePreservesSymlinkPath(t *testing.T) {
	if os.Getenv("AMUX_RESOLVE_EXEC_HELPER") == "1" {
		execPath, err := ResolveExecutable()
		if err != nil {
			fmt.Fprint(os.Stderr, err)
			os.Exit(2)
		}
		fmt.Print(execPath)
		os.Exit(0)
	}

	t.Parallel()
	if runtime.GOOS != "darwin" {
		t.Skip("os.Executable preserves the invoked symlink path on macOS only")
	}

	linkPath := filepath.Join(t.TempDir(), "amux-test")
	if err := os.Symlink(os.Args[0], linkPath); err != nil {
		t.Fatalf("symlink test binary: %v", err)
	}

	cmd := exec.Command(linkPath, "-test.run=TestResolveExecutablePreservesSymlinkPath")
	cmd.Env = append(os.Environ(),
		"AMUX_RESOLVE_EXEC_HELPER=1",
		"AMUX_SESSION=",
		"TMUX=",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("resolve executable helper failed: %v\n%s", err, out)
	}

	got := strings.TrimSpace(string(out))
	if got != linkPath {
		t.Fatalf("ResolveExecutable() via symlink = %q, want %q", got, linkPath)
	}
}

func TestWatchEventIsReloadCue(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		event fsnotify.Event
		want  bool
	}{
		{name: "write to binary", event: fsnotify.Event{Name: "/tmp/amux", Op: fsnotify.Write}, want: true},
		{name: "temp file renamed onto binary", event: fsnotify.Event{Name: "/tmp/.amux.tmp.x", Op: fsnotify.Rename}, want: true},
		{name: "file created beside binary", event: fsnotify.Event{Name: "/tmp/other", Op: fsnotify.Create}, want: true},
		{name: "write to other file", event: fsnotify.Event{Name: "/tmp/other", Op: fsnotify.Write}, want: false},
		{name: "chmod of other file", event: fsnotify.Event{Name: "/tmp/other", Op: fsnotify.Chmod}, want: false},
		{name: "removal of other file", event: fsnotify.Event{Name: "/tmp/other", Op: fsnotify.Remove}, want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := watchEventIsReloadCue(tt.event, "amux", false); got != tt.want {
				t.Fatalf("watchEventIsReloadCue(%v) = %v, want %v", tt.event, got, tt.want)
			}
		})
	}
}

func TestDrainPendingReloadEvents(t *testing.T) {
	t.Parallel()

	events := make(chan fsnotify.Event, 4)
	errors := make(chan error, 2)
	events <- fsnotify.Event{Name: "/tmp/other", Op: fsnotify.Write}
	events <- fsnotify.Event{Name: "/tmp/amux", Op: fsnotify.Write}
	errors <- nil

	if !drainPendingReloadEvents(events, errors, "amux", false) {
		t.Fatal("drain should report a matching pending reload event")
	}
	if len(events) != 0 {
		t.Fatalf("drain should consume all pending events, got %d left", len(events))
	}
	if len(errors) != 0 {
		t.Fatalf("drain should consume pending errors, got %d left", len(errors))
	}
}

func TestDrainPendingReloadEventsNoMatch(t *testing.T) {
	t.Parallel()

	events := make(chan fsnotify.Event, 2)
	errors := make(chan error, 1)
	events <- fsnotify.Event{Name: "/tmp/other", Op: fsnotify.Write}
	errors <- nil

	if drainPendingReloadEvents(events, errors, "amux", false) {
		t.Fatal("drain should ignore unrelated pending events")
	}
}

func TestWatchBinaryDebounce(t *testing.T) {
	t.Parallel()

	// Create a temp directory with a fake binary
	dir := t.TempDir()
	binPath := filepath.Join(dir, "amux-test")
	writeFakeVersionedBinary(t, binPath, "v1")

	triggerReload := make(chan struct{}, 1)
	ready := make(chan struct{})
	stop := make(chan struct{})
	t.Cleanup(func() { close(stop) })
	go watchBinary(binPath, "", triggerReload, ready, stop)
	<-ready

	// Write to the file multiple times in quick succession (simulates go build)
	for i := 0; i < 5; i++ {
		writeFakeVersionedBinary(t, binPath, fmt.Sprintf("v2-%d", i))
		time.Sleep(20 * time.Millisecond)
	}

	// Should get exactly one trigger after debounce settles
	select {
	case <-triggerReload:
		// Good — got the debounced trigger
	case <-time.After(2 * time.Second):
		t.Fatal("expected reload trigger after debounce, got none")
	}

	// Should NOT get a second trigger (debounce coalesced all writes)
	select {
	case <-triggerReload:
		t.Fatal("got unexpected second reload trigger — debounce failed")
	case <-time.After(500 * time.Millisecond):
		// Good — no extra trigger
	}
}

func TestWatchBinaryIgnoresOtherFiles(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	binPath := filepath.Join(dir, "amux-test")
	otherPath := filepath.Join(dir, "other-file")

	writeFakeVersionedBinary(t, binPath, "v1")

	triggerReload := make(chan struct{}, 1)
	ready := make(chan struct{})
	stop := make(chan struct{})
	t.Cleanup(func() { close(stop) })
	go watchBinary(binPath, "", triggerReload, ready, stop)
	<-ready

	// Write to a different file in the same directory
	if err := os.WriteFile(otherPath, []byte("noise"), 0644); err != nil {
		t.Fatalf("WriteFile(%q): %v", otherPath, err)
	}
	time.Sleep(500 * time.Millisecond)

	// Should NOT trigger reload
	select {
	case <-triggerReload:
		t.Fatal("reload triggered by unrelated file change")
	case <-time.After(500 * time.Millisecond):
		// Good — ignored
	}
}

func TestWatchBinaryNilReady(t *testing.T) {
	t.Parallel()

	// Passing nil for the ready channel should not panic.
	dir := t.TempDir()
	binPath := filepath.Join(dir, "amux-test")
	writeFakeVersionedBinary(t, binPath, "v1")

	triggerReload := make(chan struct{}, 1)
	stop := make(chan struct{})
	t.Cleanup(func() { close(stop) })
	go watchBinary(binPath, "", triggerReload, nil, stop)

	// Inherent race: cannot use ready channel since we're testing nil.
	// Generous 2s fallback timeout below handles slow CI.
	<-time.After(200 * time.Millisecond) // let watcher register
	writeFakeVersionedBinary(t, binPath, "v2")

	select {
	case <-triggerReload:
		// Good — watcher works with nil ready channel
	case <-time.After(2 * time.Second):
		t.Fatal("expected reload trigger with nil ready channel")
	}
}

func TestWatchBinaryBadDirClosesReady(t *testing.T) {
	t.Parallel()

	// When the directory doesn't exist, watcher.Add fails and ready
	// should still be closed so callers don't block forever.
	ready := make(chan struct{})
	triggerReload := make(chan struct{}, 1)

	go WatchBinary("/nonexistent/path/amux-test", triggerReload, ready)

	select {
	case <-ready:
		// Good — ready was closed despite the error
	case <-time.After(2 * time.Second):
		t.Fatal("ready channel should be closed when watcher.Add fails")
	}
}

func TestWatchBinaryDeleteAndRecreate(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	binPath := filepath.Join(dir, "amux-test")

	writeFakeVersionedBinary(t, binPath, "v1")

	triggerReload := make(chan struct{}, 1)
	ready := make(chan struct{})
	stop := make(chan struct{})
	t.Cleanup(func() { close(stop) })
	go watchBinary(binPath, "", triggerReload, ready, stop)
	<-ready

	// Delete and recreate (simulates build tools that replace via rename)
	os.Remove(binPath)
	time.Sleep(50 * time.Millisecond)
	writeFakeVersionedBinary(t, binPath, "v2")

	// Should trigger reload after debounce
	select {
	case <-triggerReload:
		// Good
	case <-time.After(2 * time.Second):
		t.Fatal("expected reload trigger after delete+create, got none")
	}
}

func TestWatchBinaryWaitsForExecutableReady(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	binPath := filepath.Join(dir, "amux-test")
	writeFakeVersionedBinary(t, binPath, "v1")

	triggerReload := make(chan struct{}, 1)
	ready := make(chan struct{})
	stop := make(chan struct{})
	t.Cleanup(func() { close(stop) })
	go watchBinary(binPath, "", triggerReload, ready, stop)
	<-ready

	if err := os.WriteFile(binPath, []byte("not an executable"), 0755); err != nil {
		t.Fatalf("write invalid replacement: %v", err)
	}

	select {
	case <-triggerReload:
		t.Fatal("reload triggered before replacement path became executable")
	case <-time.After(400 * time.Millisecond):
	}

	writeFakeVersionedBinary(t, binPath, "v2")

	select {
	case <-triggerReload:
	case <-time.After(2 * time.Second):
		t.Fatal("expected reload trigger after executable replacement became ready")
	}
}

func TestExecutablePrefixLooksValid(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		prefix []byte
		want   bool
	}{
		{name: "empty", prefix: nil, want: false},
		{name: "short shebang", prefix: []byte("#!"), want: true},
		{name: "short invalid", prefix: []byte("ab"), want: false},
		{name: "elf", prefix: []byte{0x7f, 'E', 'L', 'F'}, want: true},
		{name: "mach o 32", prefix: []byte{0xfe, 0xed, 0xfa, 0xce}, want: true},
		{name: "mach o 32 swapped", prefix: []byte{0xce, 0xfa, 0xed, 0xfe}, want: true},
		{name: "mach o 64", prefix: []byte{0xfe, 0xed, 0xfa, 0xcf}, want: true},
		{name: "mach o 64 swapped", prefix: []byte{0xcf, 0xfa, 0xed, 0xfe}, want: true},
		{name: "fat", prefix: []byte{0xca, 0xfe, 0xba, 0xbe}, want: true},
		{name: "fat swapped", prefix: []byte{0xbe, 0xba, 0xfe, 0xca}, want: true},
		{name: "fat64", prefix: []byte{0xca, 0xfe, 0xba, 0xbf}, want: true},
		{name: "fat64 swapped", prefix: []byte{0xbf, 0xba, 0xfe, 0xca}, want: true},
		{name: "invalid four byte prefix", prefix: []byte("nope"), want: false},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			if got := executablePrefixLooksValid(tt.prefix); got != tt.want {
				t.Fatalf("executablePrefixLooksValid(%v) = %v, want %v", tt.prefix, got, tt.want)
			}
		})
	}
}

func TestExecutablePathReady(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	missingPath := filepath.Join(dir, "missing")
	invalidPath := filepath.Join(dir, "invalid")
	if err := os.WriteFile(invalidPath, []byte("not an executable"), 0755); err != nil {
		t.Fatalf("write invalid executable: %v", err)
	}
	scriptPath := filepath.Join(dir, "script")
	writeFakeVersionedBinary(t, scriptPath, "ready")
	notExecPath := filepath.Join(dir, "not-exec")
	if err := os.WriteFile(notExecPath, []byte(fakeVersionedBinaryScript("notexec")), 0644); err != nil {
		t.Fatalf("write non-executable script: %v", err)
	}
	unreadablePath := filepath.Join(dir, "unreadable")
	if err := os.WriteFile(unreadablePath, []byte(fakeVersionedBinaryScript("unreadable")), 0700); err != nil {
		t.Fatalf("write unreadable script seed: %v", err)
	}
	if err := os.Chmod(unreadablePath, 0111); err != nil {
		t.Fatalf("chmod unreadable script: %v", err)
	}

	tests := []struct {
		name string
		path string
		want bool
	}{
		{name: "missing", path: missingPath, want: false},
		{name: "invalid executable bytes", path: invalidPath, want: false},
		{name: "valid script", path: scriptPath, want: true},
		{name: "missing execute bit", path: notExecPath, want: false},
		{name: "missing read bit", path: unreadablePath, want: false},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			if got := executablePathReady(tt.path); got != tt.want {
				t.Fatalf("executablePathReady(%q) = %v, want %v", tt.path, got, tt.want)
			}
		})
	}
}

func TestWatchBinaryInstallScriptSequence(t *testing.T) {
	t.Parallel()

	cwd, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	repoRoot := filepath.Clean(filepath.Join(cwd, "..", ".."))

	home := t.TempDir()
	binPath := filepath.Join(home, ".local", "bin", "amux")
	if err := os.MkdirAll(filepath.Dir(binPath), 0755); err != nil {
		t.Fatalf("creating install dir: %v", err)
	}
	writeFakeVersionedBinary(t, binPath, "oldbuild")

	triggerReload := make(chan struct{}, 1)
	ready := make(chan struct{})
	stop := make(chan struct{})
	t.Cleanup(func() { close(stop) })
	go watchBinary(binPath, "", triggerReload, ready, stop)
	<-ready

	toolDir := newInstallScriptToolDir(t, "newbuild")
	cmd := exec.Command("bash", filepath.Join(repoRoot, "scripts", "install.sh"), binPath)
	cmd.Dir = repoRoot
	cmd.Env = installScriptEnv(home, toolDir)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("install script failed: %v\n%s", err, out)
	}

	select {
	case <-triggerReload:
	case <-time.After(2 * time.Second):
		t.Fatal("expected reload trigger after install script replacement, got none")
	}

	select {
	case <-triggerReload:
		t.Fatal("got unexpected second reload trigger after install script replacement")
	case <-time.After(500 * time.Millisecond):
	}
}

func TestWatchBinaryInstallScriptSequenceViaSymlinkPath(t *testing.T) {
	t.Parallel()

	cwd, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	repoRoot := filepath.Clean(filepath.Join(cwd, "..", ".."))

	home := t.TempDir()
	binDir := filepath.Join(home, ".local", "bin")
	binPath := filepath.Join(binDir, "amux")
	realPath := filepath.Join(binDir, "amux-real")
	if err := os.MkdirAll(binDir, 0755); err != nil {
		t.Fatalf("creating install dir: %v", err)
	}
	writeFakeVersionedBinary(t, realPath, "oldbuild")
	if err := os.Symlink(realPath, binPath); err != nil {
		t.Fatalf("creating symlinked install path: %v", err)
	}

	triggerReload := make(chan struct{}, 1)
	ready := make(chan struct{})
	stop := make(chan struct{})
	t.Cleanup(func() { close(stop) })
	go watchBinary(binPath, "", triggerReload, ready, stop)
	<-ready

	toolDir := newInstallScriptToolDir(t, "newbuild")
	cmd := exec.Command("bash", filepath.Join(repoRoot, "scripts", "install.sh"), binPath)
	cmd.Dir = repoRoot
	cmd.Env = installScriptEnv(home, toolDir)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("install script via symlink failed: %v\n%s", err, out)
	}

	select {
	case <-triggerReload:
	case <-time.After(2 * time.Second):
		t.Fatal("expected reload trigger after install script replaced symlink path, got none")
	}

	select {
	case <-triggerReload:
		t.Fatal("got unexpected second reload trigger after symlink install replacement")
	case <-time.After(500 * time.Millisecond):
	}
}

func TestWatchBinaryViaSymlinkIgnoresLaunchesButNotInstalls(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	realPath := filepath.Join(dir, "amux-real")
	binPath := filepath.Join(dir, "amux")
	writeFakeVersionedBinary(t, realPath, "oldbuild")
	if err := os.Symlink(realPath, binPath); err != nil {
		t.Fatalf("creating symlinked launch path: %v", err)
	}

	triggerReload := make(chan struct{}, 1)
	ready := make(chan struct{})
	stop := make(chan struct{})
	t.Cleanup(func() { close(stop) })
	go watchBinary(binPath, "", triggerReload, ready, stop)
	<-ready

	// Running the binary updates its access time, which macOS reports as a
	// Chmod on the symlinked path. That is a launch, not an install.
	for _, launch := range []string{binPath, realPath} {
		if out, err := exec.Command(launch, "version").CombinedOutput(); err != nil {
			t.Fatalf("running %s: %v\n%s", launch, err, out)
		}
	}
	select {
	case <-triggerReload:
		t.Fatal("running the binary triggered a reload")
	case <-time.After(600 * time.Millisecond):
	}

	// Installing replaces the launch path with a new file.
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	repoRoot := filepath.Clean(filepath.Join(cwd, "..", ".."))
	cmd := exec.Command("bash", filepath.Join(repoRoot, "scripts", "install.sh"), binPath)
	cmd.Dir = repoRoot
	cmd.Env = installScriptEnv(t.TempDir(), newInstallScriptToolDir(t, "newbuild"))
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("install script via symlink failed: %v\n%s", err, out)
	}
	select {
	case <-triggerReload:
	case <-time.After(2 * time.Second):
		t.Fatal("expected reload trigger after install replaced the symlinked path, got none")
	}
}

func TestBinaryChanged(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	path := filepath.Join(dir, "amux")
	writeFakeVersionedBinary(t, path, "v1")
	original := statBinary(path)
	if original == nil {
		t.Fatal("statBinary of written binary returned nil")
	}

	accessed := filepath.Join(dir, "accessed")
	writeFakeVersionedBinary(t, accessed, "v1")
	accessedBefore := statBinary(accessed)
	accessedInfo, err := os.Stat(accessed)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(accessed, time.Now().Add(time.Hour), accessedInfo.ModTime()); err != nil {
		t.Fatalf("changing access time: %v", err)
	}

	resized := filepath.Join(dir, "resized")
	writeFakeVersionedBinary(t, resized, "v1")
	resizedBefore := statBinary(resized)
	writeFakeVersionedBinary(t, resized, "v1-longer")

	touched := filepath.Join(dir, "touched")
	writeFakeVersionedBinary(t, touched, "v1")
	touchedBefore := statBinary(touched)
	touchedInfo, err := os.Stat(touched)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(touched, time.Now(), touchedInfo.ModTime().Add(time.Second)); err != nil {
		t.Fatalf("changing modification time: %v", err)
	}

	other := filepath.Join(dir, "other")
	writeFakeVersionedBinary(t, other, "v1")

	tests := []struct {
		name       string
		prev, next *BinaryIdentity
		want       bool
	}{
		{name: "same file unchanged", prev: original, next: statBinary(path), want: false},
		{name: "access time only", prev: accessedBefore, next: statBinary(accessed), want: false},
		{name: "contents resized", prev: resizedBefore, next: statBinary(resized), want: true},
		{name: "modification time", prev: touchedBefore, next: statBinary(touched), want: true},
		{name: "different file", prev: original, next: statBinary(other), want: true},
		{name: "unknown before", prev: nil, next: original, want: true},
		{name: "unknown after", prev: original, next: statBinary(filepath.Join(dir, "missing")), want: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := binaryChanged(tt.prev, tt.next); got != tt.want {
				t.Fatalf("binaryChanged = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestParseBinaryIdentity(t *testing.T) {
	t.Parallel()

	id := BinaryIdentity{Dev: 16777231, Ino: 123456, Size: 2048, ModTimeNanos: 1765450000123456789}
	tests := []struct {
		name   string
		in     string
		want   BinaryIdentity
		wantOK bool
	}{
		{name: "round trip", in: id.String(), want: id, wantOK: true},
		{name: "empty", in: "", wantOK: false},
		{name: "too few fields", in: "1:2:3", wantOK: false},
		{name: "not numbers", in: "a:b:c:d", wantOK: false},
		{name: "trailing junk", in: id.String() + "x", wantOK: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, ok := ParseBinaryIdentity(tt.in)
			if ok != tt.wantOK || got != tt.want {
				t.Fatalf("ParseBinaryIdentity(%q) = %+v, %v; want %+v, %v", tt.in, got, ok, tt.want, tt.wantOK)
			}
		})
	}
}

func TestExecIdentityEnvVar(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	binPath := filepath.Join(dir, "amux")
	writeFakeVersionedBinary(t, binPath, "v1")

	got := ExecIdentityEnvVar(binPath)
	want := ExecIdentityEnv + "=" + statBinary(binPath).String()
	if got != want {
		t.Fatalf("ExecIdentityEnvVar = %q, want %q", got, want)
	}
	if got := ExecIdentityEnvVar(filepath.Join(dir, "missing")); got != "" {
		t.Fatalf("ExecIdentityEnvVar(missing) = %q, want empty", got)
	}
}

// startWatcherSince starts a watcher on binPath that inherited since, and
// returns its trigger channel once the watcher is registered.
func startWatcherSince(t *testing.T, binPath, since string) <-chan struct{} {
	t.Helper()
	triggerReload := make(chan struct{}, 1)
	ready := make(chan struct{})
	stop := make(chan struct{})
	t.Cleanup(func() { close(stop) })
	go watchBinary(binPath, since, triggerReload, ready, stop)
	<-ready
	return triggerReload
}

func installOver(t *testing.T, binPath, build string) {
	t.Helper()
	tmp := filepath.Join(filepath.Dir(binPath), ".amux.tmp."+build)
	writeFakeVersionedBinary(t, tmp, build)
	if err := os.Rename(tmp, binPath); err != nil {
		t.Fatalf("installing %s: %v", build, err)
	}
}

func TestWatchBinarySinceReloadsWhenReplacedBeforeWatching(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		inherit    bool
		wantReload bool
	}{
		{name: "identity inherited from the exec", inherit: true, wantReload: true},
		{name: "no identity, as on a fresh start", inherit: false, wantReload: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			binPath := filepath.Join(t.TempDir(), "amux")
			writeFakeVersionedBinary(t, binPath, "oldbuild")
			since := ""
			if tt.inherit {
				since = statBinary(binPath).String()
			}

			// Installed after the old process exec'd, before the new one
			// started watching: no event will ever report it.
			installOver(t, binPath, "newbuild")

			triggerReload := startWatcherSince(t, binPath, since)
			select {
			case <-triggerReload:
				if !tt.wantReload {
					t.Fatal("unexpected reload")
				}
			case <-time.After(time.Second):
				if tt.wantReload {
					t.Fatal("expected a reload for a binary replaced before watching began, got none")
				}
			}
		})
	}
}

func TestWatchBinarySinceUnchangedBinaryDoesNotReload(t *testing.T) {
	t.Parallel()

	binPath := filepath.Join(t.TempDir(), "amux")
	writeFakeVersionedBinary(t, binPath, "v1")

	triggerReload := startWatcherSince(t, binPath, statBinary(binPath).String())
	select {
	case <-triggerReload:
		t.Fatal("reload triggered for the binary that was exec'd")
	case <-time.After(600 * time.Millisecond):
	}
}

func TestWatchBinarySinceWaitsForReplacementToBeExecutable(t *testing.T) {
	t.Parallel()

	binPath := filepath.Join(t.TempDir(), "amux")
	writeFakeVersionedBinary(t, binPath, "v1")
	since := statBinary(binPath).String()

	// The replacement is still being written when the watcher starts.
	if err := os.WriteFile(binPath, []byte("partial"), 0755); err != nil {
		t.Fatalf("writing partial replacement: %v", err)
	}
	triggerReload := startWatcherSince(t, binPath, since)
	select {
	case <-triggerReload:
		t.Fatal("reload triggered before the replacement was executable")
	case <-time.After(400 * time.Millisecond):
	}

	writeFakeVersionedBinary(t, binPath, "v2")
	select {
	case <-triggerReload:
	case <-time.After(2 * time.Second):
		t.Fatal("expected a reload once the replacement became executable, got none")
	}
}
