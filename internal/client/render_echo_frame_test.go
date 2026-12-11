package client

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/weill-labs/amux/internal/vt"
)

// newEchoTestDriver returns a render loop on the two-pane layout (pane 1
// active) with its layout frame drawn at virtual time zero.
func newEchoTestDriver(t *testing.T) *renderLoopDriver {
	t.Helper()
	cr := NewClientRenderer(80, 24)
	t.Cleanup(cr.renderer.Close)
	cr.renderFrameInterval = 16 * time.Millisecond
	cr.renderPriorityWindow = 40 * time.Millisecond
	d := newRenderLoopDriver(t, cr)
	d.deliver(&RenderMsg{Typ: RenderMsgLayout, Layout: twoPane80x23()})
	return d
}

func (d *renderLoopDriver) lastSample() clientFrameSample {
	samples := d.cr.frameStats.snapshot().samples
	return samples[len(samples)-1]
}

func TestRenderLoopEchoFrameExcludesBackgroundDirtyPanes(t *testing.T) {
	t.Parallel()

	d := newEchoTestDriver(t)

	// Background output 1ms after the layout frame waits for the 16ms limit.
	d.advance(time.Millisecond)
	d.paneOutput(2, "BGPAYLOAD")
	framesBefore := len(d.frames)

	// A keystroke's echo is drawn at once, without the background repaint.
	d.cr.MarkLocalInput()
	d.paneOutput(1, "E")
	if got := len(d.frames) - framesBefore; got != 1 {
		t.Fatalf("frames written for the echo = %d, want 1", got)
	}
	echo := d.frames[len(d.frames)-1]
	if !strings.Contains(echo, "E") || strings.Contains(echo, "BGPAYLOAD") {
		t.Fatalf("echo frame = %q, want the echo and not the background pane's output", echo)
	}
	if sample := d.lastSample(); sample.lane != frameLaneEcho || sample.panesComposited != 1 {
		t.Fatalf("echo frame lane %v composited %d panes, want echo and 1", sample.lane, sample.panesComposited)
	}

	// The background pane still gets its own frame at the frame limit.
	d.advance(14 * time.Millisecond)
	if got := len(d.frames) - framesBefore; got != 1 {
		t.Fatalf("frames 15ms after the layout frame = %d, want only the echo", got)
	}
	d.advance(time.Millisecond)
	if got := len(d.frames) - framesBefore; got != 2 {
		t.Fatalf("frames 16ms after the layout frame = %d, want the echo and a background frame", got)
	}
	if background := d.frames[len(d.frames)-1]; !strings.Contains(background, "BGPAYLOAD") {
		t.Fatalf("background frame = %q, want the background pane's output", background)
	}
	if sample := d.lastSample(); sample.lane != frameLaneBackground {
		t.Fatalf("last frame lane = %v, want background", sample.lane)
	}
}

func TestRenderLoopBackgroundRendersDuringContinuousTyping(t *testing.T) {
	t.Parallel()

	d := newEchoTestDriver(t)

	// Type and stream every 5ms for 400ms: echo frames must not starve the
	// background pane.
	var lastMarker string
	for i := range 80 {
		d.advance(5 * time.Millisecond)
		lastMarker = fmt.Sprintf("BG%03d", i)
		d.paneOutput(2, lastMarker+"\r\n")
		d.cr.MarkLocalInput()
		d.paneOutput(1, string(rune('a'+i%26)))
	}
	// The background pane's last frame comes at its next 50ms turn.
	d.advance(d.state.backgroundInterval)

	background := 0
	for _, lane := range d.lanes() {
		if lane == frameLaneBackground {
			background++
		}
	}
	// While typing, the background pane is capped at 20fps: 8 frames in
	// 400ms.
	if background < 7 {
		t.Fatalf("background frames over 400ms of typing = %d, want at least 7 (20fps cap)", background)
	}
	// Frames only carry changed cells, so check the screen they build.
	outer := vt.NewEmulator(80, 24)
	t.Cleanup(func() { _ = outer.Close() })
	_, _ = outer.WriteString(strings.Join(d.frames, ""))
	if screen := emulatorText(outer, 80, 24); !strings.Contains(screen, lastMarker) {
		t.Fatalf("background pane's last output %q is not on the outer screen:\n%s", lastMarker, screen)
	}
	if d.cr.IsDirty() {
		t.Fatal("render loop still dirty after the typing stopped")
	}
}

func TestRenderLoopEchoFrameComposesEverythingOnPendingFullRedraw(t *testing.T) {
	t.Parallel()

	d := newEchoTestDriver(t)
	d.advance(time.Millisecond)
	d.paneOutput(2, "BGPAYLOAD")
	d.cr.RequestFullRedraw()

	d.cr.MarkLocalInput()
	d.paneOutput(1, "E")

	if sample := d.lastSample(); sample.lane != frameLaneEcho || sample.panesComposited != 2 {
		t.Fatalf("echo frame lane %v composited %d panes, want echo and 2 (full redraw)", sample.lane, sample.panesComposited)
	}
	if !strings.Contains(d.frames[len(d.frames)-1], "BGPAYLOAD") {
		t.Fatal("full-redraw echo frame left out the background pane's output")
	}
	if d.cr.IsDirty() || d.state.renderTimer != nil {
		t.Fatalf("after a full echo frame: dirty %v, timer pending %v; want neither", d.cr.IsDirty(), d.state.renderTimer != nil)
	}
}

func TestRenderLoopEchoFrameStopsTimerWithNothingLeft(t *testing.T) {
	t.Parallel()

	d := newEchoTestDriver(t)

	// Active-pane output before any typing is scheduled, not prioritized.
	d.advance(time.Millisecond)
	d.paneOutput(1, "prompt$ ")
	if d.state.renderTimer == nil {
		t.Fatal("unprioritized output did not schedule a frame")
	}

	// The echo frame draws the active pane, leaving nothing for the timer.
	d.cr.MarkLocalInput()
	d.paneOutput(1, "E")
	if d.cr.IsDirty() {
		t.Fatal("still dirty after the echo frame drew the only dirty pane")
	}
	if d.state.renderTimer != nil {
		t.Fatal("scheduled frame still pending with nothing left to draw")
	}
}
