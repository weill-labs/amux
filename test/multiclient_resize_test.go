package test

import (
	"strings"
	"testing"

	"github.com/weill-labs/amux/internal/proto"
	"github.com/weill-labs/amux/internal/server"
)

// attachClient attaches a new headless client to the harness's session.
func (h *ServerHarness) attachClient(cols, rows int) *headlessClient {
	h.tb.Helper()
	sockPath := server.SocketPath(h.session)
	hc, err := newHeadlessClient(sockPath, h.session, cols, rows)
	if err != nil {
		h.tb.Fatalf("attaching %dx%d client: %v", cols, rows, err)
	}
	return hc
}

// assertSessionSize verifies the session's size, read from a server-side
// capture. It attaches nothing: attaching a client to look would make that
// client the latest attach and so the size owner, and the check would pass
// whatever the size had been.
func (h *ServerHarness) assertSessionSize(cols, rows int) {
	h.tb.Helper()
	capture := h.captureJSON()
	if capture.Width != cols || capture.Height != rows {
		h.tb.Errorf("session size: got %dx%d, want %dx%d", capture.Width, capture.Height, cols, rows)
	}
}

func TestMultiClientLatestAttachWins(t *testing.T) {
	t.Parallel()
	h := newServerHarness(t) // 80×24

	// Attach a second, smaller client (60×20) and wait for the layout
	// broadcast its attach triggers.
	gen := h.generation()
	small := h.attachClient(60, 20)
	h.waitLayout(gen)

	// Layout should follow the newly attached client.
	h.assertSessionSize(60, 20)
	assertCaptureConsistent(t, h.captureJSON())

	// Disconnect the small client — removeClient broadcasts layout.
	gen = h.generation()
	small.close()
	h.waitLayout(gen)

	h.assertSessionSize(80, 24)
	assertCaptureConsistent(t, h.captureJSON())
}

func TestMultiClientExpandOnLarger(t *testing.T) {
	t.Parallel()
	h := newServerHarness(t) // 80×24

	// Attach a second, larger client (120×40) and wait for the layout
	// broadcast its attach triggers.
	gen := h.generation()
	large := h.attachClient(120, 40)
	h.waitLayout(gen)

	// The session should expand to the larger client's 120×40.
	h.assertSessionSize(120, 40)
	assertCaptureConsistent(t, h.captureJSON())

	// Disconnect the large client — the session should shrink back to 80×24.
	gen = h.generation()
	large.close()
	h.waitLayout(gen)

	h.assertSessionSize(80, 24)
	assertCaptureConsistent(t, h.captureJSON())
}

func TestMultiClientSmallClientSeesAllPanes(t *testing.T) {
	t.Parallel()
	h := newServerHarness(t) // 80×24

	// Split so there are two panes side by side.
	h.splitV()

	// Attach a second, smaller client (40×12).
	small := h.attachClient(40, 12)
	defer small.close()

	// The small client's renderer rescales the layout proportionally.
	// Both panes should be visible in the capture.
	text := small.capture()
	if !strings.Contains(text, "pane-1") {
		t.Errorf("small client should see pane-1\ncapture:\n%s", text)
	}
	if !strings.Contains(text, "pane-2") {
		t.Errorf("small client should see pane-2\ncapture:\n%s", text)
	}
	assertCaptureConsistent(t, h.captureJSON())
}

func TestMultiClientResizeRecalculates(t *testing.T) {
	t.Parallel()
	h := newServerHarness(t) // 80×24

	// Attach a second, larger client (120×40).
	gen := h.generation()
	large := h.attachClient(120, 40)
	h.waitLayout(gen)

	// Send a resize from the primary (80×24) client, shrinking it to 70×20.
	// The client with the latest activity should now own the session size.
	gen = h.generation()
	h.client.resize(70, 20)
	h.waitLayout(gen)

	h.assertSessionSize(70, 20)
	assertCaptureConsistent(t, h.captureJSON())

	large.close()
}

func TestMultiClientLatestClientShrinkRecalculates(t *testing.T) {
	t.Parallel()
	h := newServerHarness(t) // 80x24

	large := h.attachClient(120, 40)
	defer large.close()

	gen := h.generation()
	large.resize(70, 20)
	h.waitLayout(gen)

	h.assertSessionSize(70, 20)
	assertCaptureConsistent(t, h.captureJSON())
}

func TestMultiClientFocusTransfersSizeOwnership(t *testing.T) {
	t.Parallel()
	h := newServerHarness(t) // 80x24

	gen := h.generation()
	large := h.attachClient(120, 40)
	defer large.close()
	h.waitLayout(gen)
	h.assertSessionSize(120, 40)

	gen = h.generation()
	h.client.sendUIEvent(proto.UIEventClientFocusGained)
	h.waitLayout(gen)
	h.assertSessionSize(80, 24)
	assertCaptureConsistent(t, h.captureJSON())

	gen = h.generation()
	large.sendUIEvent(proto.UIEventClientFocusGained)
	h.waitLayout(gen)
	h.assertSessionSize(120, 40)
	assertCaptureConsistent(t, h.captureJSON())
}
