package vt

import (
	"testing"
	"time"

	uv "github.com/charmbracelet/ultraviolet"
)

// TestSafeEmulatorPendingInputDoesNotBlockOutput verifies that input waiting
// for the program to read it doesn't stop the program's output from being
// processed, which would deadlock a program that only reads its input after
// writing output.
func TestSafeEmulatorPendingInputDoesNotBlockOutput(t *testing.T) {
	t.Parallel()

	se := NewSafeEmulator(10, 2)
	defer se.Close() //nolint:errcheck

	// Nothing reads the input pipe, so these block until Close.
	started := make(chan struct{}, 4)
	go func() { started <- struct{}{}; se.SendKey(uv.KeyPressEvent{Code: 'a', Text: "a"}) }()
	go func() { started <- struct{}{}; se.SendText("b") }()
	go func() { started <- struct{}{}; se.Paste("c") }()
	go func() { started <- struct{}{}; se.SendMouse(uv.MouseClickEvent{Button: MouseLeft}) }()
	for range 4 {
		<-started
	}

	done := make(chan struct{})
	go func() {
		_, _ = se.Write([]byte("hi"))
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("output blocked by pending input")
	}
	if got := se.CellAt(0, 0).Content; got != "h" {
		t.Fatalf("expected %q, got %q", "h", got)
	}
}

func TestSafeEmulatorCellAtReturnsCopy(t *testing.T) {
	t.Parallel()

	se := NewSafeEmulator(10, 2)
	defer se.Close() //nolint:errcheck
	_, _ = se.Write([]byte("x"))

	c := se.CellAt(0, 0)
	c.Content = "y"
	if got := se.CellAt(0, 0).Content; got != "x" {
		t.Fatalf("modifying the returned cell changed the screen to %q", got)
	}
	if se.CellAt(100, 100) != nil || se.ScrollbackCellAt(0, 0) != nil {
		t.Fatal("expected nil for out of bounds cells")
	}
}

func TestSafeEmulatorCloseWhileReading(t *testing.T) {
	t.Parallel()

	se := NewSafeEmulator(10, 2)
	done := make(chan struct{})
	reading := make(chan struct{})
	go func() {
		buf := make([]byte, 8)
		close(reading)
		for {
			if _, err := se.Read(buf); err != nil {
				close(done)
				return
			}
		}
	}()
	<-reading
	if err := se.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("read did not return after close")
	}
}
