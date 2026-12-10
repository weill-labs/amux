package test

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/weill-labs/amux/internal/proto"
)

// ---------------------------------------------------------------------------
// CLI-only tests — ServerHarness (zero polling, zero sleep)
// ---------------------------------------------------------------------------

func TestZoomToggle(t *testing.T) {
	t.Parallel()
	h := newServerHarness(t)

	h.splitH()

	h.assertScreen("both panes visible before zoom", func(s string) bool {
		return strings.Contains(s, "[pane-1]") && strings.Contains(s, "[pane-2]")
	})

	output := h.runCmd("zoom", "pane-1")
	if !strings.Contains(output, "Zoomed") {
		t.Errorf("zoom should confirm, got:\n%s", output)
	}

	h.assertScreen("pane-1 should be visible and pane-2 hidden when zoomed", func(s string) bool {
		return strings.Contains(s, "[pane-1]") && !strings.Contains(s, "[pane-2]")
	})

	status := h.runCmd("status")
	if !strings.Contains(status, "zoomed") {
		t.Errorf("status should report zoomed state, got:\n%s", status)
	}

	output = h.runCmd("zoom", "pane-1")
	if !strings.Contains(output, "Unzoomed") {
		t.Errorf("unzoom should confirm, got:\n%s", output)
	}

	h.assertScreen("both panes should be visible after unzoom", func(s string) bool {
		return strings.Contains(s, "[pane-1]") && strings.Contains(s, "[pane-2]")
	})
}

func TestZoomIndicatorAppearsInWindowListsAndClears(t *testing.T) {
	t.Parallel()
	h := newServerHarness(t)

	h.splitH()

	if out := h.runCmd("list"); listZoomColumnForPane(t, out, "pane-1") != "" || strings.Contains(out, "window-1Z") {
		t.Fatalf("unzoomed list should keep zoom column empty and window name clean:\n%s", out)
	}
	if out := h.runCmd("list-windows"); windowListZoomColumnForName(t, out, "window-1") != "" || strings.Contains(out, "window-1Z") {
		t.Fatalf("unzoomed list-windows should keep zoom column empty and window name clean:\n%s", out)
	}

	h.runCmd("zoom", "pane-1")

	if out := h.runCmd("list"); listWindowColumnForPane(t, out, "pane-1") != "window-1" || listZoomColumnForPane(t, out, "pane-1") != "Z" || strings.Contains(out, "window-1Z") {
		t.Fatalf("zoomed list should keep window name clean and show separate zoom marker:\n%s", out)
	}
	if out := h.runCmd("list-windows"); windowListZoomColumnForName(t, out, "window-1") != "Z" || strings.Contains(out, "window-1Z") {
		t.Fatalf("zoomed list-windows should keep window name clean and show separate zoom marker:\n%s", out)
	}

	h.runCmd("zoom", "pane-1")

	if out := h.runCmd("list"); listZoomColumnForPane(t, out, "pane-1") != "" || strings.Contains(out, "window-1Z") {
		t.Fatalf("unzoomed list should clear separate zoom marker:\n%s", out)
	}
	if out := h.runCmd("list-windows"); windowListZoomColumnForName(t, out, "window-1") != "" || strings.Contains(out, "window-1Z") {
		t.Fatalf("unzoomed list-windows should clear separate zoom marker:\n%s", out)
	}
}

func TestZoomedWindowNameFromListTargetsWindowCommands(t *testing.T) {
	t.Parallel()
	h := newServerHarness(t)

	h.splitH()
	h.runCmd("zoom", "pane-1")

	listOut := h.runCmd("list")
	windowName := listWindowColumnForPane(t, listOut, "pane-1")
	if windowName != "window-1" {
		t.Fatalf("WINDOW column = %q, want window-1\n%s", windowName, listOut)
	}

	if out := h.runCmd("spawn", "--window", windowName, "--name", "spawned-from-list"); strings.Contains(out, "not found") {
		t.Fatalf("spawn --window with list window name failed:\n%s\nlist:\n%s", out, listOut)
	}
	if out := h.runCmd("send-keys", "--window", windowName, "echo", "Enter"); strings.Contains(out, "not found") || strings.Contains(out, "usage:") {
		t.Fatalf("send-keys --window with list window name failed:\n%s\nlist:\n%s", out, listOut)
	}
}

