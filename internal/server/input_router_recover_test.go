package server

import (
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/weill-labs/amux/internal/mux"
)

func TestLivePaneInputRecoversAfterWriteError(t *testing.T) {
	t.Parallel()

	_, sess, cleanup := newCommandTestSession(t)
	defer cleanup()

	var failed atomic.Bool
	writes := make(chan string, 4)
	pane := sess.ownPane(newProxyPane(7, mux.PaneMeta{
		Name:  "worker",
		Host:  mux.DefaultHost,
		Color: "f5e0dc",
	}, 80, 23, sess.paneOutputCallback(), sess.paneExitCallback(), func(data []byte) (int, error) {
		if failed.CompareAndSwap(false, true) {
			return 0, errors.New("transient write failure")
		}
		writes <- string(data)
		return len(data), nil
	}))

	if err := sess.enqueueLivePaneInput(pane, []byte("lost")); err != nil {
		t.Fatalf("enqueueLivePaneInput(lost) = %v", err)
	}
	failedQueue := sess.ensureInputRouter().paneQueues[pane.ID].queue
	select {
	case <-failedQueue.done:
	case <-time.After(time.Second):
		t.Fatal("paced queue did not stop after write error")
	}

	if err := sess.enqueueLivePaneInput(pane, []byte("next")); err != nil {
		t.Fatalf("enqueueLivePaneInput(next) after write error = %v, want nil", err)
	}
	select {
	case got := <-writes:
		if got != "next" {
			t.Fatalf("write = %q, want next", got)
		}
	case <-time.After(time.Second):
		t.Fatal("input after a write error never reached the pane")
	}
}
