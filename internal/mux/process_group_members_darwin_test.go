//go:build darwin

package mux

import (
	"os"
	"testing"
)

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
