package client

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/weill-labs/amux/internal/render"
)

func TestClientPaneDataReportsScrollbackPushes(t *testing.T) {
	t.Parallel()

	cr := buildTestRenderer(t)
	cr.HandlePaneOutput(1, []byte(strings.Repeat("line\r\n", 30)))
	lookup := cr.paneLookup(cr.loadState())
	pushed := withRendererActorValue(cr.renderer, func(st *rendererActorState) uint64 {
		pd, ok := lookup(st, 1).(render.ScrollbackPushCounter)
		if !ok {
			t.Error("client pane data does not report scrollback pushes")
			return 0
		}
		return pd.ScrollbackPushed()
	})
	// 30 lines on a 22-row pane: the cursor ends on row 22 of 22, so 9 rows
	// went to scrollback.
	if pushed != 9 {
		t.Fatalf("ScrollbackPushed() = %d, want 9", pushed)
	}
}

func TestClientScrollsStreamingFullWidthPane(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name          string
		scrollRegions bool
		wantScrollOp  bool
	}{
		{name: "scroll regions auto", scrollRegions: true, wantScrollOp: true},
		{name: "scroll regions off", scrollRegions: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			cr := NewClientRenderer(80, 24)
			t.Cleanup(cr.renderer.Close)
			cr.SetScrollRegions(tt.scrollRegions)
			d := newRenderLoopDriver(t, cr)
			d.deliver(&RenderMsg{Typ: RenderMsgLayout, Layout: stackedPane80x23()})

			line := 0
			stream := func(lines int) {
				var chunk strings.Builder
				for range lines {
					line++
					fmt.Fprintf(&chunk, "%06d %s\r\n", line, strings.Repeat(string(rune('a'+line%26)), 60))
				}
				d.paneOutput(2, chunk.String())
				d.advance(20 * time.Millisecond)
			}
			stream(30)
			sent := len(d.frames)
			stream(2)

			last := strings.Join(d.frames[sent:], "")
			// Pane 2's content rows are screen rows 14-23 (1-based); the
			// cursor holds the last, so the band is 14-22.
			if got := strings.Contains(last, "\x1b7\x1b[14;22r\x1b[2S\x1b[r\x1b8"); got != tt.wantScrollOp {
				t.Fatalf("frame %q: scroll op present = %v, want %v", last, got, tt.wantScrollOp)
			}
		})
	}
}
