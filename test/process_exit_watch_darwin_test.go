//go:build darwin

package test

import (
	"errors"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"github.com/weill-labs/amux/internal/procsignal"
)

// unixSocketPeerPID returns the pid of the process serving the Unix socket at
// path, read from the connection's peer credentials (LOCAL_PEERPID).
func unixSocketPeerPID(path string) (int, error) {
	return withUnixSocketFD(path, func(fd int) (int, error) {
		return unix.GetsockoptInt(fd, unix.SOL_LOCAL, unix.LOCAL_PEERPID)
	})
}

// kqueueExitWatch reports a process's exit through EVFILT_PROC/NOTE_EXIT, so
// waiting costs no polling and works for processes that are not our children.
type kqueueExitWatch struct {
	pid  int
	kq   int
	gone bool
}

func watchProcessExit(pid int) (processExitWatch, error) {
	kq, err := unix.Kqueue()
	if err != nil {
		return nil, err
	}
	var ev unix.Kevent_t
	unix.SetKevent(&ev, pid, unix.EVFILT_PROC, unix.EV_ADD|unix.EV_ONESHOT)
	ev.Fflags = unix.NOTE_EXIT
	if _, err := unix.Kevent(kq, []unix.Kevent_t{ev}, nil, nil); err != nil {
		_ = unix.Close(kq)
		if errors.Is(err, unix.ESRCH) {
			return &kqueueExitWatch{pid: pid, kq: -1, gone: true}, nil
		}
		return nil, err
	}
	return &kqueueExitWatch{pid: pid, kq: kq}, nil
}

func (w *kqueueExitWatch) waitExit(timeout time.Duration) bool {
	if w.gone {
		return true
	}
	deadline := time.Now().Add(timeout)
	events := make([]unix.Kevent_t, 1)
	for {
		ts := unix.NsecToTimespec(max(time.Until(deadline), 0).Nanoseconds())
		n, err := unix.Kevent(w.kq, nil, events, &ts)
		if errors.Is(err, unix.EINTR) {
			continue
		}
		if n > 0 {
			w.gone = true
		}
		return w.gone
	}
}

func (w *kqueueExitWatch) signal(sig syscall.Signal) error {
	// Check for a pending exit first so a recycled pid is never signaled.
	if w.waitExit(0) {
		return nil
	}
	return procsignal.Process(w.pid, sig, syscall.Kill)
}

func (w *kqueueExitWatch) close() {
	if w.kq >= 0 {
		_ = unix.Close(w.kq)
		w.kq = -1
	}
}
