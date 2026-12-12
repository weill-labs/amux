package test

import (
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
)

func TestHasOtherActiveTestRunIgnoresCurrentProcessLock(t *testing.T) {
	t.Parallel()

	socketDir := t.TempDir()
	if _, err := writeTestRunLock(socketDir, os.Getpid()); err != nil {
		t.Fatalf("writeTestRunLock(current): %v", err)
	}

	if hasOtherActiveTestRun(socketDir, os.Getpid()) {
		t.Fatal("hasOtherActiveTestRun reported current process as another active test run")
	}
}

func TestTestSocketDirUsesEnvOverride(t *testing.T) {
	socketDir := t.TempDir()
	t.Setenv("AMUX_SOCKET_DIR", socketDir)

	if got := testSocketDir(); got != socketDir {
		t.Fatalf("testSocketDir() = %q, want env override %q", got, socketDir)
	}
}

func TestHasOtherActiveTestRunDetectsLiveOtherProcess(t *testing.T) {
	t.Parallel()

	socketDir := t.TempDir()
	cmd := exec.Command("sleep", "30")
	if err := cmd.Start(); err != nil {
		t.Fatalf("start sleep: %v", err)
	}
	t.Cleanup(func() {
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
			_, _ = cmd.Process.Wait()
		}
	})

	if _, err := writeTestRunLock(socketDir, cmd.Process.Pid); err != nil {
		t.Fatalf("writeTestRunLock(other): %v", err)
	}

	if !hasOtherActiveTestRun(socketDir, os.Getpid()) {
		t.Fatal("hasOtherActiveTestRun did not detect the live other test process")
	}
}

func TestHasOtherActiveTestRunRemovesStaleLocks(t *testing.T) {
	t.Parallel()

	socketDir := t.TempDir()
	cmd := exec.Command("sh", "-c", "exit 0")
	if err := cmd.Start(); err != nil {
		t.Fatalf("start short-lived process: %v", err)
	}
	stalePID := cmd.Process.Pid
	if err := cmd.Wait(); err != nil {
		t.Fatalf("wait short-lived process: %v", err)
	}

	lockPath, err := writeTestRunLock(socketDir, stalePID)
	if err != nil {
		t.Fatalf("writeTestRunLock(stale): %v", err)
	}

	if hasOtherActiveTestRun(socketDir, os.Getpid()) {
		t.Fatal("hasOtherActiveTestRun reported a stale lock as live")
	}
	if _, err := os.Stat(lockPath); !os.IsNotExist(err) {
		t.Fatalf("stale lock %s should be removed, stat err=%v", filepath.Base(lockPath), err)
	}
}

func TestCleanupStaleTestTempDirsRemovesOnlyAmuxTestDirs(t *testing.T) {
	t.Parallel()

	tempRoot := t.TempDir()
	staleTempDir := filepath.Join(tempRoot, "amux-test-stale")
	otherDir := filepath.Join(tempRoot, "not-amux-test-stale")
	matchingFile := filepath.Join(tempRoot, "amux-test-file")
	for _, dir := range []string{staleTempDir, otherDir} {
		if err := os.Mkdir(dir, 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", dir, err)
		}
	}
	if err := os.WriteFile(filepath.Join(staleTempDir, "amux"), nil, 0o644); err != nil {
		t.Fatalf("write stale temp file: %v", err)
	}
	if err := os.WriteFile(matchingFile, nil, 0o644); err != nil {
		t.Fatalf("write matching file: %v", err)
	}

	cleanupStaleTestTempDirsWithDeps(testTempDirCleanupDeps{
		tempRoot:  tempRoot,
		socketDir: t.TempDir(),
		selfPID:   os.Getpid(),
		readDir:   os.ReadDir,
		removeAll: os.RemoveAll,
		hasOtherActiveTestRun: func(string, int) bool {
			return false
		},
	})

	if _, err := os.Stat(staleTempDir); !os.IsNotExist(err) {
		t.Fatalf("stale temp dir should be removed, stat err=%v", err)
	}
	for _, path := range []string{otherDir, matchingFile} {
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("%s should remain, stat err=%v", filepath.Base(path), err)
		}
	}
}

