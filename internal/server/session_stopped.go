package server

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"syscall"
	"time"

	"github.com/weill-labs/amux/internal/proto"
)

// SessionRunning reports whether a server answers on the session's socket.
func SessionRunning(sessionName string) bool {
	return proto.SocketAlive(SocketPath(sessionName))
}

// sessionStopPoll is how often WaitSessionStopped checks the server.
const sessionStopPoll = 20 * time.Millisecond

// WaitSessionStopped waits until the session's server has finished shutting
// down: its socket no longer answers and its session lock is released, so a
// new server for the session can start at once.
func WaitSessionStopped(sessionName string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for {
		if !SessionRunning(sessionName) && sessionLockFree(sessionName) {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("server for session %q still running after %s", sessionName, timeout)
		}
		time.Sleep(sessionStopPoll)
	}
}

// sessionLockFree reports whether no process holds the session lock. It
// takes the lock and releases it at once; it never creates the lock file.
func sessionLockFree(sessionName string) bool {
	f, err := os.OpenFile(sessionLockPath(sessionName), os.O_RDWR, 0)
	if errors.Is(err, fs.ErrNotExist) {
		return true
	}
	if err != nil {
		return false
	}
	defer f.Close()
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return false
	}
	_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
	return true
}
