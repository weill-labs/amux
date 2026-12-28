package test

import (
	"encoding/hex"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/weill-labs/amux/internal/procsignal"
	"github.com/weill-labs/amux/internal/proto"
	"github.com/weill-labs/amux/internal/testenv"
)

// amuxBin is the path to the built amux binary, set in TestMain.
var amuxBin string

// amuxReplacementBin is a second copy of amuxBin, already launched once,
// that rewriteBinaryAtomic links into place to simulate an install. Set in
// TestMain and read-only afterwards.
var amuxReplacementBin string

// harnessShell is the hermetic pane shell wrapper, written once in TestMain
// and read-only afterwards.
var harnessShell string

// gocoverDir is the directory for integration test coverage data.
var gocoverDir string

// gocoverOwned is true when TestMain created gocoverDir (vs. inheriting it).
var gocoverOwned bool

// childGoCacheDir isolates nested go build/go run commands from the user's
// ambient cache while preserving reuse within this test process.
var childGoCacheDir string

const testRunLockPrefix = "test-run-"

type testTempDirCleanupDeps struct {
	tempRoot              string
	socketDir             string
	selfPID               int
	readDir               func(string) ([]os.DirEntry, error)
	removeAll             func(string) error
	hasOtherActiveTestRun func(string, int) bool
}

// buildAmux builds the amux binary at binPath. When GOCOVERDIR is set,
// the binary is built with -cover so it writes coverage data on exit.
// Set AMUX_TEST_RACE=1 to build with -race (enables race detection in
// the server binary itself, not just the test code).
func buildAmux(binPath string) error {
	return buildAmuxWithCommit(binPath, "")
}

func buildAmuxWithCommit(binPath, buildCommit string) error {
	args := []string{"build"}
	if os.Getenv("AMUX_TEST_RACE") == "1" {
		args = append(args, "-race")
	}
	if os.Getenv("GOCOVERDIR") != "" {
		args = append(args, "-cover", "-covermode=atomic")
	}
	if buildCommit != "" {
		args = append(args, "-ldflags", "-X main.BuildCommit="+buildCommit)
	}
	args = append(args, "-o", binPath, "..")
	cmd := exec.Command("go", args...)
	cmd.Env = goBuildEnv(os.Environ(), binPath)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("building amux: %w\n%s", err, out)
	}
	return nil
}

func goBuildEnv(baseEnv []string, binPath string) []string {
	env := append([]string{}, baseEnv...)
	return upsertEnv(env, "GOCACHE", childGoCachePath(filepath.Dir(binPath)))
}

func childGoCachePath(fallbackParent string) string {
	if childGoCacheDir != "" {
		return childGoCacheDir
	}
	return filepath.Join(fallbackParent, ".gocache")
}

// prepareSharedBinaries makes the shared amux binary read-only and writes
// a warmed replacement copy next to it, returning the copy's path.
//
// macOS scans every newly written executable on its first launch (1.5-5s).
// Tests that need a private binary get a hard link to an already-launched
// file instead of a fresh copy, so they skip that scan. Links share the
// file, so the shared binary is read-only (0555): a test that writes into
// its private binary in place, instead of renaming a new file over it,
// fails loudly instead of corrupting every other test's binary.
func prepareSharedBinaries(bin string) (string, error) {
	if err := os.Chmod(bin, 0o555); err != nil {
		return "", fmt.Errorf("making shared amux binary read-only: %w", err)
	}
	replacement := bin + "-replacement"
	data, err := os.ReadFile(bin)
	if err != nil {
		return "", fmt.Errorf("reading shared amux binary: %w", err)
	}
	if err := os.WriteFile(replacement, data, 0o555); err != nil {
		return "", fmt.Errorf("writing replacement amux binary: %w", err)
	}
	// Pay both first-launch scans here, once, before any test starts.
	for _, path := range []string{bin, replacement} {
		if out, err := exec.Command(path, "version").CombinedOutput(); err != nil {
			return "", fmt.Errorf("launching %s: %w\n%s", path, err, out)
		}
	}
	return replacement, nil
}