func TestCleanupStaleTestTempDirsSkipsWhenOtherRunActive(t *testing.T) {
	t.Parallel()

	tempRoot := t.TempDir()
	staleTempDir := filepath.Join(tempRoot, "amux-test-stale")
	if err := os.Mkdir(staleTempDir, 0o755); err != nil {
		t.Fatalf("mkdir stale temp dir: %v", err)
	}

	var removeCalls []string
	cleanupStaleTestTempDirsWithDeps(testTempDirCleanupDeps{
		tempRoot:  tempRoot,
		socketDir: t.TempDir(),
		selfPID:   os.Getpid(),
		readDir:   os.ReadDir,
		removeAll: func(path string) error {
			removeCalls = append(removeCalls, path)
			return nil
		},
		hasOtherActiveTestRun: func(string, int) bool {
			return true
		},
	})

	if len(removeCalls) > 0 {
		t.Fatalf("removeAll called despite active run: %s", strings.Join(removeCalls, ", "))
	}
	if _, err := os.Stat(staleTempDir); err != nil {
		t.Fatalf("stale temp dir should remain while another run is active, stat err=%v", err)
	}
}

func TestIsTestSessionAcceptsExpandedEntropy(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		session string
		want    bool
	}{
		{name: "legacy eight hex", session: "t-0123abcd", want: true},
		{name: "expanded sixteen hex", session: "t-0123456789abcdef", want: true},
		{name: "too short", session: "t-1234", want: false},
		{name: "non hex", session: "t-0123456789abcdeg", want: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := isTestSession(tt.session); got != tt.want {
				t.Fatalf("isTestSession(%q) = %t, want %t", tt.session, got, tt.want)
			}
		})
	}
}

func TestParseAmuxServerProcessLineRequiresFullCommand(t *testing.T) {
	t.Parallel()

	pid, session, ok := parseAmuxServerProcessLine("498495 /tmp/amux-test/amux _server t-0123456789abcdef", isTestSession)
	if !ok {
		t.Fatal("parseAmuxServerProcessLine rejected a full amux server command")
	}
	if pid != "498495" || session != "t-0123456789abcdef" {
		t.Fatalf("parseAmuxServerProcessLine() = (%q, %q), want (498495, t-0123456789abcdef)", pid, session)
	}

	if _, _, ok := parseAmuxServerProcessLine("498495 amux", isTestSession); ok {
		t.Fatal("parseAmuxServerProcessLine accepted pgrep output without command arguments")
	}
}

func TestParseAmuxServerProcessLineTakesSessionBeforeServerFlags(t *testing.T) {
	t.Parallel()

	pid, session, ok := parseAmuxServerProcessLine("498495 /tmp/amux-test/amux _server t-0123456789abcdef --idle-settle=500ms --no-meta-refresh", isTestSession)
	if !ok {
		t.Fatal("parseAmuxServerProcessLine rejected a server started with _server flags")
	}
	if pid != "498495" || session != "t-0123456789abcdef" {
		t.Fatalf("parseAmuxServerProcessLine() = (%q, %q), want (498495, t-0123456789abcdef)", pid, session)
	}

	if _, _, ok := parseAmuxServerProcessLine("498495 /tmp/amux-test/amux list t-0123456789abcdef", isTestSession); ok {
		t.Fatal("parseAmuxServerProcessLine accepted a command that is not _server")
	}
}

func TestParseAmuxServerProcessLineAcceptsRemoteSessionSuffix(t *testing.T) {
	t.Parallel()

	pid, session, ok := parseAmuxServerProcessLine("2308581 /tmp/amux-test/amux _server t-01234567@hetzner-1", isTestSession)
	if !ok {
		t.Fatal("parseAmuxServerProcessLine rejected a remote test session")
	}
	if pid != "2308581" || session != "t-01234567" {
		t.Fatalf("parseAmuxServerProcessLine() = (%q, %q), want (2308581, t-01234567)", pid, session)
	}
}

