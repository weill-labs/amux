package test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/weill-labs/amux/internal/proto"
)

// The inner harness's CLI commands must not inherit the developer's ambient
// amux or tmux session, or they could act on a real session.
func TestAmuxHarnessRunCmdUsesHermeticEnv(t *testing.T) {
	// Not parallel: t.Setenv plants the ambient session the harness must not inherit.
	t.Setenv("AMUX_SESSION", "ambient-session")
	t.Setenv("TMUX", "/tmp/ambient-tmux,1,0")

	dir := t.TempDir()
	printEnv := filepath.Join(dir, "print-env")
	if err := os.WriteFile(printEnv, []byte("#!/bin/sh\nenv\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(dir, "home")
	socketDir := filepath.Join(dir, "sockets")
	h := &AmuxHarness{
		outer:          &ServerHarness{home: home},
		inner:          "inner-session",
		innerBin:       printEnv,
		innerSocketDir: socketDir,
	}
	h.bind(t)

	env := strings.Split(h.runCmd("list"), "\n")

	for _, key := range []string{"AMUX_SESSION", "TMUX"} {
		if got, ok := lookupTestEnv(env, key); ok {
			t.Errorf("%s leaked into the inner command env as %q", key, got)
		}
	}
	for key, want := range map[string]string{"HOME": home, proto.SocketDirEnv: socketDir} {
		if got, _ := lookupTestEnv(env, key); got != want {
			t.Errorf("%s = %q, want %q", key, got, want)
		}
	}
}
