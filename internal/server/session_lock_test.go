package server

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/weill-labs/amux/internal/proto"
	"github.com/weill-labs/amux/internal/testenv"
)

const (
	sessionLockHelperModeEnv    = "AMUX_SESSION_LOCK_HELPER_MODE"
	sessionLockHelperSessionEnv = "AMUX_SESSION_LOCK_HELPER_SESSION"
	sessionLockHelperTimeoutEnv = "AMUX_SESSION_LOCK_HELPER_TIMEOUT"
)

func TestSessionLockSubprocessHelper(t *testing.T) {
	mode := os.Getenv(sessionLockHelperModeEnv)
	if mode == "" {
		return
	}

	session := os.Getenv(sessionLockHelperSessionEnv)
	srv, err := NewServer(session)
	if err != nil {
		fmt.Fprint(os.Stderr, err.Error())
		os.Exit(2)
	}

	switch mode {
	case "hold":
		timeout, err := sessionLockHelperTimeout()
		if err != nil {
			srv.Shutdown()
			fmt.Fprint(os.Stderr, err.Error())
			os.Exit(2)
		}
		fmt.Fprintln(os.Stdout, "ready")
		<-time.After(timeout)
		srv.Shutdown()
	default:
		srv.Shutdown()
		fmt.Fprintf(os.Stderr, "unknown helper mode %q", mode)
		os.Exit(2)
	}
}

func sessionLockHelperTimeout() (time.Duration, error) {
	raw := os.Getenv(sessionLockHelperTimeoutEnv)
	if raw == "" {
		return 30 * time.Second, nil
	}
	timeout, err := time.ParseDuration(raw)
	if err != nil || timeout <= 0 {
		return 0, fmt.Errorf("invalid %s %q", sessionLockHelperTimeoutEnv, raw)
	}
	return timeout, nil
}

func TestSessionLockSubprocessHelperHoldModeExitsWithinTimeout(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	session := "s"
	cmd := testenv.NewCommandContext(ctx, os.Args[0], "-test.run=^TestSessionLockSubprocessHelper$")
	cmd.Env = append(testenv.HermeticAmuxEnv(),
		sessionLockHelperModeEnv+"=hold",
		sessionLockHelperSessionEnv+"="+session,
		sessionLockHelperTimeoutEnv+"=100ms",
		proto.SocketDirEnv+"="+testenv.ShortTempDir(t),
	)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	err := cmd.Run()
	if ctx.Err() == context.DeadlineExceeded {
		t.Fatalf("helper did not exit within bounded time\nstdout:\n%s\nstderr:\n%s", stdout.String(), stderr.String())
	}
	if err != nil {
		t.Fatalf("helper exited with error: %v\nstdout:\n%s\nstderr:\n%s", err, stdout.String(), stderr.String())
	}
	if !strings.Contains(stdout.String(), "ready") {
		t.Fatalf("helper stdout = %q, want ready line", stdout.String())
	}
}

func TestNewServerWithScrollbackRejectsDuplicateSessionLockWithoutTouchingLockFile(t *testing.T) {
	t.Parallel()

	session := fmt.Sprintf("session-lock-duplicate-%d", time.Now().UnixNano())
	srv, err := NewServer(session)
	if err != nil {
		t.Fatalf("first NewServer() error = %v", err)
	}
	t.Cleanup(srv.Shutdown)

	lockPath := filepath.Join(SocketDir(), session+".lock")
	if _, err := os.Stat(lockPath); err != nil {
		t.Fatalf("expected lock file at %s, err=%v", lockPath, err)
	}

	marker := []byte("keep-this-marker")
	if err := os.WriteFile(lockPath, marker, 0600); err != nil {
		t.Fatalf("WriteFile(%q): %v", lockPath, err)
	}

	_, err = NewServer(session)
	if err == nil {
		t.Fatal("second NewServer() error = nil, want already running")
	}
	wantErr := fmt.Sprintf("server already running for session %q", session)
	if err.Error() != wantErr {
		t.Fatalf("second NewServer() error = %q, want %q", err.Error(), wantErr)
	}

	got, err := os.ReadFile(lockPath)
	if err != nil {
		t.Fatalf("ReadFile(%q): %v", lockPath, err)
	}
	if !bytes.Equal(got, marker) {
		t.Fatalf("lock file contents changed = %q, want %q", got, marker)
	}
}

