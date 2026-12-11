package test

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/weill-labs/amux/internal/checkpoint"
	"github.com/weill-labs/amux/internal/testenv"
)

// paneLogHasExit reports whether `amux log panes` output has an exit row for
// paneName.
func paneLogHasExit(out, paneName string) bool {
	for _, line := range strings.Split(out, "\n") {
		fields := strings.Fields(line)
		if len(fields) >= 4 && fields[1] == "exit" && fields[3] == paneName {
			return true
		}
	}
	return false
}

// closePane2 splits off pane-2 and closes it by exiting its shell, which
// logs an exit event.
func closePane2(t *testing.T, h *ServerHarness) {
	t.Helper()
	gen := h.generation()
	h.splitH()
	h.waitLayout(gen)
	h.waitForPaneContent("pane-2", "$", 5*time.Second)

	gen = h.generation()
	h.sendKeys("pane-2", "exit", "Enter")
	h.waitLayout(gen)

	if out := h.runCmd("log", "panes"); !paneLogHasExit(out, "pane-2") {
		t.Fatalf("log panes has no exit row for pane-2 before the restart:\n%s", out)
	}
}

// reloadThroughGate hot-reloads the server and returns once the exec'd server
// has started: it opens the reload gate (which blocks until that server is
// waiting on it) and closes it to let the restore go on. Commands sent after
// this are answered by the restored server, since it inherits the listening
// socket and accepts nothing before its restore is done.
func reloadThroughGate(t *testing.T, h *ServerHarness, gate string) {
	t.Helper()
	go func() { _, _ = h.runCmdWithTimeout(10*time.Second, false, "reload-server") }()

	opened := make(chan *os.File, 1)
	go func() {
		f, err := os.OpenFile(gate, os.O_WRONLY, 0)
		if err != nil {
			t.Errorf("opening reload gate: %v", err)
		}
		opened <- f
	}()
	select {
	case f := <-opened:
		if f == nil {
			t.FailNow()
		}
		f.Close()
	case <-time.After(10 * time.Second):
		t.Fatal("exec'd server never reached the reload gate")
	}
}

// The pane lifecycle log must survive a hot reload: before, it lived only in
// the old process's memory, so every reload emptied `amux log panes`.
func TestLogPanesSurvivesHotReload(t *testing.T) {
	t.Parallel()

	gate := filepath.Join(testenv.ShortTempDir(t), "gate")
	if err := syscall.Mkfifo(gate, 0o600); err != nil {
		t.Fatalf("Mkfifo(%s): %v", gate, err)
	}
	h := newServerHarnessWithOptions(t, 80, 24, "", false, false, "AMUX_TEST_RELOAD_GATE="+gate)
	closePane2(t, h)

	reloadThroughGate(t, h, gate)

	if out := h.runCmd("log", "panes"); !paneLogHasExit(out, "pane-2") {
		t.Fatalf("log panes lost pane-2's exit across the hot reload:\n%s", out)
	}
}

// The pane lifecycle log must also survive crash recovery.
func TestLogPanesSurvivesCrashRecovery(t *testing.T) {
	t.Parallel()

	h := newServerHarnessPersistent(t)
	closePane2(t, h)

	waitForCrashCheckpointMatch(t, h, 0, crashCheckpointTestTimeout, "checkpoint with pane-2's exit in the pane log", func(cp checkpoint.CrashCheckpoint) bool {
		for _, entry := range cp.PaneLog {
			if entry.Event == "exit" && entry.PaneName == "pane-2" {
				return true
			}
		}
		return false
	})

	if h.client != nil {
		h.client.close()
		h.client = nil
	}
	if err := h.signalServer(syscall.SIGKILL); err != nil {
		t.Fatalf("SIGKILL server: %v", err)
	}
	if !h.waitForSignaledServerExit(5 * time.Second) {
		t.Fatal("server did not exit after SIGKILL")
	}

	h2 := startServerForSession(t, h.session, h.home)
	if out := h2.runCmd("log", "panes"); !paneLogHasExit(out, "pane-2") {
		t.Fatalf("log panes lost pane-2's exit across crash recovery:\n%s", out)
	}
}