func TestZoomedWindowJSONFields(t *testing.T) {
	t.Parallel()
	h := newServerHarness(t)

	h.splitH()

	assertWindowZoomed := func(label string, want bool) {
		t.Helper()

		layout := h.layoutSnapshot()
		if len(layout.Windows) != 1 {
			t.Fatalf("%s: layout has %d windows, want 1", label, len(layout.Windows))
		}
		if got := layout.Windows[0].Zoomed; got != want {
			t.Fatalf("%s: layout window zoomed = %v, want %v\nlayout: %+v", label, got, want, layout.Windows[0])
		}

		capture := h.captureJSON()
		if got := capture.Window.Zoomed; got != want {
			t.Fatalf("%s: capture window zoomed = %v, want %v\ncapture: %+v", label, got, want, capture.Window)
		}
	}

	assertWindowZoomed("before zoom", false)

	h.runCmd("zoom", "pane-1")
	assertWindowZoomed("after zoom", true)

	h.runCmd("zoom", "pane-1")
	assertWindowZoomed("after unzoom", false)
}

func listWindowColumnForPane(t *testing.T, listOut, paneName string) string {
	t.Helper()
	return listColumnForPane(t, listOut, paneName, "WINDOW", "ZOOM")
}

func listZoomColumnForPane(t *testing.T, listOut, paneName string) string {
	t.Helper()
	return listColumnForPane(t, listOut, paneName, "ZOOM", "TASK")
}

func listColumnForPane(t *testing.T, listOut, paneName, column, nextColumn string) string {
	t.Helper()

	lines := strings.Split(strings.TrimSpace(listOut), "\n")
	if len(lines) < 2 {
		t.Fatalf("list output missing rows:\n%s", listOut)
	}
	line := listLineForPane(listOut, paneName)
	if line == "" {
		t.Fatalf("list output missing pane %q:\n%s", paneName, listOut)
	}
	return fixedWidthColumn(t, lines[0], line, column, nextColumn)
}

func windowListZoomColumnForName(t *testing.T, listOut, windowName string) string {
	t.Helper()

	lines := strings.Split(strings.TrimSpace(listOut), "\n")
	if len(lines) < 2 {
		t.Fatalf("list-windows output missing rows:\n%s", listOut)
	}
	for _, line := range lines[1:] {
		if fixedWidthColumn(t, lines[0], line, "NAME", "ZOOM") == windowName {
			return fixedWidthColumn(t, lines[0], line, "ZOOM", "PANES")
		}
	}
	t.Fatalf("list-windows output missing window %q:\n%s", windowName, listOut)
	return ""
}

func fixedWidthColumn(t *testing.T, header, row, column, nextColumn string) string {
	t.Helper()

	start := strings.Index(header, column)
	if start < 0 {
		t.Fatalf("header missing %q: %q", column, header)
	}
	end := len(row)
	if nextColumn != "" {
		next := strings.Index(header, nextColumn)
		if next < 0 {
			t.Fatalf("header missing next column %q: %q", nextColumn, header)
		}
		if next > start {
			end = min(next, len(row))
		}
	}
	if start >= len(row) {
		return ""
	}
	return strings.TrimSpace(row[start:end])
}

func TestZoomSinglePaneFails(t *testing.T) {
	t.Parallel()
	h := newServerHarness(t)

	output := h.runCmd("zoom", "pane-1")
	if !strings.Contains(output, "cannot zoom") {
		t.Errorf("zoom should fail with single pane, got:\n%s", output)
	}
}

func TestZoomKillZoomedPane(t *testing.T) {
	t.Parallel()
	h := newServerHarness(t)

	h.splitH()
	h.splitH()

	h.runCmd("zoom", "pane-2")
	h.assertScreen("pane-2 zoomed", func(s string) bool {
		return strings.Contains(s, "[pane-2]") && !strings.Contains(s, "[pane-1]")
	})

	h.runCmd("kill", "pane-2")

	h.assertScreen("killing zoomed pane should unzoom and show remaining panes", func(s string) bool {
		return strings.Contains(s, "[pane-1]") && strings.Contains(s, "[pane-3]") &&
			!strings.Contains(s, "[pane-2]")
	})

	status := h.runCmd("status")
	if strings.Contains(status, "zoomed") {
		t.Errorf("status should not report zoomed after kill, got:\n%s", status)
	}
}

