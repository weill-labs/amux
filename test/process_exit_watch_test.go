package test

import (
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// processExitWatch waits for a process (not necessarily our child) to exit
// without polling, and signals it only while it is still the same process.
type processExitWatch interface {
	// waitExit blocks until the process exits or timeout passes, and reports
	// whether it has exited.
	waitExit(timeout time.Duration) bool
	// signal sends sig unless the process has already exited.
	signal(sig syscall.Signal) error
	close()
}

// withUnixSocketFD dials the Unix socket at path and runs fn on the raw fd.
func withUnixSocketFD(path string, fn func(fd int) (int, error)) (int, error) {
	conn, err := net.DialTimeout("unix", path, 2*time.Second)
	if err != nil {
		return 0, err
	}
	defer conn.Close()
	raw, err := conn.(*net.UnixConn).SyscallConn()
	if err != nil {
		return 0, err
	}
	var out int
	var fnErr error
	if err := raw.Control(func(fd uintptr) { out, fnErr = fn(int(fd)) }); err != nil {
		return 0, err
	}
	return out, fnErr
}

func TestProcessExitWatchReportsChildExitAfterSignal(t *testing.T) {
	t.Parallel()

	cmd := exec.Command("sleep", "30")
	if err := cmd.Start(); err != nil {
		t.Fatalf("starting sleep: %v", err)
	}
	reaped := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(reaped)
	}()
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		<-reaped
	})

	watch, err := watchProcessExit(cmd.Process.Pid)
	if err != nil {
		t.Fatalf("watchProcessExit: %v", err)
	}
	defer watch.close()

	if watch.waitExit(0) {
		t.Fatal("waitExit(0) = true before the process exited")
	}
	if err := watch.signal(syscall.SIGTERM); err != nil {
		t.Fatalf("signal(SIGTERM): %v", err)
	}
	if !watch.waitExit(10 * time.Second) {
		t.Fatal("waitExit = false after SIGTERM")
	}
	if err := watch.signal(syscall.SIGTERM); err != nil {
		t.Fatalf("signal after exit = %v, want nil", err)
	}
}

func TestProcessExitWatchOnExitedProcessReportsExit(t *testing.T) {
	t.Parallel()

	cmd := exec.Command("true")
	if err := cmd.Run(); err != nil {
		t.Fatalf("running true: %v", err)
	}
	watch, err := watchProcessExit(cmd.Process.Pid)
	if err != nil {
		t.Fatalf("watchProcessExit: %v", err)
	}
	defer watch.close()
	if !watch.waitExit(0) {
		t.Fatal("waitExit(0) = false for a reaped process")
	}
	if err := watch.signal(syscall.SIGTERM); err != nil {
		t.Fatalf("signal on exited process = %v, want nil", err)
	}
}

func TestUnixSocketPeerPIDNamesListeningProcess(t *testing.T) {
	t.Parallel()

	dir, err := os.MkdirTemp(testSocketDir(), "peer-")
	if err != nil {
		t.Fatalf("creating socket dir: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	path := filepath.Join(dir, "s")
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	// Hold accepted connections open, like the amux server does while it waits
	// for the first message: peer credentials need a connected socket.
	accepted := make(chan net.Conn, 4)
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				close(accepted)
				return
			}
			accepted <- conn
		}
	}()
	t.Cleanup(func() {
		_ = ln.Close()
		for conn := range accepted {
			_ = conn.Close()
		}
	})

	if pid, err := unixSocketPeerPID(path); err != nil || pid != os.Getpid() {
		t.Fatalf("unixSocketPeerPID = %d, %v; want %d, nil", pid, err, os.Getpid())
	}
	if _, err := unixSocketPeerPID(filepath.Join(dir, "missing")); err == nil {
		t.Fatal("unixSocketPeerPID(missing socket) succeeded, want error")
	}
}

func TestShutdownAmuxHarnessStopsInnerServer(t *testing.T) {
	t.Parallel()

	h := newAmuxHarness(t)
	pid, err := unixSocketPeerPID(h.innerSocketPath())
	if err != nil {
		t.Fatalf("inner server pid: %v", err)
	}
	watch, err := watchProcessExit(pid)
	if err != nil {
		t.Fatalf("watchProcessExit: %v", err)
	}
	defer watch.close()

	shutdownAmuxHarness(t, h)

	if !watch.waitExit(0) {
		t.Fatalf("inner server %d still running after shutdownAmuxHarness", pid)
	}
}

func TestServerHarnessOwnsUnreapedServerPID(t *testing.T) {
	t.Parallel()

	h := newServerHarnessPersistent(t)
	pid := h.cmd.Process.Pid
	if !h.ownsUnreapedServer(pid) {
		t.Fatalf("ownsUnreapedServer(%d) = false for the live server child", pid)
	}
	if h.ownsUnreapedServer(pid + 1) {
		t.Fatalf("ownsUnreapedServer(%d) = true for a different pid", pid+1)
	}
	if err := h.signalServer(syscall.SIGKILL); err != nil {
		t.Fatalf("SIGKILL server: %v", err)
	}
	<-h.waitDone
	if h.ownsUnreapedServer(pid) {
		t.Fatalf("ownsUnreapedServer(%d) = true after the server was reaped", pid)
	}
}
