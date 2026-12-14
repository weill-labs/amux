package test

import (
	"testing"
	"time"

	"github.com/weill-labs/amux/internal/proto"
)

func TestRepeatResize(t *testing.T) {
	t.Parallel()
	h := newAmuxHarness(t, "AMUX_REPEAT_TIMEOUT=30s")

	// Split vertically: [pane-1 | pane-2]
	h.splitV()

	// Focus left pane
	gen := h.generation()
	h.sendKeys("C-a", "h")
	h.waitLayout(gen)

	initialBorder := h.captureVerticalBorderCol()
	if initialBorder < 0 {
		t.Fatalf("no vertical border found.\nScreen:\n%s", h.capture())
	}

	// Press Prefix+L once, then L twice more WITHOUT prefix (repeat mode).
	// Use waitLayout between presses for deterministic synchronization.
	gen = h.generation()
	h.sendKeys("C-a", "L")
	h.waitLayout(gen)

	gen = h.generation()
	h.sendKeys("L")
	h.waitLayout(gen)

	gen = h.generation()
	h.sendKeys("L")
	h.waitLayout(gen)

	newBorder := h.captureVerticalBorderCol()
	if newBorder < 0 {
		t.Fatalf("no vertical border found after repeat resize.\nScreen:\n%s", h.capture())
	}

	// Should have moved by ~6 cells (3 presses × 2 cells each)
	moved := newBorder - initialBorder
	if moved < 4 {
		t.Errorf("expected border to move at least 4 cells with repeated L, moved %d (was %d, now %d).\nScreen:\n%s",
			moved, initialBorder, newBorder, h.capture())
	}
}

func TestRepeatFocus(t *testing.T) {
	t.Parallel()
	h := newAmuxHarness(t, "AMUX_REPEAT_TIMEOUT=30s")

	// Create 3 panes: [pane-1 | pane-2 | pane-3]
	h.splitV()
	h.splitV()

	// Focus is on pane-3 (rightmost). Press Prefix+h then h again without prefix.
	// Should end up on pane-1 (two moves left).
	gen := h.generation()
	h.sendKeys("C-a", "h")
	h.waitLayout(gen)

	gen = h.generation()
	h.sendKeys("h")
	h.waitLayout(gen)

	if !h.waitForActive("pane-1", 3*time.Second) {
		t.Errorf("expected pane-1 active after repeated h.\nScreen:\n%s", h.capture())
	}
}

func TestRepeatCrossKey(t *testing.T) {
	t.Parallel()
	h := newAmuxHarness(t, "AMUX_REPEAT_TIMEOUT=30s")

	// Create 3 panes: [pane-1 | pane-2 | pane-3]
	h.splitV()
	h.splitV()

	// Focus is on pane-3. Press Prefix+h (focus left to pane-2),
	// then l without prefix (focus right back to pane-3).
	// Tests that repeat mode accepts any repeatable key, not just the original.
	gen := h.generation()
	h.sendKeys("C-a", "h")
	h.waitLayout(gen)

	gen = h.generation()
	h.sendKeys("l")
	h.waitLayout(gen)

	if !h.waitForActive("pane-3", 3*time.Second) {
		t.Errorf("expected pane-3 active after h then l (cross-key repeat).\nScreen:\n%s", h.capture())
	}
}

func TestRepeatExpiresAfterTimeout(t *testing.T) {
	t.Parallel()
	// A 100ms repeat window instead of the 500ms default, so the test waits
	// 300ms for it to lapse rather than 700ms. A shorter window can only make
	// the expiry this test checks more certain.
	h := newAmuxHarness(t, "AMUX_REPEAT_TIMEOUT=100ms")

	// Split: [pane-1 | pane-2]
	h.splitV()

	// Focus left pane
	gen := h.generation()
	h.sendKeys("C-a", "h")
	h.waitLayout(gen)

	initialBorder := h.captureVerticalBorderCol()
	if initialBorder < 0 {
		t.Fatalf("no vertical border found.\nScreen:\n%s", h.capture())
	}

	// Press Prefix+L, then wait longer than the repeat timeout, then press L
	gen = h.generation()
	h.sendKeys("C-a", "L")
	h.waitLayout(gen)
	uiGen := h.uiGen()
	h.waitDuration(300 * time.Millisecond)
	// This L should be typed into the shell (repeat expired), not trigger resize
	h.sendKeys("L")
	h.waitUIAfter(proto.UIEventInputIdle, uiGen, 3*time.Second)

	newBorder := h.captureVerticalBorderCol()
	if newBorder < 0 {
		t.Fatalf("no vertical border found after timeout.\nScreen:\n%s", h.capture())
	}
	// Should have moved only 2 cells (one resize), not 4
	moved := newBorder - initialBorder
	if moved > 3 {
		t.Errorf("expected border to move ~2 cells (repeat should have expired), moved %d.\nScreen:\n%s",
			moved, h.capture())
	}
}
