package test

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// tickerScript prints numbered lines until the file $1.stop appears, and logs
// each terminal size it is told about to $1. Every line comes from one
// process, so a gap or a restarted count means the process was disturbed.
const tickerScript = `#!/bin/bash
trap 'stty size >> "$1"' WINCH
n=0
while [ ! -e "$1.stop" ]; do
  n=$((n+1))
  echo "tick $n pid $$ $TICKER_MARK"
  sleep 0.02
done
echo "TICKER-DONE $n pid $$ $TICKER_MARK"
`

func tickerLines(t *testing.T, h *AmuxHarness) []string {
	t.Helper()
	var lines []string
	for _, line := range historyAndContent(captureHistoryPaneFromAmux(t, h, "pane-1")) {
		if strings.HasPrefix(line, "tick ") || strings.HasPrefix(line, "TICKER-DONE ") {
			lines = append(lines, strings.TrimSpace(line))
		}
	}
	return lines
}

// waitForMoreTicks blocks until the pane has shown 20 lines more than it has
// now.
func waitForMoreTicks(t *testing.T, h *AmuxHarness) {
	t.Helper()
	target := len(tickerLines(t, h)) + 20
	if got, ok := pollFor(10*time.Second, 50*time.Millisecond, func() (int, bool) {
		got := len(tickerLines(t, h))
		return got, got >= target
	}); !ok {
		t.Fatalf("pane-1 stopped at %d lines, want %d", got, target)
	}
}

// trimLines drops trailing blanks, which the two kinds of capture pad
// differently.
func trimLines(screen string) string {
	lines := strings.Split(strings.TrimRight(screen, " \n"), "\n")
	for i := range lines {
		lines[i] = strings.TrimRight(lines[i], " ")
	}
	return strings.Join(lines, "\n")
}

// assertClientDrawsServerScreen shows a window and checks that the client's
// frame for it settles on the server's.
func assertClientDrawsServerScreen(t *testing.T, h *AmuxHarness, window string) {
	t.Helper()
	h.runCmd("select-window", window)
	var server, client string
	if _, ok := pollFor(5*time.Second, 50*time.Millisecond, func() (struct{}, bool) {
		server, client = trimLines(h.runCmd("capture")), trimLines(h.runCmd("capture", "--client"))
		return struct{}{}, server == client
	}); !ok {
		t.Errorf("window %s on the client:\n%s\non the server:\n%s", window, client, server)
	}
	assertCaptureConsistent(t, h.captureJSON())
}

func TestMoveToWindowKeepsProcessRunning(t *testing.T) {
	t.Parallel()

	h := newAmuxHarness(t)
	h.splitV()
	h.runCmd("new-window", "--name", "agents")
	h.runCmd("select-window", "1")

	log := filepath.Join(t.TempDir(), "sizes")
	h.runCmd("send-keys", "pane-1", "TICKER_MARK=kept "+writeTestScript(t, "ticker.sh", tickerScript)+" "+log, "Enter")
	waitForMoreTicks(t, h)

	if got, want := h.runCmd("move", "pane-1", "--to-window", "agents"), "Moved pane-1 to window 2 (agents)\n"; got != want {
		t.Fatalf("move output = %q, want %q", got, want)
	}
	if active := h.captureJSON().Window.Name; active == "agents" {
		t.Error("moving a pane switched the active window")
	}
	waitForMoreTicks(t, h)
	h.runCmd("select-window", "agents")
	pane := h.jsonPane(h.captureJSON(), "pane-1")
	wantSizes := fmt.Sprintf("%d %d\n", pane.Position.Height-1, pane.Position.Width)
	if sizes, _ := os.ReadFile(log); string(sizes) != wantSizes {
		t.Errorf("sizes the process was given = %q, want only %q", sizes, wantSizes)
	}

	attached := h.lastClientAttach()
	h.runCmd("reload-server")
	h.waitForReloadedClient(attached, 15*time.Second)
	waitForMoreTicks(t, h)

	if err := os.WriteFile(log+".stop", nil, 0o644); err != nil {
		t.Fatal(err)
	}
	h.runCmd("wait", "content", "pane-1", "TICKER-DONE", "--timeout", "10s")
	lines := tickerLines(t, h)
	last := len(lines) - 1
	var count, pid int
	if _, err := fmt.Sscanf(lines[last], "TICKER-DONE %d pid %d kept", &count, &pid); err != nil {
		t.Fatalf("last line = %q: %v", lines[last], err)
	}
	if last != count {
		t.Fatalf("scrollback has %d of the %d lines printed", last, count)
	}
	for i, line := range lines[:last] {
		if want := fmt.Sprintf("tick %d pid %d kept", i+1, pid); line != want {
			t.Fatalf("line %d = %q, want %q", i+1, line, want)
		}
	}

	assertClientDrawsServerScreen(t, h, "agents")
	assertClientDrawsServerScreen(t, h, "1")
}

// Moving the last pane of the window on screen shows the target, which was
// last laid out for a smaller client. The process still sees one resize, to
// the size it ends up with.
func TestMoveLastPaneToSmallerHiddenWindowResizesOnce(t *testing.T) {
	t.Parallel()

	h := newServerHarnessPersistent(t)
	h.runCmd("new-window", "--name", "agents")
	h.runCmd("select-window", "1")
	gen := h.generation()
	large := h.attachClient(120, 40)
	defer large.close()
	h.waitLayout(gen)

	log := filepath.Join(t.TempDir(), "sizes")
	h.sendKeys("pane-1", writeTestScript(t, "ticker.sh", tickerScript)+" "+log, "Enter")
	h.waitFor("pane-1", "tick 5 ")

	want := "Moved pane-1 to window 1 (agents) and closed empty window window-1\n"
	if got := h.runCmd("move", "pane-1", "--to-window", "agents"); got != want {
		t.Fatalf("move output = %q, want %q", got, want)
	}
	h.assertSessionSize(120, 40)
	if err := os.WriteFile(log+".stop", nil, 0o644); err != nil {
		t.Fatal(err)
	}
	h.waitFor("pane-1", "TICKER-DONE")
	if sizes, _ := os.ReadFile(log); string(sizes) != "38 59\n" {
		t.Errorf("sizes the process was given = %q, want only 38 59", sizes)
	}
}

func TestMoveToWindowFailuresReachTheCLI(t *testing.T) {
	t.Parallel()

	h := newServerHarness(t)
	h.runCmd("new-window", "--name", "agents")
	tests := []struct{ window, want string }{
		{window: "nowhere", want: `window "nowhere" not found`},
		{window: "1", want: "pane-1 is already in window 1 (window-1)"},
	}
	for _, tt := range tests {
		if got := h.runCmd("move", "pane-1", "--to-window", tt.window); !strings.Contains(got, tt.want) {
			t.Errorf("move to %s = %q, want %q", tt.window, got, tt.want)
		}
	}
}
