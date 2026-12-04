package client

import "time"

// prefixRepeatState tracks the window after a repeatable prefix binding in
// which further repeatable keys execute without the prefix.
type prefixRepeatState struct {
	key      byte
	deadline time.Time
}

func (r *prefixRepeatState) active() bool {
	return r.key != 0
}

func (r *prefixRepeatState) arm(key byte, now time.Time, timeout time.Duration) {
	r.key = key
	r.deadline = now.Add(timeout)
}

func (r *prefixRepeatState) clear() {
	r.key = 0
	r.deadline = time.Time{}
}

// continues reports whether input is a single repeatable key arriving inside
// the repeat window.
func (r *prefixRepeatState) continues(input []byte, now time.Time, repeatable func(byte) bool) bool {
	return r.active() && len(input) == 1 && repeatable(input[0]) && now.Before(r.deadline)
}

// expire ends the repeat window unless input continues it. Call it before
// deciding whether a key is handled locally: a key that arrives after the
// deadline, or that is not repeatable, must take normal routing (copy mode,
// then the pane) instead of being claimed by a stale repeat window.
func (r *prefixRepeatState) expire(input []byte, now time.Time, repeatable func(byte) bool) {
	if r.active() && !r.continues(input, now, repeatable) {
		r.clear()
	}
}
