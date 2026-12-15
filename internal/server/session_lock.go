package server

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
)

func sessionLockPath(sessionName string) string {
	return filepath.Join(SocketDir(), sessionName+".lock")
}

func acquireSessionLock(sessionName string) (*os.File, error) {
	if err := os.MkdirAll(SocketDir(), 0700); err != nil {
		return nil, fmt.Errorf("creating socket dir: %w", err)
	}
	lockFile, err := os.OpenFile(sessionLockPath(sessionName), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, fmt.Errorf("opening session lock: %w", err)
	}
	if err := syscall.Flock(int(lockFile.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = lockFile.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.EAGAIN) {
			return nil, sessionLockedError{session: sessionName}
		}
		return nil, fmt.Errorf("locking session: %w", err)
	}
	return lockFile, nil
}

// sessionLockedError reports that another holder has the session lock.
type sessionLockedError struct{ session string }

func (e sessionLockedError) Error() string {
	return fmt.Sprintf("server already running for session %q", e.session)
}

// restoreOrAcquireSessionLock gives a re-exec'd server the session lock:
// the one it inherited at fd, or, when the checkpoint names none, a fresh
// one.
//
// A checkpoint from a build that predates passing the lock across exec
// (v0.5.0) names no fd, yet the process may still hold the lock: a newer
// build that re-exec'd into the older one left the lock's fd open, and
// the older build does not know to close it. A fresh lock then collides
// with the process's own, and the reload would fail with "server already
// running". So on that collision the server adopts the fd it already has
// open on the lock file, if that fd is the one holding the lock.
func restoreOrAcquireSessionLock(sessionName string, fd int) (*os.File, error) {
	if fd <= 0 {
		lock, err := acquireSessionLock(sessionName)
		var locked sessionLockedError
		if err == nil || !errors.As(err, &locked) {
			return lock, err
		}
		if inherited := heldOpenFile(sessionLockPath(sessionName)); inherited != nil {
			return inherited, nil
		}
		return nil, err
	}
	lockFile := os.NewFile(uintptr(fd), "session-lock")
	if lockFile == nil {
		return nil, fmt.Errorf("invalid session lock fd %d", fd)
	}
	syscall.CloseOnExec(fd)
	return lockFile, nil
}

func closeSessionLock(lockFile *os.File) {
	if lockFile != nil {
		_ = lockFile.Close()
	}
}

// maxScannedFd bounds heldOpenFile's scan of this process's descriptors.
const maxScannedFd = 1 << 16

// heldOpenFile returns a descriptor this process already has open on path
// whose open file holds path's flock, or nil. Re-locking through the
// holding open file succeeds; through any other it would block.
func heldOpenFile(path string) *os.File {
	var want syscall.Stat_t
	if err := syscall.Stat(path, &want); err != nil {
		return nil
	}
	limit := maxScannedFd
	var rlim syscall.Rlimit
	if err := syscall.Getrlimit(syscall.RLIMIT_NOFILE, &rlim); err == nil && rlim.Cur < uint64(limit) {
		limit = int(rlim.Cur)
	}
	for fd := 3; fd < limit; fd++ {
		var st syscall.Stat_t
		if err := syscall.Fstat(fd, &st); err != nil || st.Dev != want.Dev || st.Ino != want.Ino {
			continue
		}
		if err := syscall.Flock(fd, syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
			continue
		}
		syscall.CloseOnExec(fd)
		return os.NewFile(uintptr(fd), "session-lock")
	}
	return nil
}
