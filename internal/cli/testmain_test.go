package cli

import (
	"fmt"
	"os"
	"testing"

	"github.com/weill-labs/amux/internal/testenv"
)

func TestMain(m *testing.M) {
	_ = os.Unsetenv("AMUX_SESSION")
	_ = os.Unsetenv("TMUX")

	// Servers run from these tests (in-process or as helper subprocesses,
	// which inherit this env) must not write crash checkpoints into the
	// user's real state dir.
	cleanupState, err := testenv.IsolateStateDirForTestProcess("internal-cli")
	if err != nil {
		fmt.Fprintf(os.Stderr, "isolating state dir: %v\n", err)
		os.Exit(1)
	}
	code := m.Run()
	cleanupState()
	os.Exit(code)
}
