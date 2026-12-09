//go:build linux

package mux

import (
	"os"
	"strconv"
	"strings"
)

// processGroupMemberNames returns the process names of every member of the
// process group pgid. ok is false when the group cannot be listed.
func processGroupMemberNames(pgid int) (names []string, ok bool) {
	if pgid <= 0 {
		return nil, false
	}
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil, false
	}
	for _, entry := range entries {
		if _, err := strconv.Atoi(entry.Name()); err != nil {
			continue
		}
		data, err := os.ReadFile("/proc/" + entry.Name() + "/stat")
		if err != nil {
			continue
		}
		name, group, ok := parseProcStatNameAndGroup(string(data))
		if ok && group == pgid {
			names = append(names, normalizeProcessName(name))
		}
	}
	return names, true
}

// parseProcStatNameAndGroup extracts comm and pgrp from a /proc/<pid>/stat
// line: "pid (comm) state ppid pgrp ...". comm may contain spaces and ")".
func parseProcStatNameAndGroup(raw string) (name string, pgid int, ok bool) {
	open := strings.IndexByte(raw, '(')
	closeIdx := strings.LastIndex(raw, ")")
	if open < 0 || closeIdx < open || closeIdx+2 > len(raw) {
		return "", 0, false
	}
	fields := strings.Fields(raw[closeIdx+2:])
	if len(fields) < 3 {
		return "", 0, false
	}
	pgid, err := strconv.Atoi(fields[2])
	if err != nil {
		return "", 0, false
	}
	return raw[open+1 : closeIdx], pgid, true
}