// privateAmuxBin returns a private path to the shared amux binary, for tests
// that replace the binary to trigger a hot reload. The path is a hard link
// (see prepareSharedBinaries): replace it by renaming a new file over it,
// never by writing into it.
func privateAmuxBin(tb testing.TB) string {
	tb.Helper()

	dstPath := filepath.Join(privateBinDir(tb), "amux")
	if err := os.Link(amuxBin, dstPath); err != nil {
		tb.Fatalf("linking private amux binary: %v", err)
	}
	return dstPath
}

// privateBinDir returns a new directory for hard links to the shared
// binaries. It lives until the end of the run, not the end of the test.
//
// Hard links share one vnode, and macOS's exec-time malware scan opens that
// vnode by whichever of its names the kernel last cached, which may be
// another test's link. If that name was already deleted, syspolicyd cannot
// read the file and SIGKILLs the new process as a malware rejection
// ("Killed: 9" at launch, about 1 in 6000 execs under parallel load). So no
// name of a shared binary may be deleted while the run can still exec it.
func privateBinDir(tb testing.TB) string {
	tb.Helper()

	dir, err := os.MkdirTemp(filepath.Dir(amuxBin), "private-")
	if err != nil {
		tb.Fatalf("creating private binary dir: %v", err)
	}
	return dir
}

// gitLocalEnvVars matches `git rev-parse --local-env-vars` (git 2.5x).
var gitLocalEnvVars = []string{
	"GIT_ALTERNATE_OBJECT_DIRECTORIES",
	"GIT_COMMON_DIR",
	"GIT_CONFIG",
	"GIT_CONFIG_COUNT",
	"GIT_CONFIG_PARAMETERS",
	"GIT_DIR",
	"GIT_GRAFT_FILE",
	"GIT_IMPLICIT_WORK_TREE",
	"GIT_INDEX_FILE",
	"GIT_NO_REPLACE_OBJECTS",
	"GIT_OBJECT_DIRECTORY",
	"GIT_PREFIX",
	"GIT_REPLACE_REF_BASE",
	"GIT_SHALLOW_FILE",
	"GIT_WORK_TREE",
}

