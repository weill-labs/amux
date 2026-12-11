//go:build linux

package test

import (
	"errors"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// unixSocketPeerPID returns the pid of the process serving the Unix socket at
// path, read from the connection's peer credentials (SO_PEERCRED).
func unixSocketPeerPID(path string) (int, error) {
	return withUnixSocketFD(path, func(fd int) (int, error) {
		cred, err := unix.GetsockoptUcred(fd, unix.SOL_SOCKET, unix.SO_PEERCRED)
		if err != nil {
			return 0, err
		}
		return int(cred.Pid), nil
	})
}

// pidfdExitWatch reports a process's exit through a pidfd, which becomes
// readable when the process exits and pins its identity for signaling.
type pidfdExitWatch struct {
	fd   int
	gone bool
}

func watchProcessExit(pid int) (processExitWatch, error) {
	fd, err := unix.PidfdOpen(pid, 0)
	if errors.Is(err, unix.ESRCH) {
		return &pidfdExitWatch{fd: -1, gone: true}, nil
	}
	if err != nil {
		return nil, err
	}
	return &pidfdExitWatch{fd: fd}, nil
}

func (w *pidfdExitWatch) waitExit(timeout time.Duration) bool {
	if w.gone {
		return true
	}
	deadline := time.Now().Add(timeout)
	for {
		fds := []unix.PollFd{{Fd: int32(w.fd), Events: unix.POLLIN}}
		n, err := unix.Poll(fds, int(max(time.Until(deadline), 0).Milliseconds()))
		if errors.Is(err, unix.EINTR) {
			continue
		}
		if n > 0 {
			w.gone = true
		}
		return w.gone
	}
}

func (w *pidfdExitWatch) signal(sig syscall.Signal) error {
	if w.gone {
		return nil
	}
	err := unix.PidfdSendSignal(w.fd, sig, nil, 0)
	if errors.Is(err, unix.ESRCH) {
		return nil
	}
	return err
}

func (w *pidfdExitWatch) close() {
	if w.fd >= 0 {
		_ = unix.Close(w.fd)
		w.fd = -1
	}
}
