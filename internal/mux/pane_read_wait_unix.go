//go:build darwin || linux

package mux

import (
	"syscall"

	"golang.org/x/sys/unix"
)

const paneReadPauseSupported = true

// waitPTYReadable polls the PTY master and the wake pipe. It holds the PTY's
// read lock while polling so a concurrent Close cannot recycle the FD number
// under the poll. It reports whether the wake pipe fired.
func waitPTYReadable(ptmx syscall.RawConn, wakeFd int) (wake bool, pollErr error) {
	err := ptmx.Read(func(fd uintptr) bool {
		fds := []unix.PollFd{
			{Fd: int32(fd), Events: unix.POLLIN},
			{Fd: int32(wakeFd), Events: unix.POLLIN},
		}
		for {
			_, pollErr = unix.Poll(fds, -1)
			if pollErr != unix.EINTR {
				break
			}
		}
		wake = fds[1].Revents != 0
		return true
	})
	if err != nil {
		return false, err
	}
	return wake, pollErr
}
