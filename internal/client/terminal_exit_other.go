//go:build !linux

package client

import "golang.org/x/sys/unix"

func discardTTYOutput(fd int) error {
	return unix.IoctlSetPointerInt(fd, unix.TIOCFLUSH, unix.TCOFLUSH)
}
