package client

import (
	"reflect"
	"testing"

	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
	"github.com/weill-labs/amux/internal/proto"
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
