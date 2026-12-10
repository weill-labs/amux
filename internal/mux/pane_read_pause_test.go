//go:build darwin || linux

package mux

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

type pipeReadLoopPane struct {
	pane *Pane
	r    *os.File
	w    *os.File
	done chan struct{}
}

// startPipeReadLoopPane runs a pane read loop over a pipe standing in for the
// PTY master, so the test controls exactly when output appears.
func startPipeReadLoopPane(t *testing.T, onOutput func(uint32, []byte, uint64)) *pipeReadLoopPane {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	p := &Pane{
		ID:       1,
		emulator: NewVTEmulatorWithScrollback(40, 4, DefaultScrollbackLines),
		exitDone: make(chan struct{}),
		onOutput: onOutput,
	}
	p.ptmx.Store(r)
	p.startActor()
	done := make(chan struct{})
	go p.readLoop(r, done, p.openReadGate(r, done))
	t.Cleanup(func() {
		_ = w.Close()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Error("read loop did not exit after writer closed")
		}
		_ = r.Close()
		p.stopActor()
	})
	return &pipeReadLoopPane{pane: p, r: r, w: w, done: done}
}

func (tp *pipeReadLoopPane) write(t *testing.T, s string) {
	t.Helper()
	if _, err := tp.w.WriteString(s); err != nil {
		t.Fatalf("write: %v", err)
	}
}

func pipeReadable(t *testing.T, f *os.File, timeout time.Duration) bool {
	t.Helper()
	rc, err := f.SyscallConn()
	if err != nil {
		t.Fatalf("SyscallConn: %v", err)
	}
	var (
		n       int
		pollErr error
		fds     []unix.PollFd
	)
	// Control (unlike Fd) leaves the file's blocking mode alone.
	if err := rc.Control(func(fd uintptr) {
		fds = []unix.PollFd{{Fd: int32(fd), Events: unix.POLLIN}}
		n, pollErr = unix.Poll(fds, int(timeout/time.Millisecond))
	}); err != nil {
		t.Fatalf("Control: %v", err)
	}
	if pollErr != nil {
		t.Fatalf("poll: %v", pollErr)
	}
	return n > 0 && fds[0].Revents&unix.POLLIN != 0
}

func TestPauseReadsLeavesOutputUnreadUntilResume(t *testing.T) {
	t.Parallel()

	tp := startPipeReadLoopPane(t, nil)
	tp.write(t, "before ")
	waitUntil(t, time.Second, func() bool { return strings.Contains(tp.pane.Render(), "before") })

	resume, err := tp.pane.PauseReads(context.Background())
	if err != nil {
		t.Fatalf("PauseReads() error = %v", err)
	}
	tp.write(t, "held")

	if !pipeReadable(t, tp.r, time.Second) {
		t.Fatal("output written while paused was consumed, want it left in the PTY buffer")
	}
	if strings.Contains(tp.pane.Render(), "held") {
		t.Fatal("output written while paused reached the emulator")
	}

	resume()
	resume() // idempotent
	waitUntil(t, time.Second, func() bool { return strings.Contains(tp.pane.Render(), "held") })
}

func TestPauseReadsWaitsForInFlightOutput(t *testing.T) {
	t.Parallel()

	release := make(chan struct{})
	inCallback := make(chan struct{}, 1)
	tp := startPipeReadLoopPane(t, func(uint32, []byte, uint64) {
		select {
		case inCallback <- struct{}{}:
		default:
		}
		<-release
	})
	tp.write(t, "inflight")
	<-inCallback // read loop holds "inflight" and is not polling

	paused := make(chan error, 1)
	var resume func()
	go func() {
		var err error
		resume, err = tp.pane.PauseReads(context.Background())
		paused <- err
	}()
	close(release)
	if err := <-paused; err != nil {
		t.Fatalf("PauseReads() error = %v", err)
	}
	defer resume()
	if !strings.Contains(tp.pane.Render(), "inflight") {
		t.Fatal("PauseReads returned before already-read output reached the emulator")
	}
}

func TestPauseReadsWithoutReadLoopIsNoop(t *testing.T) {
	t.Parallel()

	p := &Pane{ID: 1}
	resume, err := p.PauseReads(context.Background())
	if err != nil {
		t.Fatalf("PauseReads() error = %v", err)
	}
	resume()
}

func TestPauseReadsRejectsSecondPause(t *testing.T) {
	t.Parallel()

	tp := startPipeReadLoopPane(t, nil)
	resume, err := tp.pane.PauseReads(context.Background())
	if err != nil {
		t.Fatalf("PauseReads() error = %v", err)
	}
	defer resume()

	if _, err := tp.pane.PauseReads(context.Background()); !errors.Is(err, errPaneReadsAlreadyPaused) {
		t.Fatalf("second PauseReads() error = %v, want %v", err, errPaneReadsAlreadyPaused)
	}
}

func TestPauseReadsTimeoutLeavesReadLoopRunning(t *testing.T) {
	t.Parallel()

	release := make(chan struct{})
	inCallback := make(chan struct{}, 1)
	tp := startPipeReadLoopPane(t, func(uint32, []byte, uint64) {
		select {
		case inCallback <- struct{}{}:
		default:
		}
		<-release // never blocks again once closed
	})
	tp.write(t, "stuck ")
	<-inCallback

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if _, err := tp.pane.PauseReads(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("PauseReads() error = %v, want deadline exceeded", err)
	}

	close(release)
	tp.write(t, "after")
	waitUntil(t, time.Second, func() bool { return strings.Contains(tp.pane.Render(), "after") })
}

func TestPauseReadsReturnsWhenReadLoopExits(t *testing.T) {
	t.Parallel()

	release := make(chan struct{})
	inCallback := make(chan struct{}, 1)
	tp := startPipeReadLoopPane(t, func(uint32, []byte, uint64) {
		select {
		case inCallback <- struct{}{}:
		default:
		}
		<-release
	})
	tp.write(t, "x")
	<-inCallback

	paused := make(chan error, 1)
	go func() {
		_, err := tp.pane.PauseReads(context.Background())
		paused <- err
	}()
	waitUntil(t, time.Second, func() bool {
		return tp.pane.readPause.Load() != nil
	})
	tp.pane.closed.Store(true) // the wake now ends the loop instead of parking it
	close(release)

	select {
	case err := <-paused:
		if err != nil {
			t.Fatalf("PauseReads() error = %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("PauseReads did not return after the read loop exited")
	}
	<-tp.done
}

func TestCloseWakesReadLoopBlockedOnPollablePTY(t *testing.T) {
	t.Parallel()

	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	defer w.Close()

	p := &Pane{
		ID:       1,
		emulator: NewVTEmulatorWithScrollback(20, 4, DefaultScrollbackLines),
		exitDone: make(chan struct{}),
	}
	p.ptmx.Store(r)
	p.startActor()
	p.Start()

	if err := p.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := p.WaitClosed(ctx); err != nil {
		t.Fatalf("WaitClosed() error = %v, want close to finish while the writer is still open", err)
	}
}
