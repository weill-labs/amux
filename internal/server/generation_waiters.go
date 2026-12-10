package server

import (
	"sync/atomic"
	"time"
)

// generationValue is a generation counter and the value recorded at that
// generation, such as the clipboard payload of a clipboard generation.
type generationValue[T any] struct {
	gen   uint64
	value T
}

type generationWaiter[T any] struct {
	afterGen uint64
	reply    chan generationValue[T]
}

// generationWaiters holds callers blocked until a generation counter (layout,
// clipboard, crash checkpoint) passes the generation they waited after. Its
// fields and notify are used only on the session actor.
type generationWaiters[T any] struct {
	waiters map[uint64]generationWaiter[T]
	// current returns the counter's generation and value.
	current func(*Session) generationValue[T]
}

func newGenerationWaiters[T any](current func(*Session) generationValue[T]) generationWaiters[T] {
	return generationWaiters[T]{
		waiters: make(map[uint64]generationWaiter[T]),
		current: current,
	}
}

// notify wakes every waiter whose afterGen is below gen.
func (w *generationWaiters[T]) notify(gen uint64, value T) {
	for id, waiter := range w.waiters {
		if gen <= waiter.afterGen {
			continue
		}
		waiter.reply <- generationValue[T]{gen: gen, value: value}
		delete(w.waiters, id)
	}
}

// waitForGeneration blocks until w's generation exceeds afterGen or timeout
// expires. It returns the generation and value it saw and whether the
// generation passed afterGen; on timeout it re-checks once, so a notify that
// raced the timer still matches. Call it off the session actor; ids allocates
// waiter IDs.
func waitForGeneration[T any](sess *Session, ids *atomic.Uint64, w *generationWaiters[T], afterGen uint64, timeout time.Duration) (generationValue[T], bool) {
	type registration struct {
		now      generationValue[T]
		waiterID uint64
		reply    chan generationValue[T]
	}

	reg, err := enqueueSessionQueryOnState(sess.context(), sess, func(s *Session) (registration, error) {
		now := w.current(s)
		if now.gen > afterGen {
			return registration{now: now}, nil
		}
		reply := make(chan generationValue[T], 1)
		waiterID := ids.Add(1)
		w.waiters[waiterID] = generationWaiter[T]{afterGen: afterGen, reply: reply}
		return registration{waiterID: waiterID, reply: reply}, nil
	})
	if err != nil {
		return generationValue[T]{}, false
	}
	if reg.reply == nil {
		return reg.now, true
	}

	timer := time.NewTimer(timeout)
	defer timer.Stop()

	select {
	case got := <-reg.reply:
		return got, true
	case <-timer.C:
		now, err := enqueueSessionQueryOnState(sess.context(), sess, func(s *Session) (generationValue[T], error) {
			delete(w.waiters, reg.waiterID)
			return w.current(s), nil
		})
		if err != nil {
			return generationValue[T]{}, false
		}
		return now, now.gen > afterGen
	}
}

// waitForNextGeneration waits for the generation after w's current one.
func waitForNextGeneration[T any](sess *Session, ids *atomic.Uint64, w *generationWaiters[T], timeout time.Duration) (generationValue[T], bool) {
	afterGen, err := enqueueSessionQueryOnState(sess.context(), sess, func(s *Session) (uint64, error) {
		return w.current(s).gen, nil
	})
	if err != nil {
		return generationValue[T]{}, false
	}
	return waitForGeneration(sess, ids, w, afterGen, timeout)
}