func TestZoomAutoUnzoomOnCLIFocus(t *testing.T) {
	t.Parallel()
	h := newServerHarness(t)

	h.splitH()

	h.runCmd("zoom", "pane-2")
	h.assertScreen("pane-2 zoomed before CLI focus", func(s string) bool {
		return strings.Contains(s, "[pane-2]") && !strings.Contains(s, "[pane-1]")
	})

	// Focusing a different pane via CLI should auto-unzoom
	h.runCmd("focus", "pane-1")
	h.assertScreen("CLI focus should auto-unzoom and show all panes", func(s string) bool {
		return strings.Contains(s, "[pane-1]") && strings.Contains(s, "[pane-2]")
	})
}

func TestZoomCLIFocusSamePaneNoUnzoom(t *testing.T) {
	t.Parallel()
	h := newServerHarness(t)

	h.splitH()

	h.runCmd("zoom", "pane-2")
	h.assertScreen("pane-2 zoomed", func(s string) bool {
		return strings.Contains(s, "[pane-2]") && !strings.Contains(s, "[pane-1]")
	})

	// Focusing the already-zoomed pane should NOT unzoom
	h.runCmd("focus", "pane-2")
	h.assertScreen("focusing zoomed pane should stay zoomed", func(s string) bool {
		return strings.Contains(s, "[pane-2]") && !strings.Contains(s, "[pane-1]")
	})
}

func TestZoomResyncsStaleCursorState(t *testing.T) {
	t.Parallel()
	h := newServerHarnessWithSize(t, 255, 62)

	// The headless control client can become command-ready slightly before
	// short-lived CLI subprocesses are able to connect. Establish CLI command
	// readiness before the first split helper issues `_layout-json`.
	_ = h.generation()
	h.splitH()
	h.waitFor("pane-2", "$")
	h.sendKeys("pane-2", "export PS1='SYNC# '", "Enter")
	waitForLastNonEmptyPaneLine(t, h, "pane-2", "SYNC#", 5*time.Second)

	healthyCapture := h.captureJSON()
	healthy := h.jsonPane(healthyCapture, "pane-2")

	tests := []struct {
		name string
		zoom func()
	}{
		{
			name: "zoom",
			zoom: func() {
				gen := h.generation()
				h.runCmd("zoom", "pane-2")
				h.waitLayout(gen)
			},
		},
		{
			name: "unzoom",
			zoom: func() {
				gen := h.generation()
				h.runCmd("zoom", "pane-2")
				h.waitLayout(gen)
				gen = h.generation()
				h.runCmd("zoom", "pane-2")
				h.waitLayout(gen)
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Not parallel: these subtests share a single harness and mutate its layout.
			// Simulate stale client-side cursor state for the active pane before zoom transition.
			h.client.renderer.HandlePaneOutput(2, []byte("\033[1;24H"))

			var before proto.CapturePane
			if err := json.Unmarshal([]byte(h.client.renderer.CapturePaneJSON(2, nil)), &before); err != nil {
				t.Fatalf("unmarshal pane-2 before %s: %v", tt.name, err)
			}
			if got := before.Cursor.Col; got != 23 {
				t.Fatalf("precondition failed before %s: pane-2 cursor col = %d, want 23", tt.name, got)
			}

			tt.zoom()

			afterCapture := h.captureJSON()
			after := h.jsonPane(afterCapture, "pane-2")
			if got, want := strings.TrimLeft(lastNonEmptyContentLine(after.Content), " "), strings.TrimLeft(lastNonEmptyContentLine(healthy.Content), " "); got != want {
				t.Fatalf("pane-2 prompt after %s = %q, want %q", tt.name, got, want)
			}
			if got, want := after.Cursor.Col, healthy.Cursor.Col; got != want {
				t.Fatalf("pane-2 cursor col after %s = %d, want %d", tt.name, got, want)
			}
		})
	}
}

func lastNonEmptyContentLine(lines []string) string {
	for i := len(lines) - 1; i >= 0; i-- {
		if strings.TrimSpace(lines[i]) != "" {
			return lines[i]
		}
	}
	return ""
}

func waitForLastNonEmptyPaneLine(t *testing.T, h *ServerHarness, pane, want string, timeout time.Duration) {
	t.Helper()

	deadline := time.Now().Add(timeout)
	ticker := time.NewTicker(25 * time.Millisecond)
	defer ticker.Stop()
	for time.Now().Before(deadline) {
		capture := h.captureJSON()
		for _, p := range capture.Panes {
			if p.Name != pane {
				continue
			}
			if strings.TrimSpace(lastNonEmptyContentLine(p.Content)) == want {
				return
			}
			break
		}
		<-ticker.C
	}

	t.Fatalf("pane %s last non-empty line did not become %q within %v", pane, want, timeout)
}

