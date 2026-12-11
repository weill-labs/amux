package capture

import (
	"reflect"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/weill-labs/amux/internal/proto"
)

func TestRewrapHistoryBuffer(t *testing.T) {
	t.Parallel()

	t.Run("rewraps live history and content but keeps base history raw", func(t *testing.T) {
		t.Parallel()

		base := []string{"persisted-narrow-fragment"}
		live := []HistoryLine{
			{Text: "01234567890123456789", Wrapped: true},
			{Text: "abcdefghij"},
			{Text: "short hard break"},
		}
		content := []HistoryLine{
			{Text: "01234567890123456789", Wrapped: true},
			{Text: "abcdefghij"},
			{Text: ""},
		}

		got := RewrapHistoryBuffer(base, live, content, proto.CaptureCursor{Row: 1, Col: 6}, 80)

		if want := []string{
			"persisted-narrow-fragment",
			"01234567890123456789abcdefghij",
			"short hard break",
		}; !reflect.DeepEqual(got.History, want) {
			t.Fatalf("History = %#v, want %#v", got.History, want)
		}
		if want := []string{"01234567890123456789abcdefghij", ""}; !reflect.DeepEqual(got.Content, want) {
			t.Fatalf("Content = %#v, want %#v", got.Content, want)
		}
		if got.Cursor.Row != 0 || got.Cursor.Col != 26 {
			t.Fatalf("Cursor = (%d,%d), want (0,26)", got.Cursor.Row, got.Cursor.Col)
		}
	})

	t.Run("joins only rows that soft-wrap", func(t *testing.T) {
		t.Parallel()

		// A row that fills the width but ends with a hard line break stays
		// its own line.
		live := []HistoryLine{
			{Text: "0123456789", Wrapped: true},
			{Text: "abcdefghij"},
			{Text: "ABCDEFGHIJ"},
			{Text: "KLMNOPQRST", Wrapped: true},
			{Text: "tail"},
		}

		got := RewrapHistoryBuffer(nil, live, nil, proto.CaptureCursor{}, 80)
		want := []string{
			"0123456789abcdefghij",
			"ABCDEFGHIJ",
			"KLMNOPQRSTtail",
		}
		if !reflect.DeepEqual(got.History, want) {
			t.Fatalf("History = %#v, want %#v", got.History, want)
		}
	})

	t.Run("keeps the blanks at the end of a soft-wrapped row", func(t *testing.T) {
		t.Parallel()

		live := []HistoryLine{
			NewHistoryLine("words at", true, 10),
			NewHistoryLine("the edge", false, 10),
		}

		got := RewrapHistoryBuffer(nil, live, nil, proto.CaptureCursor{}, 80)
		if want := []string{"words at  the edge"}; !reflect.DeepEqual(got.History, want) {
			t.Fatalf("History = %#v, want %#v", got.History, want)
		}
	})

	t.Run("rewraps unicode content with grapheme widths", func(t *testing.T) {
		t.Parallel()

		content := []HistoryLine{
			{Text: "界界界界界", Wrapped: true},
			{Text: "界界界界界"},
		}

		got := RewrapHistoryBuffer(nil, nil, content, proto.CaptureCursor{Row: 1, Col: 10}, 12)
		want := []string{"界界界界界界", "界界界界"}
		if !reflect.DeepEqual(got.Content, want) {
			t.Fatalf("Content = %#v, want %#v", got.Content, want)
		}
		if got.Cursor.Row != 1 || got.Cursor.Col != 8 {
			t.Fatalf("Cursor = (%d,%d), want (1,8)", got.Cursor.Row, got.Cursor.Col)
		}
	})

	t.Run("rewraps readable history and visible lines from narrow rows", func(t *testing.T) {
		t.Parallel()

		historyLine := "FIRST history narrow panes should rewrap cleanly for agents to read"
		visibleLine := "SECOND visible content should also rewrap cleanly for agents to read"
		live := wrappedHistoryRows(historyLine, 18)
		content := wrappedHistoryRows(visibleLine, 18)

		got := RewrapHistoryBuffer(nil, live, content, proto.CaptureCursor{
			Row: len(content) - 1,
			Col: ansi.StringWidth(content[len(content)-1].Text),
		}, 80)

		if want := []string{historyLine}; !reflect.DeepEqual(got.History, want) {
			t.Fatalf("History = %#v, want %#v", got.History, want)
		}
		if want := []string{visibleLine}; !reflect.DeepEqual(got.Content, want) {
			t.Fatalf("Content = %#v, want %#v", got.Content, want)
		}
	})

	t.Run("returns zero cursor for empty buffers", func(t *testing.T) {
		t.Parallel()

		got := RewrapHistoryBuffer(nil, nil, nil, proto.CaptureCursor{Row: 9, Col: 9}, 80)
		if got.Cursor.Row != 0 || got.Cursor.Col != 0 {
			t.Fatalf("Cursor = (%d,%d), want (0,0)", got.Cursor.Row, got.Cursor.Col)
		}
		if len(got.History) != 0 || len(got.Content) != 0 {
			t.Fatalf("History/Content = %#v/%#v, want empty", got.History, got.Content)
		}
	})

	t.Run("keeps logical lines unwrapped when target width is disabled", func(t *testing.T) {
		t.Parallel()

		content := []HistoryLine{
			{Text: "alpha"},
			{Text: "beta"},
		}

		got := RewrapHistoryBuffer(nil, nil, content, proto.CaptureCursor{Row: 1, Col: 2}, 0)
		if want := []string{"alpha", "beta"}; !reflect.DeepEqual(got.Content, want) {
			t.Fatalf("Content = %#v, want %#v", got.Content, want)
		}
		if got.Cursor.Row != 1 || got.Cursor.Col != 2 {
			t.Fatalf("Cursor = (%d,%d), want (1,2)", got.Cursor.Row, got.Cursor.Col)
		}
	})

	t.Run("counts prior wrapped content rows when remapping the cursor", func(t *testing.T) {
		t.Parallel()

		content := []HistoryLine{
			{Text: "abcdef"},
			{Text: "gh"},
		}

		got := RewrapHistoryBuffer(nil, nil, content, proto.CaptureCursor{Row: 1, Col: 1}, 3)
		if want := []string{"abc", "def", "gh"}; !reflect.DeepEqual(got.Content, want) {
			t.Fatalf("Content = %#v, want %#v", got.Content, want)
		}
		if got.Cursor.Row != 2 || got.Cursor.Col != 1 {
			t.Fatalf("Cursor = (%d,%d), want (2,1)", got.Cursor.Row, got.Cursor.Col)
		}
	})

	t.Run("counts empty prior content rows as one line when remapping the cursor", func(t *testing.T) {
		t.Parallel()

		content := []HistoryLine{
			{Text: ""},
			{Text: "next"},
		}

		got := RewrapHistoryBuffer(nil, nil, content, proto.CaptureCursor{Row: 1, Col: 0}, 3)
		if want := []string{"", "nex", "t"}; !reflect.DeepEqual(got.Content, want) {
			t.Fatalf("Content = %#v, want %#v", got.Content, want)
		}
		if got.Cursor.Row != 1 || got.Cursor.Col != 0 {
			t.Fatalf("Cursor = (%d,%d), want (1,0)", got.Cursor.Row, got.Cursor.Col)
		}
	})
}

func wrappedHistoryRows(text string, width int) []HistoryLine {
	rows := strings.Split(ansi.Hardwrap(text, width, true), "\n")
	lines := make([]HistoryLine, len(rows))
	for i, row := range rows {
		lines[i] = HistoryLine{
			Text:    row,
			Wrapped: i < len(rows)-1,
		}
	}
	return lines
}
