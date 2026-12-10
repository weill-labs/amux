package test

import (
	"testing"
	"time"
)

func TestPollFor(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		timeout   time.Duration
		matchOn   int // call number that matches; 0 never matches
		wantOK    bool
		wantCalls int // exact call count; 0 means at least 2
	}{
		{name: "matches at once", timeout: time.Minute, matchOn: 1, wantOK: true, wantCalls: 1},
		{name: "matches after polling", timeout: time.Minute, matchOn: 3, wantOK: true, wantCalls: 3},
		{name: "times out with final check", timeout: 20 * time.Millisecond, matchOn: 0, wantOK: false},
		{name: "zero timeout checks once", timeout: 0, matchOn: 0, wantOK: false, wantCalls: 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			calls := 0
			got, ok := pollFor(tt.timeout, time.Millisecond, func() (int, bool) {
				calls++
				return calls, calls == tt.matchOn
			})
			if ok != tt.wantOK {
				t.Fatalf("ok = %v, want %v", ok, tt.wantOK)
			}
			if got != calls {
				t.Fatalf("value = %d, want last fetched value %d", got, calls)
			}
			if tt.wantCalls != 0 && calls != tt.wantCalls {
				t.Fatalf("calls = %d, want %d", calls, tt.wantCalls)
			}
			if tt.wantCalls == 0 && calls < 2 {
				t.Fatalf("calls = %d, want polling until the deadline", calls)
			}
		})
	}
}
