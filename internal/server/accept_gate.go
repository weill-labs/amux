package server

import (
	"errors"
	"net"
	"os"
	"sync"
	"time"
)

// acceptGate lets a reload stop the accept loop without closing the
// listener. Connections made meanwhile wait in the socket's backlog, which
// the new server inherits with the listener FD across exec. If the exec does
// not happen, this server accepts them once the gate opens again.
//
// The zero value is an open gate.
type acceptGate struct {
	once sync.Once
	// turn is held by the accept loop during each accept, and by a pause for
	// as long as it lasts.
	turn chan struct{}
	// pausing is held for a whole pause, so that pauses, and the listener
	// deadlines they set, never overlap.
	pausing chan struct{}
}

func (g *acceptGate) init() {
	g.once.Do(func() {
		g.turn = make(chan struct{}, 1)
		g.pausing = make(chan struct{}, 1)
	})
}

// accept waits until the gate is open and accepts the next connection.
func (g *acceptGate) accept(ln net.Listener) (net.Conn, error) {
	g.init()
	for {
		g.turn <- struct{}{}
		conn, err := ln.Accept()
		<-g.turn
		// Only pause sets a deadline, to interrupt the accept above.
		if errors.Is(err, os.ErrDeadlineExceeded) {
			continue
		}
		return conn, err
	}
}

// pause closes the gate and returns once no further connection can be
// accepted. The returned func opens it again. While another pause lasts, it
// waits. A listener without deadlines cannot be interrupted, so it is left
// accepting; the server's Unix socket has them.
func (g *acceptGate) pause(ln net.Listener) (resume func()) {
	dl, ok := ln.(interface{ SetDeadline(time.Time) error })
	if !ok {
		return func() {}
	}
	g.init()
	g.pausing <- struct{}{}
	// This fails only on a closed listener, whose accept returns by itself.
	_ = dl.SetDeadline(time.Unix(1, 0))
	g.turn <- struct{}{}
	return func() {
		_ = dl.SetDeadline(time.Time{})
		<-g.turn
		<-g.pausing
	}
}