func TestMain(m *testing.M) {
	_ = os.Unsetenv("AMUX_SESSION")
	_ = os.Unsetenv(proto.SocketDirEnv)
	_ = os.Unsetenv("TMUX")
	// Tests shell out to `git -C <tempdir>`. When `go test` runs from a git
	// hook, inherited repo-local variables would redirect those commands at
	// the caller's repository. Mirrors `git rev-parse --local-env-vars`.
	for _, name := range gitLocalEnvVars {
		_ = os.Unsetenv(name)
	}

	baseSocketDir := defaultTestSocketDir()
	socketDir := baseSocketDir
	lockPath, err := writeTestRunLock(socketDir, os.Getpid())
	if err != nil {
		fmt.Fprintf(os.Stderr, "creating test-run lock: %v\n", err)
		os.Exit(1)
	}
	removeTestRunLock := func() { _ = os.Remove(lockPath) }

	// Clean up orphaned test sessions from previous runs that may have
	// been killed by a timeout panic (t.Cleanup doesn't run on panic).
	cleanupStaleTestSessions()
	cleanupStaleTestTempDirs()

	runSocketDir, err := os.MkdirTemp(baseSocketDir, "test-run-")
	if err != nil {
		fmt.Fprintf(os.Stderr, "creating run socket dir: %v\n", err)
		removeTestRunLock()
		os.Exit(1)
	}
	if err := os.Setenv(proto.SocketDirEnv, runSocketDir); err != nil {
		fmt.Fprintf(os.Stderr, "setting %s: %v\n", proto.SocketDirEnv, err)
		_ = os.RemoveAll(runSocketDir)
		removeTestRunLock()
		os.Exit(1)
	}
	removeRunSocketDir := func() { _ = os.RemoveAll(runSocketDir) }

	// Use GOCOVERDIR if explicitly set (e.g. by CI). When set, the amux
	// binary is built with -cover and writes coverage data on exit.
	// When not set, build without -cover for faster tests and no metadata races.
	gocoverDir = os.Getenv("GOCOVERDIR")

	// Build amux binary for testing
	tmp, err := os.MkdirTemp("", "amux-test-*")
	if err != nil {
		fmt.Fprintf(os.Stderr, "creating temp dir: %v\n", err)
		removeRunSocketDir()
		removeTestRunLock()
		os.Exit(1)
	}

	amuxBin = tmp + "/amux"
	childGoCacheDir = filepath.Join(tmp, ".gocache")
	if err := buildAmux(amuxBin); err != nil {
		fmt.Fprintf(os.Stderr, "%v\n", err)
		_ = os.RemoveAll(tmp)
		removeRunSocketDir()
		removeTestRunLock()
		os.Exit(1)
	}

	amuxReplacementBin, err = prepareSharedBinaries(amuxBin)
	if err != nil {
		fmt.Fprintf(os.Stderr, "%v\n", err)
		_ = os.RemoveAll(tmp)
		removeRunSocketDir()
		removeTestRunLock()
		os.Exit(1)
	}

	harnessShell, err = writeHarnessShell(tmp)
	if err != nil {
		fmt.Fprintf(os.Stderr, "%v\n", err)
		_ = os.RemoveAll(tmp)
		removeRunSocketDir()
		removeTestRunLock()
		os.Exit(1)
	}
	// Pay the macOS first-launch scan of the new wrapper here, once,
	// instead of inside whichever tests start their panes first.
	_ = exec.Command(harnessShell, "-c", "true").Run()

	code := m.Run()
	cleanupStaleTestSessions()

	// Convert coverage data to text profile
	if gocoverDir != "" {
		entries, _ := os.ReadDir(gocoverDir)
		if len(entries) > 0 {
			if err := exec.Command("go", "tool", "covdata", "textfmt",
				"-i="+gocoverDir, "-o=integration-coverage.txt").Run(); err != nil {
				fmt.Fprintf(os.Stderr, "go tool covdata textfmt: %v\n", err)
			}
		}
		if gocoverOwned {
			os.RemoveAll(gocoverDir)
		}
	}

	_ = os.RemoveAll(tmp)
	cleanupStaleTestSessions()
	removeRunSocketDir()
	_ = os.Unsetenv(proto.SocketDirEnv)
	removeTestRunLock()
	os.Exit(code)
}

func newTestHome(tb testing.TB) string {
	tb.Helper()
	home := filepath.Join(tb.TempDir(), "home")
	for _, dir := range []string{
		home,
		filepath.Join(home, ".local", "state", "amux"),
	} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			tb.Fatalf("creating test home dir %s: %v", dir, err)
		}
	}
	return home
}

func defaultTestSocketDir() string {
	return fmt.Sprintf("/tmp/amux-%d", os.Getuid())
}

func testSocketDir() string {
	if dir := os.Getenv(proto.SocketDirEnv); dir != "" {
		return dir
	}
	return defaultTestSocketDir()
}

func applyTestSocketDirEnv(env []string) []string {
	return upsertEnv(env, proto.SocketDirEnv, testSocketDir())
}

// cleanupStaleTestTempDirs removes amux test build directories and per-run
// socket directories left behind when previous test binaries exited before
// reaching their normal cleanup.
func cleanupStaleTestTempDirs() {
	socketDir := testSocketDir()
	cleanupStaleTestTempDirsWithDeps(testTempDirCleanupDeps{
		tempRoot:              os.TempDir(),
		socketDir:             socketDir,
		selfPID:               os.Getpid(),
		readDir:               os.ReadDir,
		removeAll:             os.RemoveAll,
		hasOtherActiveTestRun: hasOtherActiveTestRun,
	})
}

