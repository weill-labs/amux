package client

import (
	"testing"
	"time"
)

func TestPrefixRepeatStateExpire(t *testing.T) {
	t.Parallel()

	armedAt := time.Unix(1000, 0)
	const timeout = 500 * time.Millisecond
	repeatable := func(b byte) bool { return b == 'h' || b == 'l' }

	tests := []struct {
		name       string
		armed      bool
		input      []byte
		now        time.Time
		wantActive bool
	}{
		{name: "repeatable key inside window keeps repeat", armed: true, input: []byte("l"), now: armedAt.Add(100 * time.Millisecond), wantActive: true},
		{name: "repeatable key after deadline expires repeat", armed: true, input: []byte("l"), now: armedAt.Add(timeout), wantActive: false},
		{name: "non-repeatable key inside window expires repeat", armed: true, input: []byte("x"), now: armedAt.Add(100 * time.Millisecond), wantActive: false},
		{name: "multi-byte key inside window expires repeat", armed: true, input: []byte("\x1b[A"), now: armedAt.Add(100 * time.Millisecond), wantActive: false},
		{name: "empty input expires repeat", armed: true, input: nil, now: armedAt.Add(100 * time.Millisecond), wantActive: false},
		{name: "idle state stays idle", armed: false, input: []byte("l"), now: armedAt, wantActive: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			var repeat prefixRepeatState
			if tt.armed {
				repeat.arm('h', armedAt, timeout)
			}
			repeat.expire(tt.input, tt.now, repeatable)
			if got := repeat.active(); got != tt.wantActive {
				t.Fatalf("active after expire = %v, want %v", got, tt.wantActive)
			}
		})
	}
}

func TestPrefixRepeatStateArmExtendsWindow(t *testing.T) {
	t.Parallel()

	start := time.Unix(1000, 0)
	repeatable := func(byte) bool { return true }

	var repeat prefixRepeatState
	repeat.arm('h', start, time.Second)
	repeat.arm('l', start.Add(900*time.Millisecond), time.Second)

	if !repeat.continues([]byte("h"), start.Add(1500*time.Millisecond), repeatable) {
		t.Fatal("repeat window was not extended by the second arm")
	}
	repeat.clear()
	if repeat.active() || repeat.continues([]byte("h"), start, repeatable) {
		t.Fatal("cleared repeat state still active")
	}
}
