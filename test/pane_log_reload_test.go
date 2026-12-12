package test

import (
	"net"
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

// newReloadGate listens on a Unix socket for a harness server started with
// harnessServerOptions{reloadGate: gate.Addr().String()}. After each hot
// reload exec, that server dials the gate and reads to EOF before it
// restores its checkpoint.
func newReloadGate(t *testing.T) *net.UnixListener {
	t.Helper()
	path := filepath.Join(testenv.ShortTempDir(t), "gate")
	gate, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		t.Fatalf("listening on reload gate %s: %v", path, err)
	}
	t.Cleanup(func() { gate.Close() })
	return gate
}

// awaitReloadGate returns the exec'd server's connection once that server
// is held at the gate. Closing the connection lets its restore go on.
func awaitReloadGate(t *testing.T, gate *net.UnixListener) net.Conn {
	t.Helper()
	if err := gate.SetDeadline(time.Now().Add(10 * time.Second)); err != nil {
		t.Fatalf("setting reload gate deadline: %v", err)
	}
	conn, err := gate.Accept()
	if err != nil {
		t.Fatalf("exec'd server never reached the reload gate: %v", err)
	}
	return conn
}

// reloadThroughGate hot-reloads the server and returns once the exec'd server
// has started: it waits for that server at the reload gate, then lets its
// restore go on. Commands sent after this are answered by the restored
// server, since it inherits the listening socket and accepts nothing before
// its restore is done.
func reloadThroughGate(t *testing.T, h *ServerHarness, gate *net.UnixListener) {
	t.Helper()
	go func() { _, _ = h.runCmdWithTimeout(10*time.Second, false, "reload-server") }()
	awaitReloadGate(t, gate).Close()
}

// The pane lifecycle log must survive a hot reload: before, it lived only in
// the old process's memory, so every reload emptied `amux log panes`.
func TestLogPanesSurvivesHotReload(t *testing.T) {
	t.Parallel()

	gate := newReloadGate(t)
	h := newServerHarnessWithServerOptions(t, harnessServerOptions{reloadGate: gate.Addr().String()})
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
