package test

import (
	"strings"
	"testing"
	"time"

	"github.com/weill-labs/amux/internal/config"
	"github.com/weill-labs/amux/internal/proto"
	"github.com/weill-labs/amux/internal/testutil"
)

func TestIdleStatus_ShellAtPrompt(t *testing.T) {
	t.Parallel()
	h := newServerHarness(t)

	// A freshly spawned pane with shell at prompt should be exited.
	out := h.runCmd("capture", "--format", "json", "pane-1")

	var pane proto.CapturePane
	testutil.MustUnmarshalJSON(t, []byte(out), &pane)

	if !pane.Exited {
		t.Error("pane at shell prompt should be exited")
	}
}

func TestIdleStatus_BusyWhileRunning(t *testing.T) {
	t.Parallel()
	h := newServerHarness(t)

	h.sendKeys("pane-1", "sleep 30", "Enter")
	h.waitBusy("pane-1")

	capture := captureJSONFor(t, h.runCmd)

	for _, p := range capture.Panes {
		if p.Name == "pane-1" {
			if p.Exited {
				t.Error("pane running 'sleep 30' should be busy (not exited)")
			}
			stopLongRunningCommand(t, h, "pane-1")
			return
		}
	}
	t.Error("pane-1 not found in capture")
}

func TestIdleStatus_BusyWithMultiplePanes(t *testing.T) {
	t.Parallel()
	h := newServerHarness(t)

	h.splitV()

	h.sendKeys("pane-1", "sleep 30", "Enter")
	h.waitBusy("pane-1")

	capture := captureJSONFor(t, h.runCmd)

	if len(capture.Panes) != 2 {
		t.Fatalf("expected 2 panes, got %d", len(capture.Panes))
	}

	for _, p := range capture.Panes {
		if p.Name == "pane-1" && p.Exited {
			t.Error("pane-1 running 'sleep 30' should be busy")
		}
	}

	stopLongRunningCommand(t, h, "pane-1")
}

func TestWaitBusy_EventBased(t *testing.T) {
	t.Parallel()
	h := newServerHarness(t)

	// Wait for pane to become idle first so wait-busy has something to wait for.
	h.runShellCommand("pane-1", "echo INIT", "INIT")

	// wait-busy should block until a real child exists, not just prompt echo.
	h.sendKeys("pane-1", "sleep 300", "Enter")
	h.waitBusy("pane-1")

	out := h.runCmd("wait", "busy", "pane-1", "--timeout", "1s")
	if strings.Contains(out, "timeout") || strings.Contains(out, "not found") {
		t.Fatalf("pane should remain busy after waitBusy returns, got: %s", strings.TrimSpace(out))
	}

	stopLongRunningCommand(t, h, "pane-1")
}

func TestWaitBusy_WaitsForForegroundProcessNotPromptEcho(t *testing.T) {
	t.Parallel()
	h := newServerHarness(t)

	h.runShellCommand("pane-1", "echo READY", "READY")

	h.sendKeys("pane-1", "sleep 300", "Enter")
	h.waitBusy("pane-1")

	pane := captureJSONPane(t, h, "pane-1")
	if pane.Exited {
		t.Error("pane should be busy after waitBusy returns")
	}
	if pane.CurrentCommand == "" {
		t.Error("waitBusy should report the foreground command")
	}
}

func TestWaitIdle_EventBased(t *testing.T) {
	t.Parallel()
	h := newServerHarness(t)

	// Generate activity, then wait for idle.
	h.runShellCommand("pane-1", "echo ACTIVITY", "ACTIVITY")

	// Verify via JSON capture — should report idle with shell name.
	pane := captureJSONPane(t, h, "pane-1")
	if !pane.Idle {
		t.Error("pane should be idle after waitIdle returns")
	}
	if pane.CurrentCommand == "" {
		t.Error("idle pane should report shell name as current_command")
	}
	// ShellName() extracts from cmd.Path — should be bash/zsh/etc.
	if !strings.Contains(pane.CurrentCommand, "sh") {
		t.Errorf("expected shell name containing 'sh', got %q", pane.CurrentCommand)
	}
}

func TestWaitBusy_AlreadyBusy(t *testing.T) {
	t.Parallel()
	h := newServerHarness(t)

	// Start a command before calling wait-busy — should return immediately.
	h.startLongSleep("pane-1")

	out := h.runCmd("wait", "busy", "pane-1", "--timeout", "1s")
	if strings.Contains(out, "timeout") {
		t.Error("wait-busy should return immediately when pane is already busy")
	}
}

func TestWaitIdle_AlreadyIdle(t *testing.T) {
	t.Parallel()
	h := newServerHarness(t)

	// Wait for idle, then call wait-idle again — should return immediately.
	h.runShellCommand("pane-1", "echo READY", "READY")

	out := h.runCmd("wait", "idle", "pane-1", "--timeout", "1s")
	if strings.Contains(out, "timeout") {
		t.Error("wait-idle should return immediately when pane is already idle")
	}
}

func TestWaitExited_AlreadyExited(t *testing.T) {
	t.Parallel()
	h := newServerHarness(t)

	h.runShellCommand("pane-1", "echo READY", "READY")

	out := h.runCmd("wait", "exited", "pane-1", "--timeout", "1s")
	if strings.Contains(out, "timeout") || strings.Contains(out, "not found") {
		t.Fatalf("wait-exited should return immediately for an exited pane, got: %s", strings.TrimSpace(out))
	}
}

func TestWaitIdle_TreatsQuietBusyPaneAsIdle(t *testing.T) {
	t.Parallel()
	h := newServerHarness(t)

	h.startLongSleep("pane-1")

	// The pane goes idle once it has been quiet for the idle window, so wait
	// for that instead of sleeping past it. The bound matches the old
	// sleep-then-wait budget.
	out := h.runCmd("wait", "idle", "pane-1", "--timeout", (config.VTIdleSettle + 2*time.Second).String())
	if strings.Contains(out, "timeout") || strings.Contains(out, "not found") {
		t.Fatalf("quiet pane should become idle after the idle window, got: %s", strings.TrimSpace(out))
	}

	stopLongRunningCommand(t, h, "pane-1")
}

func TestWaitExited_DoesNotTreatQuietBusyPaneAsExited(t *testing.T) {
	t.Parallel()
	h := newServerHarness(t)

	h.startLongSleep("pane-1")

	// Wait until the busy pane is quiet enough to count as idle, then check
	// that quiet is still not mistaken for exited. wait exited decides from
	// the foreground process as soon as it starts, and the pane went quiet
	// before that, so a short window is enough to catch a false "exited".
	h.waitIdle("pane-1")

	out := h.runCmd("wait", "exited", "pane-1", "--timeout", "250ms")
	if !strings.Contains(out, "timeout") {
		t.Fatalf("quiet busy pane should not be treated as exited, got: %s", strings.TrimSpace(out))
	}

	stopLongRunningCommand(t, h, "pane-1")
}
