package test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// fakeMouseTUI asks for every mouse event, as Codex does, and shows
// the input it gets. A "W" makes it work for 3 seconds, redrawing 10 times a
// second.
const fakeMouseTUI = `#!/usr/bin/env bash
stty raw -echo
exec python3 -c '
import os, select, time
os.write(1, b"\x1b[2J\x1b[H\x1b[?1003h\x1b[?1006hREADY\r\n")
until = 0
while True:
    if select.select([0], [], [], 0.1)[0]:
        data = os.read(0, 1024)
        if not data:
            break
        if b"W" in data:
            until = time.time() + 3
        os.write(1, b"\rsaw " + data.replace(b"\x1b", b"^") + b"\x1b[K")
    elif time.time() < until:
        os.write(1, b"\x1b[3;1Hworking %f\x1b[2;1H" % time.time())
'
`

const spinnerFrames = "⣾⣽⣻⢿⡿⣟⣯⣷"

// A pane that only answers the user's clicks, pointer moves and typing is
// busy for the server, but its icon must not spin. Once the program goes on
// printing by itself, it must.
func TestPaneAnsweringInputDoesNotSpin(t *testing.T) {
	t.Parallel()

	script := filepath.Join(t.TempDir(), "tui.sh")
	if err := os.WriteFile(script, []byte(fakeMouseTUI), 0o755); err != nil {
		t.Fatal(err)
	}
	h := newAmuxHarness(t)
	h.waitShellReady("pane-1")
	h.sendKeys(script, "Enter")
	if !h.waitFor("READY", 10*time.Second) {
		t.Fatalf("fake TUI did not start:\n%s", h.captureOuter())
	}
	spins := func(screen string) bool { return strings.ContainsAny(screen, spinnerFrames) }

	for _, tt := range []struct {
		name string
		act  func()
		saw  string
	}{
		{"click", func() { h.clickAt(20, 10) }, "^[<0;20;9m"},
		{"hover", func() { h.sendMouseSGR(35, 21, 11, true) }, "^[<35;21;10M"},
		{"typing", func() { h.sendKeys("x") }, "saw x"},
	} {
		if out := h.runCmd("wait", "idle", "pane-1", "--timeout", "10s"); strings.Contains(out, "timeout") {
			t.Fatalf("before %s: pane did not go idle: %s", tt.name, out)
		}
		if !h.waitForOuterFunc(func(s string) bool { return !spins(s) }, 5*time.Second) {
			t.Fatalf("before %s: idle pane spins:\n%s", tt.name, h.captureOuter())
		}
		tt.act()
		if !h.waitFor(tt.saw, 5*time.Second) {
			t.Fatalf("%s: program did not answer:\n%s", tt.name, h.captureOuter())
		}
		if pane := h.jsonPane(h.captureJSON(), "pane-1"); pane.Idle {
			t.Errorf("%s: server calls the pane idle, want busy as before", tt.name)
		}
		if h.waitForOuterFunc(spins, 700*time.Millisecond) {
			t.Errorf("%s: pane that only answered the input spins:\n%s", tt.name, h.captureOuter())
		}
	}

	h.sendKeys("W")
	if !h.waitForOuterFunc(spins, 5*time.Second) {
		t.Fatalf("working pane does not spin:\n%s", h.captureOuter())
	}
}