func cleanupStaleTestTempDirsWithDeps(deps testTempDirCleanupDeps) {
	if deps.hasOtherActiveTestRun(deps.socketDir, deps.selfPID) {
		return
	}

	removeStaleDirs(deps, deps.tempRoot, "amux-test-")
	// Per-run socket dirs. Must run before this run creates its own.
	removeStaleDirs(deps, deps.socketDir, testRunLockPrefix)
}

func removeStaleDirs(deps testTempDirCleanupDeps, root, prefix string) {
	entries, err := deps.readDir(root)
	if err != nil {
		return
	}
	for _, entry := range entries {
		if !entry.IsDir() || !strings.HasPrefix(entry.Name(), prefix) {
			continue
		}
		_ = deps.removeAll(filepath.Join(root, entry.Name()))
	}
}

// cleanupStaleTestSessions removes orphaned amux server processes, sockets,
// and log files left behind by previous test runs that were killed by a
// timeout panic.
//
// A live test-run lock protects concurrent `go test` invocations. When no other
// run owns a lock, any test server without a live test parent is stale even if
// its socket still accepts connections.
func cleanupStaleTestSessions() {
	socketDir := testSocketDir()
	if hasOtherActiveTestRun(socketDir, os.Getpid()) {
		return
	}
	liveOwnedSessions := make(map[string]bool)
	staleSessions := make(map[string]bool)

	// Kill orphaned amux server processes whose parent test process is gone.
	for _, line := range listAmuxServerProcesses("t-") {
		pid, session, ok := parseAmuxServerProcessLine(line, isTestSession)
		if ok {
			if serverHasLiveTestParent(pid) {
				liveOwnedSessions[session] = true
				continue
			}
			staleSessions[session] = true
			killStaleServerProcess(pid)
		}
	}

	// Also kill orphaned benchmark amux servers with the same parent check.
	for _, line := range listAmuxServerProcesses("bench-") {
		pid, session, ok := parseAmuxServerProcessLine(line, isBenchSession)
		if ok {
			if serverHasLiveTestParent(pid) {
				liveOwnedSessions[session] = true
				continue
			}
			staleSessions[session] = true
			killStaleServerProcess(pid)
		}
	}

	// Kill orphaned tmux benchmark sessions
	if _, err := exec.LookPath("tmux"); err == nil {
		out, _ := exec.Command("tmux", "list-sessions", "-F", "#{session_name}").Output()
		for _, name := range strings.Split(strings.TrimSpace(string(out)), "\n") {
			if isBenchSession(name) {
				_ = exec.Command("tmux", "kill-session", "-t", name).Run()
			}
		}
	}

	// Kill orphaned client processes still connected to dead test sockets.
	// These survive after their server is killed because they hold open
	// Unix socket connections. Use a single lsof call for efficiency.
	killOrphanedTestClients(socketDir, staleSessions)

	// Clean up stale sockets, log files, and lock files
	entries, _ := os.ReadDir(socketDir)
	for _, e := range entries {
		name := e.Name()

		// Clean up .start.lock files for test/bench sessions and
		// client startup locks (c<digits>.start.lock)
		if strings.HasSuffix(name, ".start.lock") {
			base := strings.TrimSuffix(name, ".start.lock")
			if liveOwnedSessions[base] {
				continue
			}
			if isTestSession(base) || isBenchSession(base) || isClientLock(base) {
				os.Remove(filepath.Join(socketDir, name))
				continue
			}
		}

		base := strings.TrimSuffix(name, ".log")
		if liveOwnedSessions[base] {
			continue
		}
		if isTestSession(base) || isBenchSession(base) {
			sockPath := filepath.Join(socketDir, base)
			if staleSessions[base] || !isSocketAlive(sockPath) {
				os.Remove(filepath.Join(socketDir, name))
			}
		}
	}
}

