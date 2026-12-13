package test

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/weill-labs/amux/internal/proto"
)

// normalizedPaneText trims trailing spaces on each line and blank lines at
// either end, so the client's and server's pane captures compare by content.
func normalizedPaneText(s string) string {
	lines := strings.Split(s, "\n")
	for i, line := range lines {
		lines[i] = strings.TrimRight(line, " ")
	}
	for len(lines) > 0 && lines[0] == "" {
		lines = lines[1:]
	}
	for len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	return strings.Join(lines, "\n")
}

// TestMultiClientSizeFlipsKeepClientPaneInStep alternates size ownership
// between two clients of different sizes while a zoomed pane runs a TUI
// that redraws a transcript taller than the pane at every resize, as Claude
// Code does. The pane's PTY always has the owner's size, and the program
// writes for it. The other client used to size its copy of the pane to its
// own window, so it replayed that output at the wrong size: lines scrolled
// and wrapped differently, and its copy drifted from the server's.
func TestMultiClientSizeFlipsKeepClientPaneInStep(t *testing.T) {
	t.Parallel()
	h := newServerHarness(t) // 80x24

	gen := h.generation()
	large := h.attachClient(160, 50)
	defer large.close()
	h.waitLayout(gen)

	h.splitH()
	gen = h.generation()
	h.runCmd("zoom", "pane-1")
	h.waitLayout(gen)

	script := `#!/usr/bin/env python3
import os, signal, time

draws = 0
words = "pane output that wraps across the narrow and the wide client in turn".split()

def para(i, width):
    text = f"{i}: " + " ".join(words[(i + k) % len(words)] for k in range(8 + i % 30))
    return [text[j:j + width] for j in range(0, len(text), width)]

def draw():
    global draws
    draws += 1
    size = os.get_terminal_size()
    out = ["\033[2J\033[3J\033[H"]
    for i in range(150):
        out.append("\r\n".join(para(i, size.columns - 1)) + "\r\n")
    out.append(f"DRAWN {draws} AT {size.columns}x{size.lines}")
    data = "".join(out).encode()
    while data:
        data = data[os.write(1, data):]

# Draw from the main loop: a handler that wrote to stdout itself could
# interrupt a draw in progress.
resized = False
def on_resize(*_args):
    global resized
    resized = True

signal.signal(signal.SIGWINCH, on_resize)
draw()
while True:
    if resized:
        resized = False
        draw()
    time.sleep(0.01)
`
	h.sendKeys("pane-1", writeTestScript(t, "reprint.py", script), "Enter")
	h.waitForTimeout("pane-1", "AT 160x48", "10s")

	// The zoomed pane fills the window under its status line: 80x22 for
	// the 80x24 client, 160x48 for the 160x50 one.
	owners := []struct {
		name   string
		client *headlessClient
		size   string
	}{
		{"80x24 client", h.client, "AT 80x22"},
		{"160x50 client", large, "AT 160x48"},
	}
	for i := range 6 {
		owner := owners[i%2]
		gen = h.generation()
		owner.client.sendUIEvent(proto.UIEventClientFocusGained)
		h.waitLayout(gen)
		h.waitForTimeout("pane-1", owner.size, "10s")

		var client, server string
		if _, ok := pollFor(10*time.Second, 20*time.Millisecond, func() (struct{}, bool) {
			server = normalizedPaneText(h.runCmd("capture", "pane-1"))
			client = normalizedPaneText(large.renderer.CapturePaneText(1, false))
			return struct{}{}, client == server && strings.Contains(server, owner.size)
		}); !ok {
			t.Fatalf("flip %d to the %s: the 160x50 client's copy of pane-1 differs from the server's:\n%s",
				i+1, owner.name, firstLineDifference(client, server))
		}
	}
}

// firstLineDifference describes the first line where got and want differ.
func firstLineDifference(got, want string) string {
	g, w := strings.Split(got, "\n"), strings.Split(want, "\n")
	for i := 0; i < len(g) || i < len(w); i++ {
		var gl, wl string
		if i < len(g) {
			gl = g[i]
		}
		if i < len(w) {
			wl = w[i]
		}
		if gl != wl {
			return fmt.Sprintf("line %d (client %d lines, server %d):\n  client %q\n  server %q", i, len(g), len(w), gl, wl)
		}
	}
	return "no difference"
}
