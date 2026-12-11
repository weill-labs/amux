package client

import "time"

// renderClock is the time source for the coalesced render loop's
// scheduling: frame-interval rate limiting, the render timer, and the
// local-input windows. Tests and benchmarks inject a fake to drive the loop
// in virtual time. Frame durations are a measure of CPU work, so they are
// always timed with the real clock.
type renderClock interface {
	Now() time.Time
	NewTimer(d time.Duration) renderTimer
}

type renderTimer interface {
	C() <-chan time.Time
	Stop() bool
}

type realRenderClock struct{}

func (realRenderClock) Now() time.Time { return time.Now() }

func (realRenderClock) NewTimer(d time.Duration) renderTimer {
	return realRenderTimer{t: time.NewTimer(d)}
}

type realRenderTimer struct{ t *time.Timer }

func (t realRenderTimer) C() <-chan time.Time { return t.t.C }

func (t realRenderTimer) Stop() bool { return t.t.Stop() }

// clock returns the renderer's injected clock, or the real clock.
func (cr *ClientRenderer) clock() renderClock {
	if cr.renderClock != nil {
		return cr.renderClock
	}
	return realRenderClock{}
}