func TestFilterAmuxServerProcessLines(t *testing.T) {
	t.Parallel()

	psOutput := "  4282 /var/folders/T/amux-test-1/amux _server t-633d0de9b5ca8e23\n" +
		"  4300 /var/folders/T/amux-test-1/amux _server bench-0123456789abcdef\n" +
		" 61970 sleep 30\n" +
		" 70000 /Users/me/.local/bin/amux _server main\n" +
		"\n"

	tests := []struct {
		name   string
		prefix string
		want   []string
	}{
		{name: "test sessions", prefix: "t-", want: []string{"4282 /var/folders/T/amux-test-1/amux _server t-633d0de9b5ca8e23"}},
		{name: "bench sessions", prefix: "bench-", want: []string{"4300 /var/folders/T/amux-test-1/amux _server bench-0123456789abcdef"}},
		{name: "no match", prefix: "nope-", want: nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := filterAmuxServerProcessLines(psOutput, tt.prefix)
			if !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("filterAmuxServerProcessLines(%q) = %q, want %q", tt.prefix, got, tt.want)
			}
		})
	}
}

// The orphan sweep must see test servers on every platform. `pgrep -af`
// printed bare PIDs on macOS, so the sweep found nothing to parse there.
func TestListAmuxServerProcessesFindsRunningServer(t *testing.T) {
	t.Parallel()

	session := randomTestSessionName(t)
	fakeAmux := filepath.Join(t.TempDir(), "amux")
	if err := os.WriteFile(fakeAmux, []byte("#!/bin/sh\nsleep 60\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(fakeAmux, "_server", session)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})

	wantPID := strconv.Itoa(cmd.Process.Pid)
	for _, line := range listAmuxServerProcesses("t-") {
		pid, gotSession, ok := parseAmuxServerProcessLine(line, isTestSession)
		if ok && pid == wantPID && gotSession == session {
			return
		}
	}
	t.Fatalf("listAmuxServerProcesses did not report pid %s for %s", wantPID, session)
}

func TestCleanupStaleTestTempDirsRemovesStaleRunSocketDirs(t *testing.T) {
	t.Parallel()

	socketDir := t.TempDir()
	staleRunDir := filepath.Join(socketDir, "test-run-429764938")
	sessionDir := filepath.Join(socketDir, "main-not-a-run")
	runLock := filepath.Join(socketDir, "test-run-9263.lock")
	for _, dir := range []string{staleRunDir, sessionDir} {
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatalf("mkdir %s: %v", dir, err)
		}
	}
	if err := os.WriteFile(filepath.Join(staleRunDir, "t-0123456789abcdef.lock"), nil, 0o600); err != nil {
		t.Fatalf("write stale session lock: %v", err)
	}
	if err := os.WriteFile(runLock, nil, 0o600); err != nil {
		t.Fatalf("write run lock: %v", err)
	}

	cleanupStaleTestTempDirsWithDeps(testTempDirCleanupDeps{
		tempRoot:              t.TempDir(),
		socketDir:             socketDir,
		selfPID:               os.Getpid(),
		readDir:               os.ReadDir,
		removeAll:             os.RemoveAll,
		hasOtherActiveTestRun: func(string, int) bool { return false },
	})

	if _, err := os.Stat(staleRunDir); !os.IsNotExist(err) {
		t.Fatalf("stale run socket dir should be removed, stat err=%v", err)
	}
	for _, path := range []string{sessionDir, runLock} {
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("%s should remain, stat err=%v", filepath.Base(path), err)
		}
	}
}

// A nested amux starts its panes with "$SHELL -l". SHELL must name the
// hermetic wrapper, not the host bash, or nested panes load host profiles.
func TestHarnessShellExportsItselfAsShell(t *testing.T) {
	t.Parallel()

	wrapper := harnessShellPath(t)
	cmd := exec.Command(wrapper, "-l", "-c", `printf %s "$SHELL"`)
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + t.TempDir()}
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("running harness shell: %v", err)
	}
	if got := string(out); got != wrapper {
		t.Fatalf("SHELL inside harness shell = %q, want the wrapper %q", got, wrapper)
	}
}
