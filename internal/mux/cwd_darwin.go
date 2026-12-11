//go:build darwin

package mux

import (
	"bytes"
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
	var buf [procVnodePathInfoSize]byte
	// x/sys has no libSystem wrapper for proc_pidinfo, and syscall 336 has kept
	// this ABI since macOS 10.5 because libproc, ps and lsof depend on it.
	n, _, errno := unix.Syscall6(unix.SYS_PROC_INFO, procInfoCallPidInfo, uintptr(pid), //nolint:staticcheck // see above
		procPidVnodePathInfo, 0, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	if errno != 0 || n != uintptr(len(buf)) {
		return ""
	}
	return cwdFromVnodePathInfo(buf[:])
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
