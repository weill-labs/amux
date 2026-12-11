package checkpoint

import (
	"fmt"
	"os"
	"testing"

	"github.com/weill-labs/amux/internal/testenv"
)

func TestMain(m *testing.M) {
	// Tests that write crash checkpoints without their own t.Setenv must
	// not land in the user's real state dir.
	cleanupState, err := testenv.IsolateStateDirForTestProcess("internal-checkpoint")
	if err != nil {
		fmt.Fprintf(os.Stderr, "isolating state dir: %v\n", err)
		os.Exit(1)
	}
	code := m.Run()
	cleanupState()
	os.Exit(code)
}
