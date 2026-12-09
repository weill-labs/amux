//go:build darwin

package mux

import "golang.org/x/sys/unix"

// processGroupMemberNames returns the process names of every member of the
// process group pgid. ok is false when the group cannot be listed.
func processGroupMemberNames(pgid int) (names []string, ok bool) {
	if pgid <= 0 {
		return nil, false
	}
	procs, err := unix.SysctlKinfoProcSlice("kern.proc.pgrp", pgid)
	if err != nil {
		return nil, false
	}
	names = make([]string, 0, len(procs))
	for i := range procs {
		names = append(names, normalizeProcessName(unix.ByteSliceToString(procs[i].Proc.P_comm[:])))
	}
	return names, true
}
