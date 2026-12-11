package client

import (
	"reflect"
	"testing"

	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
	"github.com/weill-labs/amux/internal/proto"
	"github.com/weill-labs/amux/internal/vt"
)

func styledHistoryLine(text string, wrapped bool) proto.StyledLine {
	cells := make([]proto.Cell, len(text))
	for i, r := range text {
		cells[i] = proto.Cell{Char: string(r), Width: 1, Style: uv.Style{Fg: ansi.BasicColor(3)}}
	}
	return proto.StyledLine{Text: text, Cells: cells, Wrapped: wrapped}
}

func TestPaneHistoryIsSeededIntoTheEmulator(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		history []proto.StyledLine
		want    []string
	}{
		{
			// The server's pane was 10 columns wide; this one is 20, so
			// the soft-wrapped line joins up.
			name:    "soft-wrapped rows rewrap at the pane width",
			history: []proto.StyledLine{styledHistoryLine("0123456789", true), styledHistoryLine("abc", false), styledHistoryLine("end", false)},
			want:    []string{"0123456789abc", "end"},
		},
		{
			name:    "hard line breaks stay",
			history: []proto.StyledLine{styledHistoryLine("0123456789", false), styledHistoryLine("abc", false)},
			want:    []string{"0123456789", "abc"},
		},
		{
			name:    "plain-text rows from an older server",
			history: []proto.StyledLine{{Text: "plain"}, {Text: "界 wide"}},
			want:    []string{"plain", "界 wide"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			cr := NewClientRenderer(20, 4)
			t.Cleanup(cr.renderer.Close)
			cr.HandleLayout(singlePane20x3())

			cr.HandlePaneHistoryMessage(1, nil, tt.history)

			if got := cr.paneHistory(1); !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("history = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestSeededPaneHistoryKeepsStylesAndIsErasedByED3(t *testing.T) {
	t.Parallel()

	cr := NewClientRenderer(20, 4)
	t.Cleanup(cr.renderer.Close)
	cr.HandleLayout(singlePane20x3())
	cr.HandlePaneHistoryMessage(1, nil, []proto.StyledLine{styledHistoryLine("old", false)})

	buf, ok := cr.renderer.PaneBufferSnapshotStyled(1)
	if !ok || buf.ScrollbackCellAt(0, 0).Style.Fg != ansi.BasicColor(3) {
		t.Fatalf("seeded cell = %+v, want yellow", buf.ScrollbackCellAt(0, 0))
	}

	cr.HandlePaneOutput(1, []byte("\x1b[3J"))

	if got := cr.paneHistory(1); len(got) != 0 {
		t.Fatalf("history after ED 3 = %q, want none", got)
	}
}

// packedHistory returns rows of history in the vt scrollback binary format.
func packedHistory(rows ...string) []byte {
	emu := vt.NewEmulator(20, 1)
	for _, row := range rows {
		_, _ = emu.WriteString(row + "\r\n")
	}
	return emu.Scrollback().AppendBinary(nil)
}

func TestPackedPaneHistoryReplacesTheScrollbackOnceAllPiecesArrive(t *testing.T) {
	t.Parallel()

	cr := NewClientRenderer(20, 4)
	t.Cleanup(cr.renderer.Close)
	cr.HandleLayout(singlePane20x3())
	cr.HandlePaneHistoryMessage(1, []string{"stale"}, nil)
	pages := packedHistory("packed-1", "packed-2", "packed-3")
	half := len(pages) / 2

	// Bootstrap replay applies history chunks as appends; packed history
	// replaces all the same.
	applyAttachBootstrapReplayMessage(cr, attachBootstrapMessage{msg: &proto.Message{
		Type: proto.MsgTypePaneHistory, PaneID: 1, HistoryPages: pages[:half], HistoryPagesMore: true,
	}})
	if got := cr.paneHistory(1); !reflect.DeepEqual(got, []string{"stale"}) {
		t.Fatalf("history before the last piece = %q, want it unchanged", got)
	}
	applyAttachBootstrapReplayMessage(cr, attachBootstrapMessage{msg: &proto.Message{
		Type: proto.MsgTypePaneHistory, PaneID: 1, HistoryPages: pages[half:],
	}})

	if got, want := cr.paneHistory(1), []string{"packed-1", "packed-2", "packed-3"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("history = %q, want %q", got, want)
	}
}

func TestHandlePaneHistoryMsg(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		msg         *proto.Message
		appendChunk bool
		want        []string
	}{
		{name: "styled lines replace", msg: &proto.Message{PaneID: 1, History: []string{"new"}}, want: []string{"new"}},
		{name: "styled chunk appends", msg: &proto.Message{PaneID: 1, History: []string{"new"}}, appendChunk: true, want: []string{"old", "new"}},
		{name: "packed history replaces", msg: &proto.Message{PaneID: 1, HistoryPages: packedHistory("packed")}, appendChunk: true, want: []string{"packed"}},
		{name: "unreadable packed history leaves none", msg: &proto.Message{PaneID: 1, HistoryPages: []byte("AMXH\x09")}, want: nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			cr := NewClientRenderer(20, 4)
			t.Cleanup(cr.renderer.Close)
			cr.HandleLayout(singlePane20x3())
			cr.HandlePaneHistoryMessage(1, []string{"old"}, nil)
			tt.msg.Type = proto.MsgTypePaneHistory

			cr.HandlePaneHistoryMsg(tt.msg, tt.appendChunk)

			if got := cr.paneHistory(1); len(got)+len(tt.want) > 0 && !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("history = %q, want %q", got, tt.want)
			}
		})
	}
}
