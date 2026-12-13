package render

import (
	"strings"

	"github.com/charmbracelet/lipgloss"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"
	"github.com/weill-labs/amux/internal/config"
)

func helpBarRowCount(overlay *HelpBarOverlay) int {
	if overlay == nil {
		return 0
	}
	return len(overlay.Lines)
}

// helpBarVisibleLines returns the panel lines that fit above the global bar,
// keeping the top of the panel (its title) when the terminal is too short.
func helpBarVisibleLines(overlay *HelpBarOverlay, height int) [][]HelpSpan {
	if overlay == nil || height < 2 {
		return nil
	}
	lines := overlay.Lines
	if len(lines) > height-1 {
		lines = lines[:height-1]
	}
	return lines
}

func helpSpanColorHex(style HelpSpanStyle) string {
	switch style {
	case HelpSpanRule:
		return config.DimColorHex
	case HelpSpanSection:
		return config.MauveHex
	case HelpSpanDesc:
		return config.Subtext0Hex
	default:
		return config.TextColorHex
	}
}

func helpSpanBold(style HelpSpanStyle) bool {
	return style == HelpSpanTitle || style == HelpSpanSection || style == HelpSpanKey
}

func helpSpanCellStyle(style HelpSpanStyle) uv.Style {
	cellStyle := uv.Style{Fg: hexToColor(helpSpanColorHex(style))}
	if helpSpanBold(style) {
		cellStyle.Attrs |= uv.AttrBold
	}
	return cellStyle
}

func helpSpanLipGlossStyle(style HelpSpanStyle) lipgloss.Style {
	return lipgloss.NewStyle().
		Inline(true).
		Foreground(hexToLipGlossColor(helpSpanColorHex(style))).
		Bold(helpSpanBold(style))
}

// clipHelpSpans cuts a line of spans to at most width terminal columns.
func clipHelpSpans(spans []HelpSpan, width int) ([]HelpSpan, int) {
	clipped := make([]HelpSpan, 0, len(spans))
	used := 0
	for _, span := range spans {
		if used >= width {
			break
		}
		text := ansi.Truncate(span.Text, width-used, "")
		if text == "" {
			continue
		}
		clipped = append(clipped, HelpSpan{Text: text, Style: span.Style})
		used += ansi.StringWidth(text)
	}
	return clipped, used
}

func buildHelpBarLineCells(width int, spans []HelpSpan) []ScreenCell {
	if width <= 0 {
		return nil
	}
	clipped, used := clipHelpSpans(spans, width)
	cells := make([]ScreenCell, 0, width)
	for _, span := range clipped {
		cells = appendStyledCells(cells, span.Text, helpSpanCellStyle(span.Style))
	}
	if fill := width - used; fill > 0 {
		cells = appendStyledCells(cells, strings.Repeat(" ", fill), uv.Style{})
	}
	return cells
}

func buildHelpBarCells(g *ScreenGrid, overlay *HelpBarOverlay) {
	if g == nil {
		return
	}
	lines := helpBarVisibleLines(overlay, g.Height)
	startY := g.Height - 1 - len(lines)
	for rowIdx, line := range lines {
		cells := buildHelpBarLineCells(g.Width, line)
		for i := 0; i < g.Width && i < len(cells); i++ {
			g.Set(i, startY+rowIdx, cells[i])
		}
	}
}

func renderHelpBarWithProfile(buf *strings.Builder, width, height int, overlay *HelpBarOverlay, profile termenv.Profile) {
	if width <= 0 {
		return
	}
	lines := helpBarVisibleLines(overlay, height)
	startY := height - len(lines)
	for rowIdx, line := range lines {
		writeCursorTo(buf, startY+rowIdx, 1)
		clipped, used := clipHelpSpans(line, width)
		for _, span := range clipped {
			writeStyledTextWithProfile(buf, helpSpanLipGlossStyle(span.Style), span.Text, profile)
		}
		buf.WriteString(Reset)
		if fill := width - used; fill > 0 {
			buf.WriteString(strings.Repeat(" ", fill))
		}
	}
}
