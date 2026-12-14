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
	return processFromKinfo(info), true
}

// ListProcesses lists every process on the machine via sysctl.
func ListProcesses() ([]Process, bool) {
	infos, err := unix.SysctlKinfoProcSlice("kern.proc.all")
	if err != nil {
		return nil, false
	}
	procs := make([]Process, 0, len(infos))
	for i := range infos {
		if infos[i].Proc.P_pid > 0 {
			procs = append(procs, processFromKinfo(&infos[i]))
		}
	}
	return procs, true
}

func processFromKinfo(info *unix.KinfoProc) Process {
	start := info.Proc.P_starttime
	return Process{
		PID:   int(info.Proc.P_pid),
		Name:  strings.TrimSpace(unix.ByteSliceToString(info.Proc.P_comm[:])),
		Start: time.Unix(start.Sec, int64(start.Usec)*int64(time.Microsecond)),
	}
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
