package client

import (
	"testing"
	"time"
)

// fakeRenderClock is a virtual clock for driving the render loop on one
// goroutine: the test owns it and advances it between loop steps, so it
// needs no locking.
type fakeRenderClock struct {
	now    time.Time
	timers []*fakeRenderTimer
}

func newFakeRenderClock() *fakeRenderClock {
	return &fakeRenderClock{now: time.Date(2026, time.December, 11, 12, 0, 0, 0, time.UTC)}
}

func (c *fakeRenderClock) Now() time.Time { return c.now }

func (c *fakeRenderClock) NewTimer(d time.Duration) renderTimer {
	t := &fakeRenderTimer{deadline: c.now.Add(d), ch: make(chan time.Time, 1)}
	c.timers = append(c.timers, t)
	return t
}

// Advance moves the clock to now+d and fires every live timer whose
// deadline has passed.
func (c *fakeRenderClock) Advance(d time.Duration) {
	c.AdvanceTo(c.now.Add(d))
}

// AdvanceTo moves the clock to at (never backwards) and fires due timers.
func (c *fakeRenderClock) AdvanceTo(at time.Time) {
	if at.After(c.now) {
		c.now = at
	}
	live := c.timers[:0]
	for _, t := range c.timers {
		if t.stopped || t.fired {
			continue
		}
		if !t.deadline.After(c.now) {
			t.fired = true
			t.ch <- t.deadline
			continue
		}
		live = append(live, t)
	}
	c.timers = live
}

type fakeRenderTimer struct {
	deadline time.Time
	ch       chan time.Time
	stopped  bool
	fired    bool
}

func (t *fakeRenderTimer) C() <-chan time.Time { return t.ch }

func (t *fakeRenderTimer) Stop() bool {
	wasLive := !t.stopped && !t.fired
	t.stopped = true
	return wasLive
}

func TestRenderLoopRateLimitUsesInjectedClock(t *testing.T) {
	t.Parallel()

	clock := newFakeRenderClock()
	state := &clientRenderLoopState{clock: clock, renderFrameInterval: 16 * time.Millisecond}
	if !state.shouldRenderNow() {
		t.Fatal("shouldRenderNow() before any frame = false, want true")
	}

	state.lastRender = clock.Now()
	clock.Advance(15 * time.Millisecond)
	if state.shouldRenderNow() {
		t.Fatal("shouldRenderNow() 15ms after a frame = true, want false")
	}
	clock.Advance(time.Millisecond)
	if !state.shouldRenderNow() {
		t.Fatal("shouldRenderNow() 16ms after a frame = false, want true")
	}
}

func TestRenderLoopScheduleRenderUsesInjectedClock(t *testing.T) {
	t.Parallel()

	clock := newFakeRenderClock()
	state := &clientRenderLoopState{clock: clock, renderFrameInterval: 16 * time.Millisecond}
	state.lastRender = clock.Now()
	clock.Advance(10 * time.Millisecond)

	state.scheduleRender()
	clock.Advance(5 * time.Millisecond)
	select {
	case <-state.renderC:
		t.Fatal("render timer fired 15ms after the last frame, want 16ms")
	default:
	}
	clock.Advance(time.Millisecond)
	select {
	case <-state.renderC:
	default:
		t.Fatal("render timer did not fire 16ms after the last frame")
	}
}

func TestPriorityWindowUsesInjectedClock(t *testing.T) {
	t.Parallel()

	clock := newFakeRenderClock()
	cr := buildTestRenderer(t)
	cr.renderClock = clock
	cr.renderPriorityWindow = 40 * time.Millisecond
	active := cr.ActivePaneID()

	cr.MarkLocalInput()
	clock.Advance(40 * time.Millisecond)
	if !cr.shouldPrioritizePaneOutput(active) {
		t.Fatal("active pane output 40ms after input not prioritized, want prioritized")
	}
	clock.Advance(time.Millisecond)
	if cr.shouldPrioritizePaneOutput(active) {
		t.Fatal("active pane output 41ms after input prioritized, want not prioritized")
	}
}

func TestRealRenderClockTimerFiresAndStops(t *testing.T) {
	t.Parallel()

	clock := realRenderClock{}
	if clock.Now().IsZero() {
		t.Fatal("realRenderClock.Now() is zero")
	}
	fired := clock.NewTimer(0)
	<-fired.C()
	stopped := clock.NewTimer(time.Hour)
	if !stopped.Stop() {
		t.Fatal("Stop() on a pending timer = false, want true")
	}
}

func TestRenderLoopStateWithoutClockUsesRealClock(t *testing.T) {
	t.Parallel()

	state := &clientRenderLoopState{}
	if _, ok := state.loopClock().(realRenderClock); !ok {
		t.Fatalf("loopClock() = %T, want realRenderClock", state.loopClock())
	}
	var cr ClientRenderer
	if _, ok := cr.clock().(realRenderClock); !ok {
		t.Fatalf("clock() = %T, want realRenderClock", cr.clock())
	}
}
