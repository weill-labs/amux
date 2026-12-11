package client

import (
	"fmt"
	"testing"
	"time"
)

// unfocusedFrameTimes runs the loop for span, streaming to pane 2 every
// streamEvery, and returns when frames composed the unfocused panes,
// relative to the start.
func unfocusedFrameTimes(d *renderLoopDriver, span, streamEvery time.Duration, keyAt func(time.Duration) bool) []time.Duration {
	start := d.clock.Now()
	var times []time.Duration
	last := d.state.lastUnfocusedRender
	line := 0
	for at := streamEvery; at <= span; at += streamEvery {
		d.advanceTo(start.Add(at))
		if keyAt(at) {
			d.cr.MarkLocalInput()
		}
		line++
		d.paneOutput(2, fmt.Sprintf("line %d\r\n", line))
		if d.state.lastUnfocusedRender != last {
			last = d.state.lastUnfocusedRender
			times = append(times, last.Sub(start))
		}
	}
	return times
}

func minGap(times []time.Duration) time.Duration {
	gap := time.Duration(-1)
	for i := 1; i < len(times); i++ {
		if d := times[i] - times[i-1]; gap < 0 || d < gap {
			gap = d
		}
	}
	return gap
}

func TestRenderLoopCapsUnfocusedFramesOnlyWhileTyping(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		keyAt      func(time.Duration) bool
		wantMinGap time.Duration
		wantFrames int
	}{
		{
			name:       "typing caps unfocused panes at 20fps",
			keyAt:      func(at time.Duration) bool { return (at-4*time.Millisecond)%(40*time.Millisecond) == 0 },
			wantMinGap: 50 * time.Millisecond,
			wantFrames: 6, // 300ms at 20fps
		},
		{
			name:       "no typing keeps the 16ms limit",
			keyAt:      func(time.Duration) bool { return false },
			wantMinGap: 16 * time.Millisecond,
			wantFrames: 17, // 300ms at the 16ms limit
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			d := newEchoTestDriver(t)
			times := unfocusedFrameTimes(d, 300*time.Millisecond, 4*time.Millisecond, tt.keyAt)
			if gap := minGap(times); gap < tt.wantMinGap {
				t.Fatalf("unfocused frames %v: closest two %v apart, want at least %v", times, gap, tt.wantMinGap)
			}
			if len(times) < tt.wantFrames {
				t.Fatalf("unfocused frames in 300ms = %d (%v), want at least %d", len(times), times, tt.wantFrames)
			}
		})
	}
}

func TestRenderLoopBackgroundCapLiftsAfterTypingWindow(t *testing.T) {
	t.Parallel()

	d := newEchoTestDriver(t)
	d.cr.MarkLocalInput()
	// One keystroke at the start: the cap holds for the 500ms typing window,
	// then the stream returns to the 16ms limit.
	times := unfocusedFrameTimes(d, 800*time.Millisecond, 4*time.Millisecond, func(time.Duration) bool { return false })
	var during, after []time.Duration
	for _, at := range times {
		if at <= 500*time.Millisecond {
			during = append(during, at)
		} else if at > 560*time.Millisecond {
			after = append(after, at)
		}
	}
	if gap := minGap(during); gap < 50*time.Millisecond {
		t.Fatalf("unfocused frames in the typing window %v: closest two %v apart, want at least 50ms", during, gap)
	}
	if gap := minGap(after); gap < 0 || gap > 20*time.Millisecond {
		t.Fatalf("unfocused frames after the typing window %v: closest two %v apart, want the 16ms limit", after, gap)
	}
}

func TestRenderLoopFocusedPaneKeepsFrameRateWhileTyping(t *testing.T) {
	t.Parallel()

	d := newEchoTestDriver(t)
	start := d.clock.Now()
	d.cr.MarkLocalInput()

	// 100ms after the keystroke (past the 40ms echo window, inside the
	// 500ms typing window) the focused pane prints command output while
	// pane 2 streams. Each focused write must be drawn within the 16ms
	// frame limit; the unfocused pane still waits for its 50ms turn.
	d.advanceTo(start.Add(100 * time.Millisecond))
	for i := range 20 {
		d.paneOutput(2, fmt.Sprintf("stream %d\r\n", i))
		d.paneOutput(1, fmt.Sprintf("output %d\r\n", i))
		wroteAt := d.clock.Now()
		d.advance(16 * time.Millisecond)
		if _, dirty := d.cr.loadState().ui.dirtyPanes[1]; dirty {
			t.Fatalf("focused pane output at %v not drawn within 16ms", wroteAt.Sub(start))
		}
	}
	focusedOnly := 0
	for _, sample := range d.cr.frameStats.snapshot().samples {
		if sample.lane == frameLaneBackground && sample.panesComposited == 1 {
			focusedOnly++
		}
	}
	if focusedOnly == 0 {
		t.Fatal("no frame composed the focused pane alone while the unfocused pane waited")
	}
}

func TestRenderLoopFullRedrawIgnoresBackgroundCap(t *testing.T) {
	t.Parallel()

	d := newEchoTestDriver(t)
	start := d.clock.Now()
	d.cr.MarkLocalInput()
	d.advance(20 * time.Millisecond)
	d.paneOutput(2, "first\r\n") // the unfocused pane is drawn at 20ms
	if got := d.state.lastUnfocusedRender.Sub(start); got != 20*time.Millisecond {
		t.Fatalf("unfocused pane drawn at %v, want 20ms", got)
	}

	// At 45ms its next turn (70ms) has not come, but a pending full redraw
	// is drawn at the frame limit anyway.
	d.advance(25 * time.Millisecond)
	d.cr.RequestFullRedraw()
	d.paneOutput(2, "second\r\n")
	if d.cr.IsDirty() {
		t.Fatal("full redraw while typing left panes dirty, want everything drawn at the frame limit")
	}
	if got := d.state.lastUnfocusedRender.Sub(start); got != 45*time.Millisecond {
		t.Fatalf("unfocused pane drawn at %v, want 45ms with the full redraw", got)
	}
}
