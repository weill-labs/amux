package test

import (
	"strings"
	"testing"
	"time"
)

// A frame larger than one PTY read arrives in pieces. The client wraps each
// frame in a synchronized update, so until the closing ?2026l arrives the
// emulator shows the previous screen even though the pane label is already in
// the raw bytes. The ready wait must not return in that window.
func TestPTYClientHarnessReadyWaitsForTheWholeSynchronizedFrame(t *testing.T) {
	t.Parallel()

	const (
		syncBegin = "\x1b[?2026h"
		syncEnd   = "\x1b[?2026l"
		label     = "[pane-2]"
		body      = "LAB352-replayed-line"
	)
	// Cursor-home padding pushes the frame past one 4 KB read without
	// scrolling the text off the 24-row screen.
	padding := strings.Repeat("\x1b[H", 1000)
	frame := syncBegin + "\x1b[2J" + padding + label + "\r\n" + body + syncEnd
	split := strings.Index(frame, body) + len(body)

	h := &ptyClientHarness{
		tb:       t,
		updateCh: make(chan struct{}, 1),
		readDone: make(chan struct{}),
	}
	h.appendOutput([]byte(frame[:split]))

	if !h.waitForOutput(label, 0) {
		t.Fatalf("raw output should already hold %q after the first read", label)
	}
	if h.waitReady(label, 100*time.Millisecond) {
		t.Fatalf("ready before the synchronized frame closed\nscreen:\n%s", h.screen(80, 24))
	}

	h.appendOutput([]byte(frame[split:]))

	if !h.waitReady(label, time.Second) {
		t.Fatalf("not ready after the synchronized frame closed\nscreen:\n%s", h.screen(80, 24))
	}
	if screen := h.screen(80, 24); !strings.Contains(screen, body) {
		t.Fatalf("screen missing %q once ready\nscreen:\n%s", body, screen)
	}
}
