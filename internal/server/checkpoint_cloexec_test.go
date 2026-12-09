package server

import (
	"errors"
	"net"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/weill-labs/amux/internal/auditlog"
	"github.com/weill-labs/amux/internal/checkpoint"
	"github.com/weill-labs/amux/internal/eventloop"
	"github.com/weill-labs/amux/internal/testenv"
)

func fdCloexec(t *testing.T, fd int) bool {
	t.Helper()
	flags, _, errno := syscall.Syscall(syscall.SYS_FCNTL, uintptr(fd), syscall.F_GETFD, 0)
	if errno != 0 {
		t.Fatalf("fcntl(F_GETFD, %d): %v", fd, errno)
	}
	return flags&syscall.FD_CLOEXEC != 0
}

// newCloexecTestFD returns an open close-on-exec FD owned by the test.
func newCloexecTestFD(t *testing.T) int {
	t.Helper()
	f, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatalf("os.Open(%q): %v", os.DevNull, err)
	}
	t.Cleanup(func() { _ = f.Close() })
	return int(f.Fd())
}

func TestClearCheckpointCloexecRestoreSetsFlagsAgain(t *testing.T) {
	t.Parallel()

	listenerFD, lockFD, paneFD := newCloexecTestFD(t), newCloexecTestFD(t), newCloexecTestFD(t)
	cp := &checkpoint.ServerCheckpoint{
		ListenerFd:    listenerFD,
		SessionLockFd: lockFD,
		Panes: []checkpoint.PaneCheckpoint{
			{ID: 1, PtmxFd: paneFD},
			{ID: 2, PtmxFd: -1, IsProxy: true},
		},
	}

	restore, err := clearCheckpointCloexec(cp)
	if err != nil {
		t.Fatalf("clearCheckpointCloexec: %v", err)
	}
	for _, fd := range []int{listenerFD, lockFD, paneFD} {
		if fdCloexec(t, fd) {
			t.Fatalf("fd %d still close-on-exec after clear", fd)
		}
	}

	restore()
	for _, fd := range []int{listenerFD, lockFD, paneFD} {
		if !fdCloexec(t, fd) {
			t.Fatalf("fd %d not close-on-exec after restore", fd)
		}
	}
}

func TestClearCheckpointCloexecRestoresClearedFDsOnError(t *testing.T) {
	t.Parallel()

	listenerFD, paneFD := newCloexecTestFD(t), newCloexecTestFD(t)
	cp := &checkpoint.ServerCheckpoint{
		ListenerFd: listenerFD,
		Panes: []checkpoint.PaneCheckpoint{
			{ID: 1, PtmxFd: paneFD},
			{ID: 2, PtmxFd: 1 << 30},
		},
	}

	restore, err := clearCheckpointCloexec(cp)
	if !errors.Is(err, syscall.EBADF) {
		t.Fatalf("clearCheckpointCloexec error = %v, want EBADF", err)
	}
	restore()
	for _, fd := range []int{listenerFD, paneFD} {
		if !fdCloexec(t, fd) {
			t.Fatalf("fd %d not close-on-exec after failed clear", fd)
		}
	}
}

func TestRestoreCheckpointPaneCloexecSetsFlagOnInheritedPTYs(t *testing.T) {
	t.Parallel()

	paneFD := newCloexecTestFD(t)
	if err := clearCloexec(uintptr(paneFD)); err != nil {
		t.Fatalf("clearCloexec: %v", err)
	}

	restoreCheckpointPaneCloexec([]checkpoint.PaneCheckpoint{
		{ID: 1, PtmxFd: paneFD},
		{ID: 2, PtmxFd: -1, IsProxy: true},
	})

	if !fdCloexec(t, paneFD) {
		t.Fatal("restored pane PTY fd is not close-on-exec")
	}
}

func TestWatchdogRecoveryExecFailureRestoresCloexec(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv(watchdogRecoveryAttemptsEnv, "")
	t.Setenv(watchdogRecoveryFirstEnv, "")

	listener, err := net.Listen("unix", filepath.Join(testenv.ShortTempDir(t), "wd.sock"))
	if err != nil {
		t.Fatalf("net.Listen: %v", err)
	}
	defer listener.Close()
	lnFD, err := listenerFd(listener)
	if err != nil {
		t.Fatalf("listenerFd: %v", err)
	}
	paneFD := newCloexecTestFD(t)

	sess := &Session{
		Name:      "watchdog-cloexec",
		startedAt: time.Now(),
		logger:    auditlog.Discard(),
		watchdogRecoveryCheckpoint: &checkpoint.ServerCheckpoint{
			Version:     checkpoint.ServerCheckpointVersion,
			SessionName: "watchdog-cloexec",
			Panes:       []checkpoint.PaneCheckpoint{{ID: 1, PtmxFd: paneFD}},
		},
	}
	clearedDuringExec := false
	srv := &Server{
		listener:              listener,
		sessions:              map[string]*Session{sess.Name: sess},
		shutdownDone:          make(chan struct{}),
		ResolveReloadExecPath: func() (string, error) { return "/bin/amux-test", nil },
		watchdogRecoveryExec: func(string, []string, []string) error {
			clearedDuringExec = !fdCloexec(t, lnFD) && !fdCloexec(t, paneFD)
			return errors.New("exec failed")
		},
		watchdogRecoverySleep: func(time.Duration) {},
		watchdogGoroutineDump: func() error { return nil },
	}

	srv.recoverFromWatchdogTimeout(sess, eventloop.WatchdogTimeoutInfo{StateName: sess.Name})

	if !clearedDuringExec {
		t.Fatal("inherited FDs were not inheritable at exec time")
	}
	if !fdCloexec(t, lnFD) {
		t.Fatal("listener fd left without close-on-exec after failed recovery exec")
	}
	if !fdCloexec(t, paneFD) {
		t.Fatal("pane PTY fd left without close-on-exec after failed recovery exec")
	}
}
