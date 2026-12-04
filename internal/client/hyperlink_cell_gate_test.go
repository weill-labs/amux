package client

import (
	"strings"
	"testing"

	"github.com/weill-labs/amux/internal/proto"
)

const hyperlinkTestOutput = "\033]8;;https://example.com\033\\test-link\033]8;;\033\\"

// The cell-grid render path must honour the hyperlink capability the same way
// the ANSI path does.
func TestPaneDataCellAtGatesHyperlinksOnCapability(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		caps     proto.ClientCapabilities
		wantLink string
	}{
		{name: "unsupported", caps: proto.ClientCapabilities{}, wantLink: ""},
		{name: "supported", caps: proto.ClientCapabilities{Hyperlinks: true}, wantLink: "https://example.com"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			emu := newTestVTEmulator(40, 4)
			if _, err := emu.Write([]byte(hyperlinkTestOutput)); err != nil {
				t.Fatalf("Write: %v", err)
			}

			live := &clientPaneData{emu: emu, caps: tt.caps}
			cell := live.CellAt(0, 0, true)
			if cell.Char != "t" || cell.Link.URL != tt.wantLink {
				t.Fatalf("live CellAt = char %q link %q, want char %q link %q", cell.Char, cell.Link.URL, "t", tt.wantLink)
			}

			snap, _, _ := capturePaneRenderSnapshot(emu, paneRenderSnapshotState{})
			captured := &snapshotPaneData{pane: snap, caps: tt.caps}
			cell = captured.CellAt(0, 0, true)
			if cell.Char != "t" || cell.Link.URL != tt.wantLink {
				t.Fatalf("snapshot CellAt = char %q link %q, want char %q link %q", cell.Char, cell.Link.URL, "t", tt.wantLink)
			}
		})
	}
}

func TestRenderDiffGatesHyperlinksOnCapability(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		caps     proto.ClientCapabilities
		wantOSC8 bool
	}{
		{name: "unsupported", caps: proto.ClientCapabilities{}, wantOSC8: false},
		{name: "supported", caps: proto.ClientCapabilities{Hyperlinks: true}, wantOSC8: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			cr := NewClientRenderer(80, 24)
			t.Cleanup(cr.renderer.Close)
			cr.SetCapabilities(tt.caps)
			cr.HandleLayout(twoPane80x23())
			cr.HandlePaneOutput(1, []byte(hyperlinkTestOutput))

			out := cr.RenderDiff()
			if !strings.Contains(out, "test-link") {
				t.Fatalf("RenderDiff output lacks the link text: %q", out)
			}
			if got := strings.Contains(out, "\033]8;"); got != tt.wantOSC8 {
				t.Fatalf("RenderDiff emits OSC 8 = %v, want %v: %q", got, tt.wantOSC8, out)
			}
		})
	}
}