func writeTestRunLock(socketDir string, pid int) (string, error) {
	if err := os.MkdirAll(socketDir, 0o700); err != nil {
		return "", err
	}
	path := filepath.Join(socketDir, fmt.Sprintf("%s%d.lock", testRunLockPrefix, pid))
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		return "", err
	}
	return path, nil
}

func hasOtherActiveTestRun(socketDir string, selfPID int) bool {
	entries, err := os.ReadDir(socketDir)
	if err != nil {
		return false
	}
	for _, e := range entries {
		pid, ok := parseTestRunLockPID(e.Name())
		if !ok {
			continue
		}
		path := filepath.Join(socketDir, e.Name())
		if !processExists(pid) {
			_ = os.Remove(path)
			continue
		}
		if pid != selfPID {
			return true
		}
	}
	return false
}

// listAmuxServerProcesses returns "<pid> <command line>" for every running
// `amux _server <sessionPrefix>...` process. It reads `ps` rather than
// `pgrep -af`: on macOS, pgrep's -a means "include ancestors" and the output
// is bare PIDs, which silently disabled the orphan sweep there.
func listAmuxServerProcesses(sessionPrefix string) []string {
	out, _ := exec.Command("ps", "-axww", "-o", "pid=,command=").Output()
	return filterAmuxServerProcessLines(string(out), sessionPrefix)
}

func filterAmuxServerProcessLines(psOutput, sessionPrefix string) []string {
	needle := "amux _server " + sessionPrefix
	var lines []string
	for _, line := range strings.Split(psOutput, "\n") {
		line = strings.TrimSpace(line)
		if strings.Contains(line, needle) {
			lines = append(lines, line)
		}
	}
	return lines
}

func parseAmuxServerProcessLine(line string, matchSession func(string) bool) (pid, session string, ok bool) {
	fields := strings.Fields(line)
	if len(fields) < 3 {
		return "", "", false
	}
	if parsedPID, err := strconv.Atoi(fields[0]); err != nil || parsedPID <= 0 {
		return "", "", false
	}
	// The session is the argument after "_server"; test servers add flags
	// after it.
	i := slices.Index(fields, "_server")
	if i < 0 || i+1 >= len(fields) {
		return "", "", false
	}
	session = fields[i+1]
	if at := strings.Index(session, "@"); at >= 0 {
		session = session[:at]
	}
	if !matchSession(session) {
		return "", "", false
	}
	return fields[0], session, true
}

func parseTestRunLockPID(name string) (int, bool) {
	if !strings.HasPrefix(name, testRunLockPrefix) || !strings.HasSuffix(name, ".lock") {
		return 0, false
	}
	pidStr := strings.TrimSuffix(strings.TrimPrefix(name, testRunLockPrefix), ".lock")
	pid, err := strconv.Atoi(pidStr)
	if err != nil {
		return 0, false
	}
	return pid, true
}

func processExists(pid int) bool {
	if pid <= 0 {
		return false
	}
	err := syscall.Kill(pid, 0)
	return err == nil || err == syscall.EPERM
}

