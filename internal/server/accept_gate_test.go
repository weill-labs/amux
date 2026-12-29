package server

import (
	"errors"
	"net"
	"path/filepath"
	"testing"
	"time"

	"github.com/weill-labs/amux/internal/testenv"
)

func TestAcceptGateHoldsConnectionsUntilResumed(t *testing.T) {
	t.Parallel()

	sockPath := filepath.Join(testenv.ShortTempDir(t), "g.sock")
	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		t.Fatalf("net.Listen: %v", err)
	}
	var gate acceptGate
	accepted := make(chan error, 1)
	go func() {
		conn, err := gate.accept(ln)
		if err == nil {
			_ = conn.Close()
		}
		accepted <- err
	}()

	resume := gate.pause(ln)
	conn, err := net.Dial("unix", sockPath)
	if err != nil {
		t.Fatalf("net.Dial: %v", err)
	}
	defer conn.Close()

	select {
	case <-accepted:
		t.Fatal("accepted a connection while still paused")
	case <-time.After(50 * time.Millisecond):
	}
	// A second pause waits for the first, then holds the gate itself.
	secondPaused := make(chan func(), 1)
	go func() { secondPaused <- gate.pause(ln) }()
	select {
	case <-secondPaused:
		t.Fatal("second pause did not wait for the first")
	case <-time.After(20 * time.Millisecond):
	}
	resume()
	(<-secondPaused)()
	if err := <-accepted; err != nil {
		t.Fatalf("accept after resume: %v", err)
	}

	_ = ln.Close()
	gate.pause(ln)()
	if _, err := gate.accept(ln); !errors.Is(err, net.ErrClosed) {
		t.Fatalf("accept on a closed listener = %v, want net.ErrClosed", err)
	}
}

type listenerWithoutDeadline struct{ net.Listener }

func TestAcceptGateIgnoresListenerWithoutDeadline(t *testing.T) {
	t.Parallel()

	var gate acceptGate
	// Were the first pause to hold the gate, the second would block.
	_ = gate.pause(listenerWithoutDeadline{})
	gate.pause(listenerWithoutDeadline{})()
}
