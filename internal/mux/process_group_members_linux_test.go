//go:build linux

package mux

import (
	"os"
	"testing"
)

func TestParseProcStatNameAndGroup(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		raw      string
		wantName string
		wantPgid int
		wantOK   bool
	}{
		{name: "plain", raw: "42 (bash) S 1 42 42 34816", wantName: "bash", wantPgid: 42, wantOK: true},
		{name: "comm with space and paren", raw: "7 (a) b) R 1 9 9 0", wantName: "a) b", wantPgid: 9, wantOK: true},
		{name: "missing comm", raw: "42 bash S 1 42", wantOK: false},
		{name: "too few fields", raw: "42 (bash) S 1", wantOK: false},
		{name: "non-numeric pgrp", raw: "42 (bash) S 1 x 42", wantOK: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			name, pgid, ok := parseProcStatNameAndGroup(tt.raw)
			if ok != tt.wantOK || name != tt.wantName || pgid != tt.wantPgid {
				t.Fatalf("parseProcStatNameAndGroup(%q) = (%q, %d, %v), want (%q, %d, %v)", tt.raw, name, pgid, ok, tt.wantName, tt.wantPgid, tt.wantOK)
			}
		})
	}
}

func TestProcessGroupMemberNamesListsOwnGroup(t *testing.T) {
	t.Parallel()

	names, ok := processGroupMemberNames(processGroupID(os.Getpid()))
	if !ok || len(names) == 0 {
		t.Fatalf("processGroupMemberNames(own group) = (%q, %v), want this test process", names, ok)
	}
	if _, ok := processGroupMemberNames(0); ok {
		t.Fatal("processGroupMemberNames(0) ok = true, want false")
	}
}
