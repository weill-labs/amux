package capture

import (
	"image/color"
	"strconv"
	"strings"

	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
	"github.com/weill-labs/amux/internal/proto"
)

// CellFields reads the cell at col of a row: its characters, width (0 for the
// second column of a wide character) and style.
type CellFields func(col int) (char string, width int, style uv.Style)

var ansiColorNames = [16]string{
	"black", "red", "green", "yellow", "blue", "magenta", "cyan", "white",
	"bright_black", "bright_red", "bright_green", "bright_yellow",
	"bright_blue", "bright_magenta", "bright_cyan", "bright_white",
}

// styleKey is the part of a cell's style a capture reports.
type styleKey struct {
	fg, bg                                               string
	bold, dim, italic, underline, reverse, strikethrough bool
}

func styleKeyOf(s uv.Style) styleKey {
	return styleKey{
		fg:            captureColor(s.Fg),
		bg:            captureColor(s.Bg),
		bold:          s.Attrs&uv.AttrBold != 0,
		dim:           s.Attrs&uv.AttrFaint != 0,
		italic:        s.Attrs&uv.AttrItalic != 0,
		underline:     s.Underline != uv.UnderlineNone,
		reverse:       s.Attrs&uv.AttrReverse != 0,
		strikethrough: s.Attrs&uv.AttrStrikethrough != 0,
	}
}

// showsOnSpace reports whether the style changes how a space looks.
func (k styleKey) showsOnSpace() bool {
	return k.bg != "" || k.reverse || k.underline || k.strikethrough
}

func captureColor(c color.Color) string {
	switch v := c.(type) {
	case nil:
		return ""
	case ansi.BasicColor:
		if int(v) < len(ansiColorNames) {
			return ansiColorNames[v]
		}
	case ansi.IndexedColor:
		if int(v) < len(ansiColorNames) {
			return ansiColorNames[v]
		}
	}
	return hexColor(c)
}

type styleSpan struct {
	col  int
	key  styleKey
	text strings.Builder
}

// String formats the style as capture lists it: attributes, then fg=<colour>
// and bg=<colour>, space-separated.
func (k styleKey) String() string {
	var parts []string
	for _, attr := range []struct {
		on   bool
		name string
	}{
		{k.bold, "bold"}, {k.dim, "dim"}, {k.italic, "italic"},
		{k.underline, "underline"}, {k.reverse, "reverse"}, {k.strikethrough, "strikethrough"},
	} {
		if attr.on {
			parts = append(parts, attr.name)
		}
	}
	if k.fg != "" {
		parts = append(parts, "fg="+k.fg)
	}
	if k.bg != "" {
		parts = append(parts, "bg="+k.bg)
	}
	return strings.Join(parts, " ")
}

// FormatStyle formats one styled stretch as "<row>:<col> <style>: <text>".
// The style never holds a colon, so the first ": " ends it.
func FormatStyle(row, col int, style, text string) string {
	return strconv.Itoa(row) + ":" + strconv.Itoa(col) + " " + style + ": " + text
}

// AppendRowStyles appends the styled stretches of one row of width cells to
// dst, formatted by FormatStyle. Cells of one style form one stretch, and
// default-style spaces between two stretches of the same style join them
// ("make install" in dim is one stretch even when the space between the
// words is unstyled), unless the style shows on spaces (a background,
// reverse, underline or strikethrough). Spaces at either end of a stretch are
// dropped when its style does not show on them, and blanks at the end of the
// row are never listed (as in content) unless reverse, like a drawn cursor.
func AppendRowStyles(dst []string, row, width int, cell CellFields) []string {
	var spans []*styleSpan
	end := 0 // columns from end on are trailing blanks
	for col := 0; col < width; col++ {
		char, w, style := cell(col)
		if w == 0 {
			continue // second column of a wide character
		}
		if char == "" {
			char = " "
		}
		key := styleKeyOf(style)
		if char != " " || key.reverse {
			end = col + w
		}
		if n := len(spans); n > 0 && spans[n-1].key == key {
			spans[n-1].text.WriteString(char)
			continue
		}
		span := &styleSpan{col: col, key: key}
		span.text.WriteString(char)
		spans = append(spans, span)
	}

	for i := 0; i < len(spans) && spans[i].col < end; i++ {
		span := spans[i]
		if span.key == (styleKey{}) {
			continue
		}
		// Join "<span><plain spaces><span of the same style>".
		for i+2 < len(spans) && !span.key.showsOnSpace() &&
			spans[i+1].key == (styleKey{}) && strings.Trim(spans[i+1].text.String(), " ") == "" &&
			spans[i+2].key == span.key {
			span.text.WriteString(spans[i+1].text.String())
			span.text.WriteString(spans[i+2].text.String())
			i += 2
		}
		text, col := span.text.String(), span.col
		spanEnd := width
		if i+1 < len(spans) {
			spanEnd = spans[i+1].col
		}
		if blanks := spanEnd - end; blanks > 0 {
			// The cells from end on are all blanks, one byte each.
			text = text[:len(text)-blanks]
		}
		if !span.key.showsOnSpace() {
			trimmed := strings.TrimLeft(text, " ")
			col += len(text) - len(trimmed)
			text = strings.TrimRight(trimmed, " ")
		}
		if text == "" {
			continue
		}
		dst = append(dst, FormatStyle(row, col, span.key.String(), text))
	}
	return dst
}

// StyledLineStyles returns the styled stretches of lines, row i being lines[i].
func StyledLineStyles(lines []proto.StyledLine) []string {
	var styles []string
	for row, line := range lines {
		styles = AppendRowStyles(styles, row, len(line.Cells), func(col int) (string, int, uv.Style) {
			c := line.Cells[col]
			return c.Char, c.Width, c.Style
		})
	}
	return styles
}