// killOrphanedTestClients kills amux client processes still connected to
// sockets for sessions already proven stale by cleanupStaleTestSessions.
// Live sockets and server processes must be left alone.
func killOrphanedTestClients(socketDir string, staleSessions map[string]bool) {
	if len(staleSessions) == 0 {
		return
	}
	out, err := exec.Command("lsof", "-U", "-c", "amux", "-F", "pn").Output()
	if err != nil {
		return
	}

	// Parse lsof -F output: "p<pid>\n" followed by "n<path>\n" lines
	var currentPid string
	for _, line := range strings.Split(string(out), "\n") {
		if strings.HasPrefix(line, "p") {
			currentPid = line[1:]
		} else if strings.HasPrefix(line, "n") && currentPid != "" {
			sockPath := line[1:]
			if !strings.HasPrefix(sockPath, socketDir+"/") {
				continue
			}
			session := filepath.Base(sockPath)
			// Strip @hostname suffix for remote session sockets (e.g., t-abc12345@mbp)
			if at := strings.Index(session, "@"); at >= 0 {
				session = session[:at]
			}
			if !staleSessions[session] {
				continue
			}
			pid, err := strconv.Atoi(currentPid)
			if err != nil {
				continue
			}
			if serverProcessMatchesSession(pid, session) {
				continue
			}
			_ = procsignal.Process(pid, syscall.SIGTERM, syscall.Kill)
		}
	}
}

func killStaleServerProcess(pidStr string) {
	pid, err := strconv.Atoi(pidStr)
	if err != nil || pid <= 0 {
		return
	}
	if pgid, err := syscall.Getpgid(pid); err == nil && pgid == pid {
		_ = procsignal.Group(pid, syscall.SIGKILL, syscall.Kill)
		return
	}
	killChildrenByPid(pid)
	_ = procsignal.Process(pid, syscall.SIGKILL, syscall.Kill)
}

func serverHasLiveTestParent(pidStr string) bool {
	pid, err := strconv.Atoi(pidStr)
	if err != nil || pid <= 0 {
		return false
	}

	ppidOut, err := exec.Command("ps", "-o", "ppid=", "-p", strconv.Itoa(pid)).Output()
	if err != nil {
		return false
	}
	ppid, err := strconv.Atoi(strings.TrimSpace(string(ppidOut)))
	if err != nil || ppid <= 1 {
		return false
	}

	parentOut, err := exec.Command("ps", "-o", "command=", "-p", strconv.Itoa(ppid)).Output()
	if err != nil {
		return false
	}
	parentCmd := strings.TrimSpace(string(parentOut))
	return strings.Contains(parentCmd, "test.test")
}

// isClientLock returns true if name matches the client startup lock pattern: c<digits>
func isClientLock(name string) bool {
	if len(name) < 2 || name[0] != 'c' {
		return false
	}
	for _, ch := range name[1:] {
		if ch < '0' || ch > '9' {
			return false
		}
	}
	return true
}

// isSocketAlive checks if a Unix socket is accepting connections.
func isSocketAlive(sockPath string) bool {
	conn, err := net.DialTimeout("unix", sockPath, 100*time.Millisecond)
	if err != nil {
		return false
	}
	conn.Close()
	return true
}

func hasHexSuffix(name, prefix string, lengths ...int) bool {
	if !strings.HasPrefix(name, prefix) {
		return false
	}
	suffix := strings.TrimPrefix(name, prefix)
	for _, length := range lengths {
		if len(suffix) == length {
			_, err := hex.DecodeString(suffix)
			return err == nil
		}
	}
	return false
}

// isTestSession returns true if the name matches the test session convention.
func isTestSession(name string) bool {
	return hasHexSuffix(name, "t-", 8, 16)
}

// isBenchSession returns true if the name matches the bench session convention.
func isBenchSession(name string) bool {
	return hasHexSuffix(name, "bench-", 8, 16)
}

// ---------------------------------------------------------------------------
// Shared ANSI / color helpers (used by border, hotreload, and mouse tests)
// ---------------------------------------------------------------------------

// pickContentLine returns a middle content line from ANSI-escaped screen output,
// skipping status lines and empty lines.
func pickContentLine(screen string) string {
	lines := strings.Split(screen, "\n")
	for i := len(lines) / 2; i < len(lines); i++ {
		if strings.Contains(lines[i], "│") && !strings.Contains(lines[i], "amux") {
			return lines[i]
		}
	}
	for _, line := range lines {
		if strings.Contains(line, "│") && !strings.Contains(lines[0], "[pane-") {
			return line
		}
	}
	return ""
}