func TestZoomRedrawsAltScreenPaneAtExpandedSize(t *testing.T) {
	t.Parallel()
	h := newServerHarness(t)

	h.splitH()

	tmpDir := t.TempDir()
	logPath := filepath.Join(tmpDir, "zoom-redraw.log")
	scriptPath := filepath.Join(tmpDir, "zoom-redraw.sh")
	script := fmt.Sprintf(`#!/usr/bin/env python3
import os
import signal
import sys
import threading
import time

log_file = %q
draw_count = 0

sys.stdout.write('\033[?1049h')
sys.stdout.flush()

def draw(*_args):
    global draw_count
    draw_count += 1
    size = os.get_terminal_size()
    size_marker = f"DRAW {draw_count} SIZE {size.columns}x{size.lines}"
    bottom_marker = f"BOTTOM {size.columns}x{size.lines}"
    with open(log_file, "a", encoding="utf-8") as fh:
        fh.write(size_marker + "\n")
    sys.stdout.write('\033[2J\033[H' + size_marker + '\n')
    sys.stdout.write(f'\033[{size.lines};1H{bottom_marker}')
    sys.stdout.flush()

signal.signal(signal.SIGWINCH, draw)
draw()
threading.Timer(0.2, lambda: os.kill(os.getpid(), signal.SIGWINCH)).start()

while True:
    time.sleep(60)
`, logPath)
	if err := os.WriteFile(scriptPath, []byte(script), 0755); err != nil {
		t.Fatalf("write alt-screen zoom script: %v", err)
	}

	h.sendKeys("pane-1", scriptPath, "Enter")
	h.waitForTimeout("pane-1", "DRAW 2 SIZE ", "10s")

	gen := h.generation()
	output := h.runCmd("zoom", "pane-1")
	if !strings.Contains(output, "Zoomed") {
		t.Fatalf("zoom should confirm, got:\n%s", output)
	}
	h.waitLayout(gen)

	capture := h.captureJSON()
	pane := h.jsonPane(capture, "pane-1")
	if pane.Position == nil {
		t.Fatal("pane-1 position missing after zoom")
	}
	wantRows := pane.Position.Height - 1
	wantSize := fmt.Sprintf("SIZE %dx%d", pane.Position.Width, wantRows)
	wantBottom := fmt.Sprintf("BOTTOM %dx%d", pane.Position.Width, wantRows)

	if _, ok := h.waitForCaptureJSON(func(c proto.CaptureJSON) bool {
		for _, p := range c.Panes {
			if p.Name != "pane-1" {
				continue
			}
			if len(p.Content) < wantRows {
				return false
			}
			return strings.Contains(p.Content[0], wantSize) && p.Content[wantRows-1] == wantBottom
		}
		return false
	}, 5*time.Second); !ok {
		logData, _ := os.ReadFile(logPath)
		t.Fatalf(
			"zoomed alt-screen pane did not redraw to expanded size %s / %s\nlog:\n%s\ncapture:\n%s",
			wantSize,
			wantBottom,
			logData,
			h.capture(),
		)
	}
}

