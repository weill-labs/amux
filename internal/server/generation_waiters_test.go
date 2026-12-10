package server

import (
	"sync/atomic"
	"testing"
	"time"
)

func TestGenerationWaitersNotifyWakesOnlyWaitersBelowGeneration(t *testing.T) {
	t.Parallel()

	w := newGenerationWaiters(func(*Session) generationValue[string] { return generationValue[string]{} })
	before := make(chan generationValue[string], 1)
	at := make(chan generationValue[string], 1)
	w.waiters[1] = generationWaiter[string]{afterGen: 1, reply: before}
	w.waiters[2] = generationWaiter[string]{afterGen: 2, reply: at}

	w.notify(2, "payload")

	if got := <-before; got != (generationValue[string]{gen: 2, value: "payload"}) {
		t.Fatalf("waiter after gen 1 got %+v, want gen 2 payload", got)
	}
	if len(at) != 0 {
		t.Fatal("waiter after gen 2 was woken by gen 2")
	}
	if _, ok := w.waiters[2]; !ok || len(w.waiters) != 1 {
		t.Fatalf("waiters = %v, want only the gen-2 waiter left", w.waiters)
	}
}

// testCounter is a generation counter owned by the session actor, standing in
// for the layout, clipboard, or crash checkpoint counter.
type testCounter struct {
	ids     atomic.Uint64
	gen     uint64
	value   string
	waiters generationWaiters[string]
	// reads gets a signal each time a wait reads the counter on the actor.
	reads chan struct{}
}

func newTestCounter() *testCounter {
	c := &testCounter{reads: make(chan struct{}, 8)}
	c.waiters = newGenerationWaiters(func(*Session) generationValue[string] {
		c.reads <- struct{}{}
		return generationValue[string]{gen: c.gen, value: c.value}
	})
	return c
}

// set records a new generation on the actor; notify controls whether waiters
// are woken, so a test can model a change that races the waiter's timer.
func (c *testCounter) set(t *testing.T, sess *Session, gen uint64, value string, notify bool) {
	t.Helper()
	mustSessionQuery(t, sess, func(*Session) struct{} {
		c.gen, c.value = gen, value
		if notify {
			c.waiters.notify(gen, value)
		}
		return struct{}{}
	})
}

func TestWaitForGeneration(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		startGen uint64
		afterGen uint64
		timeout  time.Duration
		// update, if set, runs once the waiter is registered.
		update  func(t *testing.T, sess *Session, c *testCounter)
		want    generationValue[string]
		wantOK  bool
		waiters int
	}{
		{
			name:     "already past returns current value",
			startGen: 3,
			afterGen: 2,
			timeout:  time.Second,
			want:     generationValue[string]{gen: 3, value: "start"},
			wantOK:   true,
		},
		{
			name:     "notify wakes the waiter",
			afterGen: 0,
			timeout:  5 * time.Second,
			update: func(t *testing.T, sess *Session, c *testCounter) {
				c.set(t, sess, 1, "woken", true)
			},
			want:   generationValue[string]{gen: 1, value: "woken"},
			wantOK: true,
		},
		{
			name:     "timeout without a change returns current generation unmatched",
			startGen: 4,
			afterGen: 4,
			timeout:  20 * time.Millisecond,
			want:     generationValue[string]{gen: 4, value: "start"},
			wantOK:   false,
		},
		{
			name:     "timeout re-check matches a change that was not notified",
			afterGen: 0,
			timeout:  50 * time.Millisecond,
			update: func(t *testing.T, sess *Session, c *testCounter) {
				c.set(t, sess, 1, "raced", false)
			},
			want:   generationValue[string]{gen: 1, value: "raced"},
			wantOK: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			sess := newSession("test-wait-for-generation")
			defer stopSessionBackgroundLoops(t, sess)
			c := newTestCounter()
			c.set(t, sess, tt.startGen, "start", false)

			type result struct {
				got generationValue[string]
				ok  bool
			}
			done := make(chan result, 1)
			go func() {
				got, ok := waitForGeneration(sess, &c.ids, &c.waiters, tt.afterGen, tt.timeout)
				done <- result{got, ok}
			}()
			if tt.update != nil {
				waitForCounterReads(t, c, 1)
				tt.update(t, sess, c)
			}

			select {
			case r := <-done:
				if r.got != tt.want || r.ok != tt.wantOK {
					t.Fatalf("waitForGeneration() = (%+v, %v), want (%+v, %v)", r.got, r.ok, tt.want, tt.wantOK)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("waitForGeneration did not return")
			}
			if n := mustSessionQuery(t, sess, func(*Session) int { return len(c.waiters.waiters) }); n != 0 {
				t.Fatalf("%d waiters left registered, want 0", n)
			}
		})
	}
}

func TestWaitForNextGenerationWaitsPastCurrent(t *testing.T) {
	t.Parallel()

	sess := newSession("test-wait-for-next-generation")
	defer stopSessionBackgroundLoops(t, sess)
	c := newTestCounter()
	c.set(t, sess, 5, "current", false)

	done := make(chan generationValue[string], 1)
	go func() {
		got, _ := waitForNextGeneration(sess, &c.ids, &c.waiters, 5*time.Second)
		done <- got
	}()
	waitForCounterReads(t, c, 2)
	c.set(t, sess, 6, "next", true)

	select {
	case got := <-done:
		if got != (generationValue[string]{gen: 6, value: "next"}) {
			t.Fatalf("waitForNextGeneration() = %+v, want gen 6 next", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("waitForNextGeneration did not return")
	}
}

// waitForCounterReads waits until a wait has read c n times. The last read
// happens in the actor call that registers the waiter, so any session query
// sent after this returns runs with the waiter registered.
func waitForCounterReads(t *testing.T, c *testCounter, n int) {
	t.Helper()
	for range n {
		select {
		case <-c.reads:
		case <-time.After(5 * time.Second):
			t.Fatal("wait did not read the counter")
		}
	}
}
