//go:build darwin

package mux

import (
	"bytes"
	"context"
	"errors"
	"os/exec"
	"strconv"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
)

// proc_info(2) constants and struct sizes from <sys/proc_info.h>. lsof and
// libproc's proc_pidinfo(3) are built on the same syscall.
const (
	procInfoCallPidInfo  = 2 // PROC_INFO_CALL_PIDINFO
	procPidVnodePathInfo = 9 // PROC_PIDVNODEPATHINFO
	// struct vnode_info: vinfo_stat (136) + vi_type + vi_pad + fsid_t.
	vnodeInfoSize = 152
	maxPathLen    = 1024 // MAXPATHLEN
	// struct proc_vnodepathinfo holds two vnode_info_path structs (cwd, root),
	// each a vnode_info followed by a MAXPATHLEN path.
	procVnodePathInfoSize = 2 * (vnodeInfoSize + maxPathLen)
)

// PaneCwd returns the current working directory of a process by PID. On
// macOS it asks the kernel directly through proc_info(2), which takes about a
// microsecond, where forking lsof took 70ms or more. Returns "" on error (cwd
// is best-effort: the process may have exited or belong to another user).
func PaneCwd(pid int) string {
	if pid <= 0 {
		return ""
	}
	return paneCwdVia(pid, procInfoCwd, func(pid int) string { return lsofCwd(pid, processTimeout) })
}

// paneCwdVia asks primary first. When the process is gone or not ours, lsof
// would fail the same way, so the answer is "". Any other failure means the
// kernel call itself misbehaved (say, a future macOS changed its ABI), so
// fall back to the slow lsof path rather than silently losing the cwd.
func paneCwdVia(pid int, primary func(int) (string, error), fallback func(int) string) string {
	cwd, err := primary(pid)
	switch {
	case err == nil:
		return cwd
	case errors.Is(err, unix.ESRCH), errors.Is(err, unix.EPERM):
		return ""
	default:
		return fallback(pid)
	}
}

var errShortProcInfo = errors.New("proc_info returned a short proc_vnodepathinfo")

func procInfoCwd(pid int) (string, error) {
	var buf [procVnodePathInfoSize]byte
	// x/sys has no libSystem wrapper for proc_pidinfo, and syscall 336 has kept
	// this ABI since macOS 10.5 because libproc, ps and lsof depend on it.
	n, _, errno := unix.Syscall6(unix.SYS_PROC_INFO, procInfoCallPidInfo, uintptr(pid), //nolint:staticcheck // see above
		procPidVnodePathInfo, 0, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	if errno != 0 {
		return "", errno
	}
	if n != uintptr(len(buf)) {
		return "", errShortProcInfo
	}
	return cwdFromVnodePathInfo(buf[:]), nil
}

// lsofCwd is the slow fallback: lsof -a -p PID -d cwd -Fn prints
// p<PID>, fcwd, then n/path/to/cwd.
func lsofCwd(pid int, timeout time.Duration) string {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, "lsof", "-a", "-p", strconv.Itoa(pid), "-d", "cwd", "-Fn").Output()
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(out), "\n") {
		if strings.HasPrefix(line, "n/") {
			return line[1:]
		}
	}
	return ""
}

// cwdFromVnodePathInfo extracts the NUL-terminated cwd path (pvi_cdir.vip_path)
// from a struct proc_vnodepathinfo.
func cwdFromVnodePathInfo(info []byte) string {
	if len(info) < vnodeInfoSize+maxPathLen {
		return ""
	}
	path := info[vnodeInfoSize : vnodeInfoSize+maxPathLen]
	if i := bytes.IndexByte(path, 0); i >= 0 {
		path = path[:i]
	}
	return string(path)
}
