//go:build darwin || linux

package server

import (
	"context"
	"errors"
	"net"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/creack/pty"
	"github.com/weill-labs/amux/internal/mux"
	"github.com/weill-labs/amux/internal/proto"
	"github.com/weill-labs/amux/internal/testenv"
	"golang.org/x/sys/unix"
)

// writtenCrashCheckpointCoordinator reports a durable crash checkpoint without
// touching disk, so Reload proceeds to exec.
type writtenCrashCheckpointCoordinator struct{}

func (writtenCrashCheckpointCoordinator) Trigger()                  {}
func (writtenCrashCheckpointCoordinator) Stop()                     {}
func (writtenCrashCheckpointCoordinator) Write()                    {}
func (writtenCrashCheckpointCoordinator) WriteNow() (string, error) { return "crash.json", nil }

// startPTYBackedTestPane restores a local pane around a fresh PTY whose slave
// end the test keeps, so the test can produce pane output at a chosen moment.
func startPTYBackedTestPane(t *testing.T, sess *Session) (*mux.Pane, func(string)) {
	t.Helper()

	ptmx, tty, err := pty.Open()
	if err != nil {
		t.Fatalf("pty.Open: %v", err)
	}
	t.Cleanup(func() { _ = tty.Close() })
	masterFd, err := syscall.Dup(int(ptmx.Fd()))
	_ = ptmx.Close()
	if err != nil {
		t.Fatalf("dup PTY master: %v", err)
	}

	child := exec.Command("sleep", "30")
	if err := child.Start(); err != nil {
		_ = syscall.Close(masterFd)
		t.Fatalf("start child: %v", err)
	}

	pane, err := mux.RestorePaneWithScrollback(1, mux.PaneMeta{Name: "pane-1", Host: mux.DefaultHost, Color: "f5e0dc"},
		masterFd, child.Process.Pid, 80, 23, proto.ScrollbackLinesLimit(mux.DefaultScrollbackLines),
		sess.paneOutputCallback(), sess.paneExitCallback())
	if err != nil {
		_ = child.Process.Kill()
		_ = syscall.Close(masterFd)
		t.Fatalf("RestorePaneWithScrollback: %v", err)
	}
	pane.Start()
	t.Cleanup(func() {
		pane.SuppressCallbacks()
		_ = pane.Close()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := pane.WaitClosed(ctx); err != nil {
			t.Errorf("pane close: %v", err)
		}
	})

	write := func(s string) {
		t.Helper()
		if _, err := tty.WriteString(s); err != nil {
			t.Fatalf("write pane output: %v", err)
		}
	}
	return pane, write
}

// paneShows reports whether text appears on the pane's screen within the
// window. A false result is an absence check over the whole window.
func paneShows(pane *mux.Pane, text string, within time.Duration) bool {
	deadline := time.NewTimer(within)
	defer deadline.Stop()
	tick := time.NewTicker(5 * time.Millisecond)
	defer tick.Stop()
	for {
		if strings.Contains(pane.Render(), text) {
			return true
		}
		select {
		case <-deadline.C:
			return strings.Contains(pane.Render(), text)
		case <-tick.C:
		}
	}
}

func ptyHasUnreadOutput(t *testing.T, fd int, within time.Duration) bool {
	t.Helper()
	fds := []unix.PollFd{{Fd: int32(fd), Events: unix.POLLIN}}
	n, err := unix.Poll(fds, int(within/time.Millisecond))
	if err != nil {
		t.Fatalf("poll PTY master: %v", err)
	}
	return n > 0 && fds[0].Revents&unix.POLLIN != 0
}

func TestPausePaneReadsSkipsPaneThatCannotPause(t *testing.T) {
	t.Parallel()

	sess := newSession("reload-pause-skip")
	stopCrashCheckpointLoop(t, sess)
	defer stopSessionBackgroundLoops(t, sess)

	pane, writeOutput := startPTYBackedTestPane(t, sess)
	proxy := newTestPane(sess, 2, "pane-2")
	mustSessionMutation(t, sess, func(sess *Session) {
		seedSessionPanesForTest(sess, pane, proxy)
	})

	// A pane already paused by someone else cannot be paused again; reload
	// logs it and carries on rather than failing.
	resumeOther, err := pane.PauseReads(context.Background())
	if err != nil {
		t.Fatalf("PauseReads() error = %v", err)
	}
	resume := sess.pausePaneReads()
	resume()

	writeOutput("still-paused")
	if paneShows(pane, "still-paused", 100*time.Millisecond) {
		t.Fatal("pausePaneReads resumed a pause it did not own")
	}
	resumeOther()
	if !paneShows(pane, "still-paused", 5*time.Second) {
		t.Fatal("pane reads did not resume")
	}
}

// Output a pane prints after the reload snapshot must stay in the kernel PTY
// buffer for the exec'd server, not be consumed into the old process's
// emulator where the exec discards it.
func TestServerReloadLeavesPostSnapshotOutputInPTY(t *testing.T) {
	t.Parallel()

	listener, err := net.Listen("unix", filepath.Join(testenv.ShortTempDir(t), "r.sock"))
	if err != nil {
		t.Fatalf("net.Listen: %v", err)
	}
	defer listener.Close()

	sess := newSession("reload-pause-reads")
	stopCrashCheckpointLoop(t, sess)
	defer stopSessionBackgroundLoops(t, sess)

	pane, writeOutput := startPTYBackedTestPane(t, sess)
	mustSessionMutation(t, sess, func(sess *Session) {
		sess.ownPane(pane)
		window := newTestWindowWithPanes(t, sess, 1, "window-1", pane)
		seedSessionPanesForTest(sess, pane)
		sess.Windows = []*mux.Window{window}
		sess.ActiveWindowID = window.ID
		sess.windowCounter.Store(1)
		sess.refreshInputTarget()
		sess.checkpointCoordinator = writtenCrashCheckpointCoordinator{}
	})

	writeOutput("before-reload ")
	if !paneShows(pane, "before-reload", 5*time.Second) {
		t.Fatalf("pane never showed output written before reload; unread=%v render=%q", ptyHasUnreadOutput(t, pane.PtmxFd(), 0), pane.Render())
	}

	const marker = "printed-during-reload"
	var consumedBeforeExec, leftInPTY bool
	srv := &Server{
		listener:     listener,
		sessions:     map[string]*Session{sess.Name: sess},
		shutdownDone: make(chan struct{}),
		reloadExec: func(string, []string, []string) error {
			writeOutput(marker)
			leftInPTY = ptyHasUnreadOutput(t, pane.PtmxFd(), 2*time.Second)
			consumedBeforeExec = paneShows(pane, marker, 300*time.Millisecond)
			return errors.New("injected exec failure")
		},
	}
	sess.exitServer = srv

	if err := srv.Reload("/injected/amux"); err == nil || !strings.Contains(err.Error(), "injected exec failure") {
		t.Fatalf("Reload() error = %v, want injected exec failure", err)
	}
	if consumedBeforeExec {
		t.Fatal("old server consumed pane output printed before exec; the exec'd server would never see it")
	}
	if !leftInPTY {
		t.Fatal("pane output printed before exec was not left unread in the PTY")
	}
	if !paneShows(pane, marker, 5*time.Second) {
		t.Fatal("pane reads did not resume after the failed exec")
	}
}
