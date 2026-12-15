package test

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/weill-labs/amux/internal/server"
)

// runStopServerCLI runs `amux -s <session> kill-server args...` as a real CLI
// subprocess and returns its combined output and exit code.
func runStopServerCLI(t *testing.T, h *ServerHarness, args ...string) (string, int) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cmd := h.commandWithContext(ctx, append([]string{"kill-server"}, args...)...)
	out, err := cmd.CombinedOutput()
	if ctx.Err() != nil {
		t.Fatalf("kill-server timed out\noutput:\n%s", out)
	}
	var exitErr *exec.ExitError
	switch {
	case err == nil:
		return string(out), 0
	case errors.As(err, &exitErr):
		return string(out), exitErr.ExitCode()
	default:
		t.Fatalf("running kill-server: %v", err)
		return "", 0
	}
}

// detachHarnessClient closes the harness's own headless client, which the
// server counts as an attached client.
func detachHarnessClient(h *ServerHarness) {
	if h.client != nil {
		h.client.close()
		h.client = nil
	}
}

// crashCheckpointsFor lists the session's crash checkpoints in the state
// directory a checkpoint write reported.
func crashCheckpointsFor(t *testing.T, cpPath, session string) []string {
	t.Helper()
	matches, err := filepath.Glob(filepath.Join(filepath.Dir(cpPath), "*_"+session+".json"))
	if err != nil {
		t.Fatal(err)
	}
	return matches
}

func TestStopServerStopsTheSessionForGood(t *testing.T) {
	t.Parallel()

	h := newServerHarnessPersistent(t)
	h.splitV()
	h.sendKeys("pane-1", "echo BEFORE_STOP", "Enter")
	h.waitFor("pane-1", "BEFORE_STOP")
	cpWrite := waitForCrashCheckpoint(t, h, 0, crashCheckpointTestTimeout)
	detachHarnessClient(h)

	out, code := runStopServerCLI(t, h)
	if code != 0 {
		t.Fatalf("kill-server exit = %d, want 0\noutput:\n%s", code, out)
	}
	if want := `Stopped session "` + h.session + `": closed 2 panes` + "\n"; out != want {
		t.Fatalf("kill-server output = %q, want %q", out, want)
	}

	// The CLI returns once the server has stopped.
	if !h.waitForSignaledServerExit(5 * time.Second) {
		t.Fatal("server still running after kill-server returned")
	}
	if _, err := os.Stat(server.SocketPath(h.session)); !os.IsNotExist(err) {
		t.Fatalf("socket after kill-server: stat err = %v, want not exist", err)
	}
	if left := crashCheckpointsFor(t, cpWrite.path, h.session); len(left) != 0 {
		t.Fatalf("crash checkpoints left after kill-server: %v", left)
	}

	// The next start is a fresh session, not a recovery of the stopped one.
	h2 := startServerForSession(t, h.session, h.home)
	capture := h2.captureJSON()
	if len(capture.Panes) != 1 {
		t.Fatalf("panes after restart = %d, want 1 (a fresh session)", len(capture.Panes))
	}
	if strings.Contains(h2.runCmd("capture", "pane-1"), "BEFORE_STOP") {
		t.Fatal("restarted session replayed the stopped session's screen")
	}
}

func TestStopServerRefusesWhileClientsAreAttached(t *testing.T) {
	t.Parallel()

	h := newServerHarnessPersistent(t)

	out, code := runStopServerCLI(t, h)
	if code != 1 {
		t.Fatalf("kill-server exit = %d, want 1\noutput:\n%s", code, out)
	}
	want := `amux kill-server: 1 client is attached to session "` + h.session + `"; detach it or use kill-server --force` + "\n"
	if out != want {
		t.Fatalf("kill-server output = %q, want %q", out, want)
	}
	// The refusal changed nothing.
	if got := h.runCmd("status"); !strings.Contains(got, "panes: 1 total") {
		t.Fatalf("status after refused kill-server = %q, want the session still running", got)
	}
}

func TestStopServerForceDetachesAttachedClients(t *testing.T) {
	t.Parallel()

	h := newServerHarnessPersistent(t)
	extra := h.attachClient(80, 24)
	t.Cleanup(extra.close)

	out, code := runStopServerCLI(t, h, "--force")
	if code != 0 {
		t.Fatalf("kill-server --force exit = %d, want 0\noutput:\n%s", code, out)
	}
	if want := `Stopped session "` + h.session + `": closed 1 pane, detached 2 clients` + "\n"; out != want {
		t.Fatalf("kill-server --force output = %q, want %q", out, want)
	}
	if !h.waitForSignaledServerExit(5 * time.Second) {
		t.Fatal("server still running after kill-server --force returned")
	}
	if _, err := os.Stat(server.SocketPath(h.session)); !os.IsNotExist(err) {
		t.Fatalf("socket after kill-server --force: stat err = %v, want not exist", err)
	}
}

func TestStopServerFailsWithoutAServer(t *testing.T) {
	t.Parallel()

	h := newServerHarnessPersistent(t)
	detachHarnessClient(h)
	if out, code := runStopServerCLI(t, h); code != 0 {
		t.Fatalf("first kill-server exit = %d, want 0\noutput:\n%s", code, out)
	}

	out, code := runStopServerCLI(t, h)
	if code != 1 {
		t.Fatalf("kill-server with no server exit = %d, want 1\noutput:\n%s", code, out)
	}
	if want := `amux kill-server: no server running for session "` + h.session + `"` + "\n"; out != want {
		t.Fatalf("kill-server with no server output = %q, want %q", out, want)
	}
}