func TestNewServerWithScrollbackRecoversAfterCrashReleasesLock(t *testing.T) {
	// Not parallel: this test sets AMUX_SOCKET_DIR so the parent server and
	// helper subprocess share the same isolated socket directory.
	t.Setenv(proto.SocketDirEnv, testenv.ShortTempDir(t))
	session := fmt.Sprintf("session-lock-crash-%d", time.Now().UnixNano())
	cmd, stderr := startSessionLockHelper(t, "hold", session)

	if err := cmd.Process.Signal(syscall.SIGKILL); err != nil {
		t.Fatalf("killing helper: %v", err)
	}
	err := cmd.Wait()
	if err == nil {
		t.Fatal("helper exited cleanly, want SIGKILL")
	}
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) {
		t.Fatalf("helper wait error = %v, want *exec.ExitError", err)
	}

	srv, err := NewServer(session)
	if err != nil {
		t.Fatalf("NewServer() after SIGKILL error = %v\nhelper stderr:\n%s", err, stderr.String())
	}
	srv.Shutdown()
}

func TestNewServerWithScrollbackConcurrentStartsYieldSingleWinner(t *testing.T) {
	t.Parallel()

	session := fmt.Sprintf("session-lock-race-%d", time.Now().UnixNano())
	const attempts = 8

	type result struct {
		srv *Server
		err error
	}

	start := make(chan struct{})
	results := make(chan result, attempts)
	for range attempts {
		go func() {
			<-start
			srv, err := NewServer(session)
			results <- result{srv: srv, err: err}
		}()
	}
	close(start)

	var winners []*Server
	for range attempts {
		res := <-results
		if res.err == nil {
			winners = append(winners, res.srv)
			continue
		}
		wantErr := fmt.Sprintf("server already running for session %q", session)
		if res.err.Error() != wantErr {
			t.Fatalf("concurrent NewServer() error = %q, want %q", res.err.Error(), wantErr)
		}
	}
	for _, srv := range winners {
		if srv != nil {
			t.Cleanup(srv.Shutdown)
		}
	}
	if got := len(winners); got != 1 {
		t.Fatalf("successful starts = %d, want 1", got)
	}
}

func startSessionLockHelper(t *testing.T, mode, session string) (*exec.Cmd, *bytes.Buffer) {
	t.Helper()

	ctx, cancel := context.WithTimeout(context.Background(), 35*time.Second)
	cmd := testenv.NewCommandContext(ctx, os.Args[0], "-test.run=^TestSessionLockSubprocessHelper$")
	cmd.Env = append(testenv.HermeticAmuxEnv(),
		sessionLockHelperModeEnv+"="+mode,
		sessionLockHelperSessionEnv+"="+session,
		sessionLockHelperTimeoutEnv+"=30s",
		proto.SocketDirEnv+"="+SocketDir(),
	)
	t.Cleanup(func() {
		cancel()
		if cmd.Process != nil && cmd.ProcessState == nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	})
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatalf("StdoutPipe(): %v", err)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		t.Fatalf("starting helper: %v", err)
	}

	reader := bufio.NewReader(stdout)
	ready := make(chan error, 1)
	go func() {
		line, err := reader.ReadString('\n')
		if err != nil {
			ready <- err
			return
		}
		if strings.TrimSpace(line) != "ready" {
			ready <- fmt.Errorf("ready line = %q, want %q", strings.TrimSpace(line), "ready")
			return
		}
		ready <- nil
	}()

	select {
	case err := <-ready:
		if err != nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
			t.Fatalf("waiting for helper readiness: %v\nstderr:\n%s", err, stderr.String())
		}
	case <-time.After(5 * time.Second):
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		t.Fatalf("timed out waiting for helper readiness\nstderr:\n%s", stderr.String())
	}

	return cmd, &stderr
}

