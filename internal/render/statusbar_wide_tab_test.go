package render

import (
	"testing"
	"time"

	"github.com/weill-labs/amux/internal/config"
)

// Tab hit-testing must use the same column widths the bar is painted with, so
// wide runes in a window name do not shift later tabs.
func TestGlobalBarWindowAtColumnMatchesPaintedWideTabs(t *testing.T) {
	t.Parallel()

	windows := []WindowInfo{
		{Index: 1, Name: "日本語", IsActive: true},
		{Index: 2, Name: "b"},
	}
	const width = 80

	for _, style := range []string{config.StatusStyleCompact, config.StatusStylePowerline} {
		t.Run(style, func(t *testing.T) {
			t.Parallel()

			g := NewScreenGrid(width, 1)
			buildGlobalBarCellsWithStyle(g, "test", 2, width, 0, windows, "", time.Unix(0, 0), style)

			// Map each painted column to the window whose tab label owns it by
			// walking the painted cells for "1:日本語" and "2:b".
			want := make(map[int]int)
			col := globalBarTitlePrefixVisibleWidth
			for _, tab := range []struct {
				index int
				label string
			}{{1, "1:日本語"}, {2, "2:b"}} {
				if got := g.Get(col, 0).Char; got != string(tab.label[0]) {
					t.Fatalf("painted column %d = %q, want start of %q", col, got, tab.label)
				}
				labelWidth := len(appendStyledCells(nil, tab.label, g.Get(col, 0).Style))
				for i := 0; i < labelWidth; i++ {
					want[col+i] = tab.index
				}
				col += labelWidth + 1
			}

			for x := 0; x < width; x++ {
				got, ok := GlobalBarWindowAtColumn(windows, x)
				wantIndex, wantOK := want[x]
				if ok != wantOK || (ok && got.Index != wantIndex) {
					t.Fatalf("GlobalBarWindowAtColumn(x=%d) = (%d, %v), want (%d, %v)", x, got.Index, ok, wantIndex, wantOK)
				}
			}
		})
	}
}

func TestGlobalBarLeftVisibleWidthUsesDisplayWidth(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		sessionName string
		windows     []WindowInfo
		want        int
	}{
		{name: "wide session name", sessionName: "日本", want: globalBarTitlePrefixVisibleWidth + 4 + 1},
		{name: "ascii session name", sessionName: "main", want: globalBarTitlePrefixVisibleWidth + 4 + 1},
		{
			name:    "wide window tabs",
			windows: []WindowInfo{{Index: 1, Name: "日本語"}, {Index: 2, Name: "b"}},
			want:    globalBarTitlePrefixVisibleWidth + (8 + 1) + (3 + 1) + 2,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := globalBarLeftVisibleWidth(tt.sessionName, tt.windows); got != tt.want {
				t.Fatalf("globalBarLeftVisibleWidth() = %d, want %d", got, tt.want)
			}
		})
	}
}
