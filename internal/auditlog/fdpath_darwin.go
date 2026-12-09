package auditlog

import (
	"bytes"
	"unsafe"

	"golang.org/x/sys/unix"
)

// maxProbedFD bounds the descriptor scan when RLIMIT_NOFILE is very large or
// unlimited. Inherited log fds sit at low numbers.
const maxProbedFD = 1 << 16

// openFDs lists the descriptors open in this process. macOS has no /proc and
// its /dev/fd only lists 0-2 when read as a directory, so probe each
// descriptor up to the soft RLIMIT_NOFILE with F_GETFD.
func openFDs() []int {
	limit := maxProbedFD
	rlim := unix.Rlimit{}
	if err := unix.Getrlimit(unix.RLIMIT_NOFILE, &rlim); err == nil && rlim.Cur < uint64(limit) {
		limit = int(rlim.Cur)
	}
	fds := make([]int, 0, 16)
	for fd := 0; fd < limit; fd++ {
		if _, err := unix.FcntlInt(uintptr(fd), unix.F_GETFD, 0); err == nil {
			fds = append(fds, fd)
		}
	}
	return fds
}

// fdPath returns the path of the file open on fd, via F_GETPATH.
func fdPath(fd int) (string, error) {
	buf := make([]byte, unix.PathMax)
	// x/sys/unix has no libSystem wrapper for F_GETPATH, which fills a buffer.
	//nolint:staticcheck // SA1019: direct fcntl is the only way to pass the buffer.
	_, _, errno := unix.Syscall(unix.SYS_FCNTL, uintptr(fd), unix.F_GETPATH, uintptr(unsafe.Pointer(&buf[0])))
	if errno != 0 {
		return "", errno
	}
	n := bytes.IndexByte(buf, 0)
	if n < 0 {
		n = len(buf)
	}
	return string(buf[:n]), nil
}
