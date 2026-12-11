//go:build !darwin && !linux

package agentsession

// LookupProcess is unsupported on this platform.
func LookupProcess(int) (Process, bool) {
	return Process{}, false
}