// holdSessionLockRaw opens the session's lock file and locks it through a
// raw descriptor, the way a lock fd inherited across exec sits in the
// process: open, holding the lock, owned by no *os.File.
func holdSessionLockRaw(t *testing.T, session string, lock bool) int {
	t.Helper()
	if err := os.MkdirAll(SocketDir(), 0o700); err != nil {
		t.Fatal(err)
	}
	fd, err := syscall.Open(sessionLockPath(session), syscall.O_CREAT|syscall.O_RDWR|syscall.O_CLOEXEC, 0o600)
	if err != nil {
		t.Fatalf("open lock: %v", err)
	}
	if lock {
		if err := syscall.Flock(fd, syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
			_ = syscall.Close(fd)
			t.Fatalf("flock: %v", err)
		}
	}
	return fd
}

func TestRestoreOrAcquireSessionLockAdoptsTheLockThisProcessHolds(t *testing.T) {
	t.Parallel()

	// A v0.6.0 server re-exec'd into v0.5.0, which left the lock fd open;
	// v0.5.0 then re-exec'd into v0.6.0 with a checkpoint naming no fd.
	session := fmt.Sprintf("session-lock-inherited-%d", time.Now().UnixNano())
	held := holdSessionLockRaw(t, session, true)

	got, err := restoreOrAcquireSessionLock(session, 0)
	if err != nil {
		_ = syscall.Close(held)
		t.Fatalf("restoreOrAcquireSessionLock() error = %v, want the held lock adopted", err)
	}
	t.Cleanup(func() { _ = got.Close() })
	if int(got.Fd()) != held {
		t.Fatalf("adopted fd %d, want the held fd %d", got.Fd(), held)
	}

	// The adopted lock still excludes a second server.
	if _, err := acquireSessionLock(session); err == nil || err.Error() != fmt.Sprintf("server already running for session %q", session) {
		t.Fatalf("acquireSessionLock() after adoption error = %v, want already running", err)
	}
}

func TestRestoreOrAcquireSessionLockTakesAFreeLock(t *testing.T) {
	t.Parallel()

	session := fmt.Sprintf("session-lock-free-%d", time.Now().UnixNano())
	got, err := restoreOrAcquireSessionLock(session, 0)
	if err != nil {
		t.Fatalf("restoreOrAcquireSessionLock() error = %v", err)
	}
	t.Cleanup(func() { _ = got.Close() })
}

func TestRestoreOrAcquireSessionLockRefusesAnotherServersLock(t *testing.T) {
	// Not parallel: this test sets AMUX_SOCKET_DIR so the helper
	// subprocess and this process share the same isolated socket directory.
	t.Setenv(proto.SocketDirEnv, testenv.ShortTempDir(t))
	session := fmt.Sprintf("session-lock-foreign-%d", time.Now().UnixNano())
	startSessionLockHelper(t, "hold", session)
	// This process has the lock file open too, but does not hold the lock.
	open := holdSessionLockRaw(t, session, false)
	t.Cleanup(func() { _ = syscall.Close(open) })

	_, err := restoreOrAcquireSessionLock(session, 0)
	want := fmt.Sprintf("server already running for session %q", session)
	if err == nil || err.Error() != want {
		t.Fatalf("restoreOrAcquireSessionLock() error = %v, want %q", err, want)
	}
}

func TestHeldOpenFileWithoutTheFile(t *testing.T) {
	t.Parallel()

	if got := heldOpenFile(filepath.Join(t.TempDir(), "missing.lock")); got != nil {
		t.Fatalf("heldOpenFile(missing) = %v, want nil", got)
	}
}
