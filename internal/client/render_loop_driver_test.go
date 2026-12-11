package client

import (
	"testing"
	"time"
)

// renderLoopDriver steps the coalesced render loop on the calling goroutine
// in virtual time: it delivers messages through processRenderMsg, the way
// RenderCoalesced does, and fires the render timer when the fake clock
// passes its deadline. Every frame the loop writes is kept in frames.
type renderLoopDriver struct {
	tb     testing.TB
	cr     *ClientRenderer
	clock  *fakeRenderClock
	state  *clientRenderLoopState
	frames []string
}

func newRenderLoopDriver(tb testing.TB, cr *ClientRenderer) *renderLoopDriver {
	tb.Helper()
	clock := newFakeRenderClock()
	cr.renderClock = clock
	return &renderLoopDriver{tb: tb, cr: cr, clock: clock, state: cr.newRenderLoopState()}
}

func (d *renderLoopDriver) write(frame string) { d.frames = append(d.frames, frame) }

// deliver hands msgs to the loop as if they were queued together, so pane
// output among them is batched as RenderCoalesced would batch it.
func (d *renderLoopDriver) deliver(msgs ...*RenderMsg) {
	d.tb.Helper()
	ch := make(chan *RenderMsg, len(msgs))
	for _, msg := range msgs {
		ch <- msg
	}
	// The channel stays open: the loop reads a closed channel as shutdown.
	var pending *RenderMsg
	for {
		msg := pending
		if msg == nil {
			select {
			case msg = <-ch:
			default:
				return
			}
		}
		next, exit := d.cr.processRenderMsg(d.state, msg, ch, d.write)
		if exit {
			d.tb.Fatalf("render loop exited on %v", msg.Typ)
		}
		pending = next
	}
}

// paneOutput delivers one pane output message.
func (d *renderLoopDriver) paneOutput(paneID uint32, data string) {
	d.tb.Helper()
	d.deliver(&RenderMsg{Typ: RenderMsgPaneOutput, PaneID: paneID, Data: []byte(data)})
}

// advance moves virtual time forward and runs the render timer if it came
// due, as RenderCoalesced's select would.
func (d *renderLoopDriver) advance(by time.Duration) {
	d.tb.Helper()
	d.advanceTo(d.clock.Now().Add(by))
}

func (d *renderLoopDriver) advanceTo(at time.Time) {
	d.tb.Helper()
	d.clock.AdvanceTo(at)
	d.fireRenderTimer()
}

func (d *renderLoopDriver) fireRenderTimer() {
	select {
	case <-d.state.renderC:
		d.cr.renderFrame(d.state, d.write, frameLaneBackground)
	default:
	}
}

// nextTimerDeadline reports when the pending render timer fires.
func (d *renderLoopDriver) nextTimerDeadline() (time.Time, bool) {
	timer, ok := d.state.renderTimer.(*fakeRenderTimer)
	if !ok || timer == nil || timer.stopped || timer.fired {
		return time.Time{}, false
	}
	return timer.deadline, true
}

// lanes returns the lane of every recorded frame, oldest first.
func (d *renderLoopDriver) lanes() []frameLane {
	snap := d.cr.frameStats.snapshot()
	lanes := make([]frameLane, 0, len(snap.samples))
	for _, sample := range snap.samples {
		lanes = append(lanes, sample.lane)
	}
	return lanes
}
