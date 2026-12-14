//go:build linux

package agentsession

import (
	"os"
	"strconv"
	"strings"
)

// LookupProcess reports the name and start time of pid from /proc. The
// start time is left zero when it cannot be read.
func LookupProcess(pid int) (Process, bool) {
	if pid <= 0 {
		return Process{}, false
	}
	dir := "/proc/" + strconv.Itoa(pid)
	comm, err := os.ReadFile(dir + "/comm")
	if err != nil {
		return Process{}, false
	}
	proc := Process{PID: pid, Name: strings.TrimSpace(string(comm))}
	stat, statErr := os.ReadFile(dir + "/stat")
	procStat, procStatErr := os.ReadFile("/proc/stat")
	if statErr == nil && procStatErr == nil {
		if start, ok := parseProcStatStart(string(stat), string(procStat)); ok {
			proc.Start = start
		}
	}
	return proc, true
}

// LookupArgs reports the argv of pid from /proc/<pid>/cmdline.
func LookupArgs(pid int) ([]string, bool) {
	if pid <= 0 {
		return nil, false
	}
	data, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/cmdline")
	if err != nil || len(data) == 0 {
		return nil, false
	}
	return strings.Split(strings.TrimSuffix(string(data), "\x00"), "\x00"), true
}

// ListProcesses lists every process on the machine from /proc, with names
// only.
func ListProcesses() ([]Process, bool) {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil, false
	}
	var procs []Process
	for _, entry := range entries {
		pid, err := strconv.Atoi(entry.Name())
		if err != nil || pid <= 0 {
			continue
		}
		comm, err := os.ReadFile("/proc/" + entry.Name() + "/comm")
		if err != nil {
			continue // exited since the listing
		}
		procs = append(procs, Process{PID: pid, Name: strings.TrimSpace(string(comm))})
	}
	return procs, true
}
