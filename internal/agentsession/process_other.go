//go:build !darwin && !linux

package agentsession

// LookupProcess is unsupported on this platform.
func LookupProcess(int) (Process, bool) {
	return Process{}, false
}

// LookupArgs is unsupported on this platform.
func LookupArgs(int) ([]string, bool) {
	return nil, false
}

// ListProcesses is unsupported on this platform.
func ListProcesses() ([]Process, bool) {
	return nil, false
}
