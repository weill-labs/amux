package client

import (
	"strings"
	"testing"
)

// Copy-mode changes must repaint their pane even when another pane has
// pending output that keeps the frame on the dirty-pane fast path.
func TestRenderDiffPaintsCopyModeChangesWithPendingPaneOutput(t *testing.T) {
	t.Parallel()

	newRenderer := func(t *testing.T) *ClientRenderer {
		t.Helper()
		cr := NewClientRenderer(80, 24)
		cr.HandleLayout(twoPane80x23())
		cr.HandlePaneOutput(1, []byte("one\r\ntwo\r\nthree"))
		cr.RenderDiff()
		return cr
	}

	t.Run("enter", func(t *testing.T) {
		t.Parallel()
		cr := newRenderer(t)
		cr.HandlePaneOutput(2, []byte("x"))
		cr.EnterCopyMode(1)
		cr.RenderDiff()
		if got := cr.CaptureDisplay(); !strings.Contains(got, "[copy]") {
			t.Fatalf("display after entering copy mode lacks [copy]:\n%s", got)
		}
	})

	t.Run("exit", func(t *testing.T) {
		t.Parallel()
		cr := newRenderer(t)
		cr.EnterCopyMode(1)
		cr.RenderDiff()
		cr.HandlePaneOutput(2, []byte("x"))
		cr.ExitCopyMode(1)
		cr.RenderDiff()
		if got := cr.CaptureDisplay(); strings.Contains(got, "[copy]") {
			t.Fatalf("display after exiting copy mode still shows [copy]:\n%s", got)
		}
	})

	t.Run("cursor", func(t *testing.T) {
		t.Parallel()
		cr := newRenderer(t)
		cr.EnterCopyMode(1)
		cr.RenderDiff()
		cr.HandlePaneOutput(2, []byte("x"))
		cr.CopyModeSetCursor(1, 0, 0)
		if _, ok := cr.loadState().ui.dirtyPanes[1]; !ok {
			t.Fatal("copy-mode cursor move did not mark pane 1 dirty")
		}
	})

	t.Run("keyboard input", func(t *testing.T) {
		t.Parallel()
		cr := newRenderer(t)
		cr.EnterCopyMode(1)
		cr.RenderDiff()
		cr.HandlePaneOutput(2, []byte("x"))
		cr.handleActiveCopyModeInput([]byte("k"))
		if _, ok := cr.loadState().ui.dirtyPanes[1]; !ok {
			t.Fatal("copy-mode key did not mark pane 1 dirty")
		}
	})

	t.Run("stays on the dirty-pane path", func(t *testing.T) {
		t.Parallel()
		cr := newRenderer(t)
		cr.HandlePaneOutput(2, []byte("x"))
		cr.EnterCopyMode(1)
		if cr.loadState().ui.fullRedraw {
			t.Fatal("copy-mode change requested a full redraw")
		}
	})
}
