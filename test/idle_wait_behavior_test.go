package test

import (
	"strings"
	"testing"
)

func TestWaitIdleAcceptsNonAgentPromptMarkers(t *testing.T) {
	t.Parallel()

	h := newServerHarness(t)

	h.sendKeys("pane-1", "export PS1='READY$ '", "Enter")
	h.waitIdle("pane-1")

	out := h.runCmd("wait", "idle", "pane-1", "--timeout", "5s")
	if strings.TrimSpace(out) != "idle" {
		t.Fatalf("wait-idle output = %q", out)
	}
}

func TestSendKeysWaitReadyAcceptsNonAgentPromptMarkers(t *testing.T) {
	t.Parallel()

	h := newServerHarness(t)

	// No idle wait after the export: --wait ready must itself wait for the
	// pane to settle at the custom prompt before sending.
	h.sendKeys("pane-1", "export PS1='READY$ '", "Enter")

	out := h.runCmd("send-keys", "pane-1", "--wait", "ready", "echo READY", "Enter")
	if strings.TrimSpace(out) != "Sent 11 bytes to pane-1" {
		t.Fatalf("send-keys --wait ready output = %q", out)
	}

	h.waitFor("pane-1", "READY")
}

func TestWaitReadyCommandReturnsReady(t *testing.T) {
	t.Parallel()

	h := newServerHarness(t)

	h.runShellCommand("pane-1", "echo READY", "READY")

	out := h.runCmd("wait", "ready", "pane-1")
	if strings.TrimSpace(out) != "ready" {
		t.Fatalf("wait-ready output = %q", out)
	}
}

func TestSendKeysWaitReadyWaitsForShellPrompt(t *testing.T) {
	t.Parallel()

	h := newServerHarness(t)

	// No idle wait after the first command: --wait ready must itself wait
	// for the shell to finish it and settle at the prompt before sending.
	h.sendKeys("pane-1", "echo READY", "Enter")

	out := h.runCmd("send-keys", "pane-1", "--wait", "ready", "echo AGAIN", "Enter")
	if strings.TrimSpace(out) != "Sent 11 bytes to pane-1" {
		t.Fatalf("send-keys wait-ready output = %q", out)
	}

	h.waitFor("pane-1", "AGAIN")
}

func TestWaitIdleReturnsWhenOutputQuiescesEvenIfChildStillRuns(t *testing.T) {
	t.Parallel()

	h := newServerHarness(t)

	// ST""ART prints START but the echoed command line does not contain it,
	// so the wait proves the shell ran the command (and is past startup,
	// where a C-c would kill it) rather than matching the tty echo.
	h.sendKeys("pane-1", `sh -c 'echo ST""ART; sleep 4'`, "Enter")
	h.waitFor("pane-1", "START")

	out := h.runCmd("wait", "idle", "pane-1", "--timeout", "5s")
	if strings.TrimSpace(out) != "idle" {
		t.Fatalf("wait-idle output = %q", out)
	}

	stopLongRunningCommand(t, h, "pane-1")
}

func TestWaitIdleWithSettleFlag_EventBased(t *testing.T) {
	t.Parallel()

	h := newServerHarness(t)

	h.sendKeys("pane-1", "printf 'one'; sleep 0.05; printf 'two'; echo done", "Enter")

	out := h.runCmd("wait", "idle", "pane-1", "--settle", "30ms", "--timeout", "2s")
	if strings.Contains(out, "timeout") || strings.Contains(out, "unknown command") {
		t.Fatalf("wait-idle failed: %s", out)
	}

	h.waitFor("pane-1", "done")
}

func TestRunShellCommandWaitsForShellReady(t *testing.T) {
	t.Parallel()

	h := newServerHarness(t)

	h.runShellCommand("pane-1", "sleep 0.3 # READY_ECHO_MARKER", "READY_ECHO_MARKER")

	out := h.runCmd("wait", "ready", "pane-1", "--timeout", "50ms")
	if strings.Contains(out, "timeout") || strings.Contains(out, "not found") {
		t.Fatalf("runShellCommand should wait for the shell prompt, got: %s", strings.TrimSpace(out))
	}
}