func TestZoomFirstResizeSignalRedrawsAtExpandedWidth(t *testing.T) {
	t.Parallel()
	h := newServerHarness(t)

	h.splitV()

	tmpDir := t.TempDir()
	logPath := filepath.Join(tmpDir, "zoom-first-resize.log")
	scriptPath := filepath.Join(tmpDir, "zoom-first-resize.sh")
	script := fmt.Sprintf(`#!/usr/bin/env python3
import os
import signal
import sys
import time

log_file = %q
resize_requested = False

sys.stdout.write('\033[?1049h')
sys.stdout.flush()

def record(marker):
    with open(log_file, "a", encoding="utf-8") as fh:
        fh.write(marker + "\n")

def draw():
    size = os.get_terminal_size()
    size_marker = f"SIZE {size.columns}x{size.lines}"
    bottom_marker = f"BOTTOM {size.columns}x{size.lines}"
    record(size_marker)
    sys.stdout.write('\033[2J\033[H' + size_marker + '\n')
    sys.stdout.write(f'\033[{size.lines};1H{bottom_marker}')
    sys.stdout.flush()

def on_resize(*_args):
    global resize_requested
    resize_requested = True

signal.signal(signal.SIGWINCH, on_resize)
size = os.get_terminal_size()
ready = f"READY {size.columns}x{size.lines}"
record(ready)
sys.stdout.write(ready)
sys.stdout.flush()

while True:
    if resize_requested:
        resize_requested = False
        draw()
    time.sleep(0.05)
`, logPath)
	if err := os.WriteFile(scriptPath, []byte(script), 0755); err != nil {
		t.Fatalf("write one-shot zoom script: %v", err)
	}

	h.sendKeys("pane-1", scriptPath, "Enter")
	h.waitForTimeout("pane-1", "READY ", "10s")

	gen := h.generation()
	output := h.runCmd("zoom", "pane-1")
	if !strings.Contains(output, "Zoomed") {
		t.Fatalf("zoom should confirm, got:\n%s", output)
	}
	h.waitLayout(gen)

	capture := h.captureJSON()
	pane := h.jsonPane(capture, "pane-1")
	if pane.Position == nil {
		t.Fatal("pane-1 position missing after zoom")
	}
	wantRows := pane.Position.Height - 1
	wantSize := fmt.Sprintf("SIZE %dx%d", pane.Position.Width, wantRows)
	wantBottom := fmt.Sprintf("BOTTOM %dx%d", pane.Position.Width, wantRows)

	if _, ok := h.waitForCaptureJSON(func(c proto.CaptureJSON) bool {
		for _, p := range c.Panes {
			if p.Name != "pane-1" {
				continue
			}
			if len(p.Content) < wantRows {
				return false
			}
			return strings.Contains(p.Content[0], wantSize) && p.Content[wantRows-1] == wantBottom
		}
		return false
	}, 5*time.Second); !ok {
		logData, _ := os.ReadFile(logPath)
		t.Fatalf(
			"zoomed pane did not redraw to expanded width on first resize signal %s / %s\nlog:\n%s\ncapture:\n%s",
			wantSize,
			wantBottom,
			logData,
			h.capture(),
		)
	}
}

func TestZoomedPaneReattachUsesZoomWidthOnSecondClient(t *testing.T) {
	t.Parallel()

	h := newServerHarnessPersistent(t)
	h.splitV()

	gen := h.generation()
	output := h.runCmd("zoom", "pane-2")
	if !strings.Contains(output, "Zoomed") {
		t.Fatalf("zoom should confirm, got:\n%s", output)
	}
	h.waitLayout(gen)

	const wideLine = "LAB352-01234567890123456789012345678901234567890123456789012345"
	h.sendKeys("pane-2", "clear; printf '%s\\n' '"+wideLine+"'", "Enter")
	h.waitIdle("pane-2")
	if _, ok := h.waitForCaptureJSON(func(c proto.CaptureJSON) bool {
		for _, p := range c.Panes {
			if p.Name != "pane-2" || len(p.Content) == 0 {
				continue
			}
			return p.Content[0] == wideLine
		}
		return false
	}, 5*time.Second); !ok {
		t.Fatalf("first client never settled on zoomed replay content %q\ncapture:\n%s", wideLine, h.capture())
	}

	healthy := h.captureJSON()
	healthyPane := h.jsonPane(healthy, "pane-2")
	if got := healthyPane.Content[0]; got != wideLine {
		t.Fatalf("first client pane-2 first line = %q, want %q", got, wideLine)
	}
	if healthyPane.Position == nil {
		t.Fatal("first client pane-2 position missing")
	}
	if got := healthyPane.Position.Width; got != 80 {
		t.Fatalf("first client zoomed pane width = %d, want 80", got)
	}

	h.client.close()
	h.client = nil

	client := newPTYClientHarnessWithReadyOutput(t, h, "[pane-2]")
	secondScreen := client.screen(80, 24)
	if !strings.Contains(secondScreen, wideLine) {
		t.Fatalf("second client did not preserve zoom width for replayed content %q\nscreen:\n%s", wideLine, secondScreen)
	}
}

// ---------------------------------------------------------------------------
// Keybinding tests — AmuxHarness (client for prefix key processing)
// ---------------------------------------------------------------------------

