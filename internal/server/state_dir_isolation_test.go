package server

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/weill-labs/amux/internal/checkpoint"
)

// Servers created in this package write crash checkpoints. TestMain must
// point them away from the user's real state dir, where a test run otherwise
// leaves a file per NewServer call (test-kill-orphan, test-list-dormant, ...).
func TestCrashCheckpointsStayOutOfUserStateDir(t *testing.T) {
	t.Parallel()

	got := filepath.Clean(checkpoint.CrashCheckpointDir())
	user := filepath.Clean(userCrashCheckpointDir)
	if user == "" || user == "." {
		t.Fatal("TestMain did not record the user's crash checkpoint dir")
	}
	if got == user || strings.HasPrefix(got, user+string(filepath.Separator)) {
		t.Fatalf("crash checkpoints go to %s, the user's real state dir", got)
	}
}
