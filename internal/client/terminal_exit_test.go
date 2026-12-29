package client

import (
	"errors"
	"sync/atomic"
	"testing"
	"time"
)

// fakeTerminal holds queued output until it is discarded. freed is closed by
// the first discard, as discarding frees a write blocked on a full queue.
type fakeTerminal struct {
	queued     atomic.Int64
	discards   atomic.Int64
	pendingErr error
	discardErr error
	freed      chan struct{}
}

func (f *fakeTerminal) pending() (int, error) { return int(f.queued.Load()), f.pendingErr }

func (f *fakeTerminal) discard() error {
	if f.discards.Add(1) == 1 && f.freed != nil {
		close(f.freed)
	}
	f.queued.Store(0)
	return f.discardErr
}

func TestLeaveTerminal(t *testing.T) {
	t.Parallel()

	const never = time.Hour
	freed := make(chan struct{})
	block := make(chan struct{})
	t.Cleanup(func() { close(block) })

	tests := []struct {
		name        string
		term        *fakeTerminal
		queued      int64
		restore     func()
		grace       time.Duration
		limit       time.Duration
		wantDiscard bool
	}{
		{name: "terminal that keeps up loses no output", term: &fakeTerminal{}, restore: func() {}, grace: never, limit: never},
		{name: "terminal that is gone", term: &fakeTerminal{pendingErr: errors.New("gone")}, queued: 1, restore: func() {}, grace: never, limit: never},
		{name: "restored but output never read", term: &fakeTerminal{}, queued: 1, restore: func() {}, grace: time.Millisecond, limit: never, wantDiscard: true},
		{name: "restore blocked behind a full queue", term: &fakeTerminal{freed: freed}, queued: 1, restore: func() { <-freed }, grace: time.Millisecond, limit: never, wantDiscard: true},
		{name: "discard refused", term: &fakeTerminal{discardErr: errors.New("refused")}, queued: 1, restore: func() { <-block }, grace: time.Millisecond, limit: never, wantDiscard: true},
		{name: "restore never returns", term: &fakeTerminal{}, queued: 1, restore: func() { <-block }, grace: time.Millisecond, limit: 20 * time.Millisecond, wantDiscard: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			tt.term.queued.Store(tt.queued)

			left := make(chan struct{})
			go func() {
				defer close(left)
				leaveTerminal(tt.restore, tt.term, tt.grace, tt.limit)
			}()
			select {
			case <-left:
			case <-time.After(10 * time.Second):
				t.Fatal("leaveTerminal did not return")
			}
			if got := tt.term.discards.Load() > 0; got != tt.wantDiscard {
				t.Fatalf("discarded output = %v, want %v", got, tt.wantDiscard)
			}
		})
	}
}
