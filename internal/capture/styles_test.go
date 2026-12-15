package capture

import (
	"slices"
	"testing"

	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
	"github.com/weill-labs/amux/internal/mux"
	"github.com/weill-labs/amux/internal/proto"
)

// rowStyles writes output into an emulator and returns the styled stretches
// of its first row.
func rowStyles(t *testing.T, width int, output string) []string {
	t.Helper()
	emu := mux.NewVTEmulatorWithScrollback(width, 2, 10)
	if _, err := emu.Write([]byte(output)); err != nil {
		t.Fatal(err)
	}
	return AppendRowStyles(nil, 0, width, func(col int) (string, int, uv.Style) {
		cell := emu.CellAt(col, 0)
		if cell == nil {
			return " ", 1, uv.Style{}
		}
		return cell.Content, cell.Width, cell.Style
	})
}

func TestAppendRowStyles(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		width  int
		output string
		want   []string
	}{
		{
			name:   "plain row lists nothing",
			width:  20,
			output: "hello world",
			want:   nil,
		},
		{
			name:   "claude prompt with a dim suggestion",
			width:  40,
			output: "❯  \x1b[2mtake\x1b[m \x1b[2mthe\x1b[m \x1b[2msymlink\x1b[m \x1b[2mtest\x1b[m",
			want:   []string{"0:3 dim: take the symlink test"},
		},
		{
			name:   "typed text then a dim completion",
			width:  40,
			output: "❯  make \x1b[2minstall\x1b[m",
			want:   []string{"0:8 dim: install"},
		},
		{
			name:   "status line colours",
			width:  40,
			output: "\x1b[1;38;2;203;166;247m main \x1b[m \x1b[30;42mok\x1b[m \x1b[38;5;208mwarn\x1b[m \x1b[91mERR\x1b[m",
			want: []string{
				"0:1 bold fg=cba6f7: main",
				"0:7 fg=black bg=green: ok",
				"0:10 fg=ff8700: warn",
				"0:15 fg=bright_red: ERR",
			},
		},
		{
			name:   "spaces join only a style that does not show on them",
			width:  40,
			output: "\x1b[4ma\x1b[m \x1b[4mb\x1b[m \x1b[3mc\x1b[m  \x1b[3md\x1b[m",
			want: []string{
				"0:0 underline: a",
				"0:2 underline: b",
				"0:4 italic: c  d",
			},
		},
		{
			name:   "styled spaces that show are kept and dim spaces are not",
			width:  20,
			output: "\x1b[7m \x1b[m x\x1b[2m   \x1b[m\x1b[44m  x\x1b[m",
			want: []string{
				"0:0 reverse:  ",
				"0:6 bg=blue:   x",
			},
		},
		{
			name:   "blanks at the end of the row are not listed",
			width:  20,
			output: "\x1b[44mab  \x1b[m\x1b[4m   \x1b[m\x1b[2m  \x1b[m",
			want:   []string{"0:0 bg=blue: ab"},
		},
		{
			name:   "a reverse block at the end of the row is listed",
			width:  20,
			output: "\x1b[2mtyped\x1b[m\x1b[7m \x1b[m",
			want:   []string{"0:0 dim: typed", "0:5 reverse:  "},
		},
		{
			name:   "wide characters take two columns and appear once",
			width:  20,
			output: "\x1b[1m日本\x1b[m \x1b[9mx\x1b[m",
			want: []string{
				"0:0 bold: 日本",
				"0:5 strikethrough: x",
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := rowStyles(t, tt.width, tt.output); !slices.Equal(got, tt.want) {
				t.Fatalf("styles:\n got %q\nwant %q", got, tt.want)
			}
		})
	}
}

func TestCaptureColorNames(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		color any
		want  string
	}{
		{name: "none", color: nil, want: ""},
		{name: "basic", color: ansi.BasicColor(1), want: "red"},
		{name: "bright", color: ansi.BasicColor(8), want: "bright_black"},
		{name: "indexed low", color: ansi.IndexedColor(4), want: "blue"},
		{name: "indexed high", color: ansi.IndexedColor(231), want: "ffffff"},
		{name: "rgb", color: ansi.RGBColor{R: 0x99, G: 0x99, B: 0x99}, want: "999999"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var got string
			switch c := tt.color.(type) {
			case nil:
				got = captureColor(nil)
			case ansi.BasicColor:
				got = captureColor(c)
			case ansi.IndexedColor:
				got = captureColor(c)
			case ansi.RGBColor:
				got = captureColor(c)
			}
			if got != tt.want {
				t.Fatalf("captureColor = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestStyledLineStyles(t *testing.T) {
	t.Parallel()

	dim := uv.Style{Attrs: uv.AttrFaint}
	lines := []proto.StyledLine{
		{Cells: []proto.Cell{{Char: "a", Width: 1}}},
		{Cells: []proto.Cell{{Char: "x", Width: 1}, {Char: "y", Width: 1, Style: dim}}},
	}
	if got, want := StyledLineStyles(lines), []string{"1:1 dim: y"}; !slices.Equal(got, want) {
		t.Fatalf("styles = %q, want %q", got, want)
	}
}
