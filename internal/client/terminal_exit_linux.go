package client

import "golang.org/x/sys/unix"

func discardTTYOutput(fd int) error {
	return unix.IoctlSetInt(fd, unix.TCFLSH, unix.TCOFLUSH)
}
