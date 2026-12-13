//go:build darwin

package agentsession

import (
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

// LookupProcess reports the name and start time of pid via sysctl.
func LookupProcess(pid int) (Process, bool) {
	if pid <= 0 {
		return Process{}, false
	}
	info, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
	if err != nil || info == nil || int(info.Proc.P_pid) != pid {
		return Process{}, false
	}
	start := info.Proc.P_starttime
	return Process{
		PID:   pid,
		Name:  strings.TrimSpace(unix.ByteSliceToString(info.Proc.P_comm[:])),
		Start: time.Unix(start.Sec, int64(start.Usec)*int64(time.Microsecond)),
	}, true
}

// LookupArgs reports the argv of pid via the kern.procargs2 sysctl.
func LookupArgs(pid int) ([]string, bool) {
	if pid <= 0 {
		return nil, false
	}
	raw, err := unix.SysctlRaw("kern.procargs2", pid)
	if err != nil {
		return nil, false
	}
	return parseProcArgs2(raw)
}