// extractBorderColors finds each │ in an ANSI-escaped line and returns
// the most recent \033[...m escape sequence before each one.
func extractBorderColors(line string) []string {
	var colors []string
	lastEscape := ""
	i := 0
	for i < len(line) {
		if line[i] == '\033' && i+1 < len(line) && line[i+1] == '[' {
			j := i + 2
			for j < len(line) && line[j] != 'm' {
				j++
			}
			if j < len(line) {
				lastEscape = line[i : j+1]
				i = j + 1
				continue
			}
		}
		if i+2 < len(line) && line[i] == '\xe2' && line[i+1] == '\x94' && line[i+2] == '\x82' {
			colors = append(colors, lastEscape)
			i += 3
			continue
		}
		i++
	}
	return colors
}

// ---------------------------------------------------------------------------
// Layout-aware screen helpers
// ---------------------------------------------------------------------------

// isGlobalBar returns true if the line looks like the global status bar.
// Matches the structural pattern: " amux │ ... panes │ HH:MM "
func isGlobalBar(line string) bool {
	return strings.Contains(line, " amux ") &&
		(strings.Contains(line, "panes │") ||
			strings.Contains(line, "panes ") ||
			strings.Contains(line, "panes "))
}

// hasWindowTab returns true if the global bar contains a tab for the given
// 1-based window index (e.g., "1:window-" or "[2:window-").
func hasWindowTab(bar string, index int) bool {
	prefix := fmt.Sprintf("%d:window-", index)
	return strings.Contains(bar, prefix)
}

// isBorderRune returns true for any box-drawing character used in borders.
func isBorderRune(r rune) bool {
	switch r {
	case '│', '─', '┼', '├', '┤', '┬', '┴', '┌', '┐', '└', '┘':
		return true
	}
	return false
}

// isVerticalBorderRune returns true for box-drawing characters with a vertical component.
func isVerticalBorderRune(r rune) bool {
	switch r {
	case '│', '┼', '├', '┤', '┬', '┴', '┌', '┐', '└', '┘':
		return true
	}
	return false
}

// findVerticalBorderCol finds a consistent vertical border column in lines.
func findVerticalBorderCol(lines []string) int {
	if len(lines) == 0 {
		return -1
	}

	// Find all columns that have a vertical border char on the first content line
	candidates := map[int]bool{}
	for i, r := range []rune(lines[0]) {
		if isVerticalBorderRune(r) {
			candidates[i] = true
		}
	}

	// Keep only columns where a vertical border char appears on most lines (>50%)
	for col := range candidates {
		count := 0
		for _, line := range lines {
			runes := []rune(line)
			if col < len(runes) && isVerticalBorderRune(runes[col]) {
				count++
			}
		}
		if count < len(lines)/2 {
			delete(candidates, col)
		}
	}

	for col := range candidates {
		return col
	}
	return -1
}

// isHorizontalBorderRune returns true for box-drawing characters with a horizontal component.
func isHorizontalBorderRune(r rune) bool {
	switch r {
	case '─', '┼', '├', '┤', '┬', '┴', '┌', '┐', '└', '┘':
		return true
	}
	return false
}

// findHorizontalBorderRow finds a consistent horizontal border row in lines.
func findHorizontalBorderRow(lines []string) int {
	for row, line := range lines {
		count := 0
		for _, r := range line {
			if isHorizontalBorderRune(r) {
				count++
			}
		}
		if count > 0 && count >= len([]rune(line))/2 {
			return row
		}
	}
	return -1
}

// upsertEnv and removeEnv stay as names because server_harness_test.go calls
// them; they wrap the shared testenv helpers.
func upsertEnv(env []string, key, value string) []string {
	return testenv.UpsertEnv(env, key, value)
}

func removeEnv(env []string, key string) []string {
	return testenv.RemoveEnvKey(env, key)
}