func TestZoomKeybinding(t *testing.T) {
	t.Parallel()
	h := newAmuxHarness(t)

	h.splitH()

	// Focus pane-1 via Ctrl-a k
	gen := h.generation()
	h.sendKeys("C-a", "k")
	h.waitLayout(gen)

	// Zoom via Ctrl-a z
	gen = h.generation()
	h.sendKeys("C-a", "z")
	h.waitLayout(gen)

	h.assertScreen("Ctrl-a z should zoom the active pane", func(s string) bool {
		return strings.Contains(s, "[pane-1]") && !strings.Contains(s, "[pane-2]")
	})

	// Unzoom via Ctrl-a z
	gen = h.generation()
	h.sendKeys("C-a", "z")
	h.waitLayout(gen)

	h.assertScreen("Ctrl-a z should toggle unzoom", func(s string) bool {
		return strings.Contains(s, "[pane-1]") && strings.Contains(s, "[pane-2]")
	})
}

func TestZoomSplitKeepsZoomAndFocus(t *testing.T) {
	t.Parallel()
	h := newAmuxHarness(t)

	h.splitH()
	if capture, ok := h.waitForCaptureJSON(func(capture proto.CaptureJSON) bool {
		return len(capture.Panes) == 2
	}, 3*time.Second); !ok {
		t.Fatalf("initial split never settled on a 2-pane capture.\nCapture:\n%s\nOuter:\n%s", h.runCmd("capture", "--format", "json"), h.captureOuter())
	} else {
		h.jsonPane(capture, "pane-2")
	}

	h.runCmd("zoom", "pane-1")
	if _, ok := h.waitForCaptureJSON(func(capture proto.CaptureJSON) bool {
		return captureHasActiveZoomedPane(capture, "pane-1")
	}, 3*time.Second); !ok {
		t.Fatalf("pane-1 never settled into active zoomed state.\nCapture:\n%s\nOuter:\n%s", h.runCmd("capture", "--format", "json"), h.captureOuter())
	}
	h.assertScreen("pane-1 zoomed before split", func(s string) bool {
		return strings.Contains(s, "[pane-1]") && !strings.Contains(s, "[pane-2]")
	})

	// Split while zoomed should keep the active pane zoomed and create the new pane off-screen until unzoom.
	gen := h.generation()
	h.sendKeys("C-a", "-")
	h.waitLayout(gen)

	h.assertScreen("split while zoomed should keep only pane-1 visible", func(s string) bool {
		return strings.Contains(s, "[pane-1]") && !strings.Contains(s, "[pane-2]") &&
			!strings.Contains(s, "[pane-3]")
	})

	p3, ok := h.waitForPaneCaptureJSON("pane-3", 3*time.Second)
	if !ok {
		t.Fatalf("zoomed split never surfaced pane-3 in direct capture.\nCapture:\n%s\nPane-3:\n%s\nOuter:\n%s", h.runCmd("capture", "--format", "json"), h.runCmd("capture", "--format", "json", "pane-3"), h.captureOuter())
	}
	if p3.Name != "pane-3" {
		t.Fatalf("pane-3 direct capture resolved unexpected pane %q", p3.Name)
	}

	capture := h.captureJSON()
	p1 := h.jsonPane(capture, "pane-1")
	if !p1.Active || !p1.Zoomed {
		t.Fatalf("pane-1 state after split = active:%v zoomed:%v, want true/true", p1.Active, p1.Zoomed)
	}
	listOut := h.runCmd("list")
	if !strings.Contains(listOut, "pane-3") {
		t.Fatalf("list should include pane-3 after zoomed split, got:\n%s", listOut)
	}

	h.runCmd("zoom", "pane-1")
	h.assertScreen("unzoom should reveal the split pane", func(s string) bool {
		return strings.Contains(s, "[pane-1]") && strings.Contains(s, "[pane-2]") &&
			strings.Contains(s, "[pane-3]")
	})
}

func TestZoomAutoUnzoomOnFocus(t *testing.T) {
	t.Parallel()
	h := newAmuxHarness(t)

	h.splitH()

	// Zoom via Ctrl-a z (active pane is pane-2 after split)
	gen := h.generation()
	h.sendKeys("C-a", "z")
	h.waitLayout(gen)

	h.assertScreen("pane-2 zoomed before focus change", func(s string) bool {
		return strings.Contains(s, "[pane-2]") && !strings.Contains(s, "[pane-1]")
	})

	// Focus previous pane should auto-unzoom
	gen = h.generation()
	h.sendKeys("C-a", "k")
	h.waitLayout(gen)

	if !h.waitForFunc(func(s string) bool {
		return strings.Contains(s, "[pane-1]") && strings.Contains(s, "[pane-2]")
	}, 3*time.Second) {
		screen := h.capture()
		t.Fatalf("focus while zoomed should auto-unzoom\nScreen:\n%s", screen)
	}
}
