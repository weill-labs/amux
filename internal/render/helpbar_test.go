package render

import (
	"strings"
	"testing"

	uv "github.com/charmbracelet/ultraviolet"
	"github.com/muesli/termenv"
	"github.com/weill-labs/amux/internal/config"
)

func helpGridRow(g *ScreenGrid, y int) string {
	var b strings.Builder
	for x := 0; x < g.Width; x++ {
		cell := g.Get(x, y)
		if cell.Width == 0 {
			continue
		}
		b.WriteString(cell.Char)
	}
	return b.String()
}

func TestHelpBarCellsClipStyleAndKeepTop(t *testing.T) {
	t.Parallel()

	overlay := &HelpBarOverlay{Lines: [][]HelpSpan{
		{{Text: "Title", Style: HelpSpanTitle}, {Text: " ───────────", Style: HelpSpanRule}},
		{{Text: "Panes", Style: HelpSpanSection}},
		{{Text: "x  ", Style: HelpSpanKey}, {Text: "Kill 界 pane", Style: HelpSpanDesc}},
		{{Text: "dropped when short"}},
	}}
	g := NewScreenGrid(10, 4) // room for 3 panel rows above the global bar
	buildHelpBarCells(g, overlay)

	want := []string{"Title ────", "Panes     ", "x  Kill 界"}
	for y, row := range want {
		if got := helpGridRow(g, y); got != row {
			t.Errorf("row %d = %q, want %q", y, got, row)
		}
	}

	tests := []struct {
		name  string
		x, y  int
		color string
		bold  bool
	}{
		{name: "title", x: 0, y: 0, color: config.TextColorHex, bold: true},
		{name: "rule", x: 6, y: 0, color: config.DimColorHex},
		{name: "section", x: 0, y: 1, color: config.MauveHex, bold: true},
		{name: "key", x: 0, y: 2, color: config.TextColorHex, bold: true},
		{name: "description", x: 3, y: 2, color: config.Subtext0Hex},
	}
	for _, tt := range tests {
		cell := g.Get(tt.x, tt.y)
		if cell.Style.Fg != hexToColor(tt.color) {
			t.Errorf("%s fg = %v, want %s", tt.name, cell.Style.Fg, tt.color)
		}
		if got := cell.Style.Attrs&uv.AttrBold != 0; got != tt.bold {
			t.Errorf("%s bold = %v, want %v", tt.name, got, tt.bold)
		}
	}
	if fill := g.Get(9, 1); fill.Char != " " || fill.Style.Fg != nil {
		t.Errorf("padding cell = %+v, want an unstyled space", fill)
	}
}

func TestHelpBarCellsIgnoreMissingInputs(t *testing.T) {
	t.Parallel()

	buildHelpBarCells(nil, &HelpBarOverlay{Lines: [][]HelpSpan{{{Text: "x"}}}})
	g := NewScreenGrid(10, 1)
	buildHelpBarCells(g, &HelpBarOverlay{Lines: [][]HelpSpan{{{Text: "x"}}}})
	if got := helpGridRow(g, 0); strings.Contains(got, "x") {
		t.Errorf("one-row grid has no room above the global bar, got %q", got)
	}
	if got := buildHelpBarLineCells(0, []HelpSpan{{Text: "x"}}); got != nil {
		t.Errorf("zero-width line = %v, want nil", got)
	}
	if got := helpBarRowCount(nil); got != 0 {
		t.Errorf("helpBarRowCount(nil) = %d, want 0", got)
	}
}

func TestRenderHelpBarANSIClipsAndPads(t *testing.T) {
	t.Parallel()

	overlay := &HelpBarOverlay{Lines: [][]HelpSpan{
		{{Text: "x  ", Style: HelpSpanKey}, {Text: "Kill pane", Style: HelpSpanDesc}},
		{},
	}}
	var buf strings.Builder
	renderHelpBarWithProfile(&buf, 8, 3, overlay, termenv.TrueColor)
	grid := MaterializeGrid(buf.String(), 8, 3)
	lines := strings.Split(grid, "\n")
	if lines[0] != "x  Kill" {
		t.Errorf("row 1 = %q, want the line clipped to 8 columns", lines[0])
	}
	if lines[1] != "" {
		t.Errorf("row 2 = %q, want a blank line", lines[1])
	}
	if !strings.Contains(buf.String(), strings.Repeat(" ", 8)) {
		t.Errorf("blank line should be padded to the full width to clear old content: %q", buf.String())
	}
	if !strings.Contains(buf.String(), Bold) {
		t.Errorf("ANSI output should make keys bold: %q", buf.String())
	}

	var empty strings.Builder
	renderHelpBarWithProfile(&empty, 0, 3, overlay, termenv.TrueColor)
	if empty.Len() != 0 {
		t.Errorf("zero width should write nothing, got %q", empty.String())
	}
}
