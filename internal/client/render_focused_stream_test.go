package client

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestStreamingPaneOutput(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		rowsPushed uint64
		want       bool
	}{
		{name: "no scroll, as a typed character's echo", rowsPushed: 0, want: false},
		{name: "one row, as Enter's newline", rowsPushed: 1, want: false},
		{name: "several rows, as a stream", rowsPushed: 4, want: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			if got := streamingPaneOutput(paneOutputRenderInfo{rowsPushed: tt.rowsPushed}); got != tt.want {
				t.Fatalf("streamingPaneOutput(%d rows) = %v, want %v", tt.rowsPushed, got, tt.want)
			}
		})
	}
}

// fullPaneLines fills the 22-row panes of the echo test layout so that
// further lines scroll rows into scrollback.
func fullPaneLines(first, count int) string {
	var b strings.Builder
	for i := first; i < first+count; i++ {
		fmt.Fprintf(&b, "line %d\r\n", i)
	}
	return b.String()
}

func TestRenderLoopFocusedPaneOutputWhileTyping(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		// msgs arrive together, right after a keystroke; pane 1 is focused.
		msgs     []*RenderMsg
		wantEcho bool
	}{
		{
			name:     "a typed character is echoed at once",
			msgs:     []*RenderMsg{{Typ: RenderMsgPaneOutput, PaneID: 1, Data: []byte("x")}},
			wantEcho: true,
		},
		{
			name:     "Enter's newline scrolls one row and is echoed at once",
			msgs:     []*RenderMsg{{Typ: RenderMsgPaneOutput, PaneID: 1, Data: []byte("\r\n")}},
			wantEcho: true,
		},
		{
			name: "a stream chunk waits for the frame limit",
			msgs: []*RenderMsg{{Typ: RenderMsgPaneOutput, PaneID: 1, Data: []byte(fullPaneLines(100, 4))}},
		},
		{
			name: "a stream chunk batched with another pane's output waits too",
			msgs: []*RenderMsg{
				{Typ: RenderMsgPaneOutput, PaneID: 1, Data: []byte(fullPaneLines(100, 4))},
				{Typ: RenderMsgPaneOutput, PaneID: 2, Data: []byte("other")},
			},
		},
		{
			name: "an echo batched with another pane's output is echoed at once",
			msgs: []*RenderMsg{
				{Typ: RenderMsgPaneOutput, PaneID: 1, Data: []byte("x")},
				{Typ: RenderMsgPaneOutput, PaneID: 2, Data: []byte("other")},
			},
			wantEcho: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			d := newEchoTestDriver(t)
			d.paneOutput(1, fullPaneLines(0, 30))
			d.paneOutput(2, fullPaneLines(0, 30))
			d.advance(time.Second)
			frames := len(d.frames)

			d.cr.MarkLocalInput()
			d.advance(2 * time.Millisecond)
			d.deliver(tt.msgs...)
			if echoed := len(d.frames) > frames && d.lastSample().lane == frameLaneEcho; echoed != tt.wantEcho {
				t.Fatalf("drawn at once as an echo = %v, want %v (lanes %v)", echoed, tt.wantEcho, d.lanes())
			}
			d.advance(16 * time.Millisecond)
			if _, dirty := d.cr.loadState().ui.dirtyPanes[1]; dirty {
				t.Fatal("focused pane output still undrawn after the 16ms frame limit")
			}
			// Pane 2 is unfocused, so while typing it waits for its 50ms turn.
			d.advance(d.state.backgroundInterval)
			if d.cr.IsDirty() {
				t.Fatal("output still undrawn after the background frame interval")
			}
		})
	}
}
