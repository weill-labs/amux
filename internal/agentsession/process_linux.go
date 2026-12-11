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
