package mux

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sync"
	"syscall"
)

var errPaneReadsAlreadyPaused = errors.New("pane reads already paused")

// paneReadGate lets PauseReads interrupt a read loop that is blocked waiting
// for PTY output without closing the PTY master, which must stay open so a
// re-exec'd server can inherit it with any unread bytes still buffered.
type paneReadGate struct {
	ptmx  syscall.RawConn
	wakeR *os.File
	wakeW *os.File
	done  chan struct{}
}

type paneReadPause struct {
	parked chan struct{} // closed by the read loop once it stops reading
	resume chan struct{} // closed by the resume func
}

// openReadGate installs the wake pipe for the read loop serving ptmx. It
// returns nil when pausing is unsupported; the read loop then reads directly.
func (p *Pane) openReadGate(ptmx *os.File, done chan struct{}) *paneReadGate {
	if !paneReadPauseSupported {
		return nil
	}
	rc, err := ptmx.SyscallConn()
	if err != nil {
		return nil
	}
	wakeR, wakeW, err := os.Pipe()
	if err != nil {
		return nil
	}
	gate := &paneReadGate{ptmx: rc, wakeR: wakeR, wakeW: wakeW, done: done}
	p.readGate.Store(gate)
	return gate
}

// closeReadGate runs when the read loop exits. A concurrent wake write after
// this point fails harmlessly with os.ErrClosed.
func (p *Pane) closeReadGate(gate *paneReadGate) {
	p.readGate.CompareAndSwap(gate, nil)
	_ = gate.wakeR.Close()
	_ = gate.wakeW.Close()
}

func (g *paneReadGate) wake() error {
	_, err := g.wakeW.Write([]byte{0})
	return err
}

// waitReadable blocks until the PTY has output (or hung up) or a wake was
// requested. It reports true when the read loop should not read now.
func (g *paneReadGate) waitReadable() bool {
	woken, err := waitPTYReadable(g.ptmx, int(g.wakeR.Fd()))
	if err != nil || !woken {
		return false
	}
	drain := make([]byte, 16)
	_, _ = g.wakeR.Read(drain)
	return true
}

// wakeReadLoop interrupts a read loop blocked in waitReadable so it can
// observe that the pane is closing. Without it, closing a pollable PTY would
// wait on the in-flight poll.
func (p *Pane) wakeReadLoop() {
	if gate := p.readGate.Load(); gate != nil {
		_ = gate.wake()
	}
}

// parkReadLoop blocks the read loop until the pending pause is resumed. A
// pause is cleared before its resume channel closes, so the loop never parks
// twice for the same pause.
func (p *Pane) parkReadLoop() {
	pause := p.readPause.Load()
	if pause == nil {
		return // stale wake from a pause that was already resumed
	}
	close(pause.parked)
	<-pause.resume
}

// PauseReads stops the pane's PTY read loop without closing the PTY. When it
// returns, every byte the loop already read has been applied to the emulator,
// and later output stays in the kernel PTY buffer until the returned resume
// func runs (or a re-exec'd process inherits the PTY and reads it). Panes
// without a running read loop return a no-op resume. The resume func is safe
// to call more than once.
func (p *Pane) PauseReads(ctx context.Context) (resume func(), err error) {
	gate := p.readGate.Load()
	if gate == nil {
		return func() {}, nil
	}
	pause := &paneReadPause{parked: make(chan struct{}), resume: make(chan struct{})}
	if !p.readPause.CompareAndSwap(nil, pause) {
		return nil, errPaneReadsAlreadyPaused
	}
	resume = sync.OnceFunc(func() {
		p.readPause.CompareAndSwap(pause, nil)
		close(pause.resume)
	})
	if err := gate.wake(); err != nil {
		resume()
		select {
		case <-gate.done:
			return func() {}, nil // the loop exited and closed its gate
		default:
			return nil, fmt.Errorf("waking pane %d read loop: %w", p.ID, err)
		}
	}
	select {
	case <-pause.parked:
		return resume, nil
	case <-gate.done:
		resume()
		return resume, nil
	case <-ctx.Done():
		resume()
		return nil, fmt.Errorf("pausing pane %d reads: %w", p.ID, ctx.Err())
	}
}
