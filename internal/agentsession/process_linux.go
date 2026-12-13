//go:build linux

package agentsession

import (
	"os"
	"strconv"
	"strings"
)

// LookupProcess reports the name of pid from /proc. The start time is left
// zero, which skips the stale-session-file check.
func LookupProcess(pid int) (Process, bool) {
	if pid <= 0 {
		return Process{}, false
	}
	comm, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/comm")
	if err != nil {
		return Process{}, false
	}
	return Process{PID: pid, Name: strings.TrimSpace(string(comm))}, true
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
