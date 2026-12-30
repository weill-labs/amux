package render

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/mattn/go-runewidth"
	"github.com/weill-labs/amux/internal/config"
	"github.com/weill-labs/amux/internal/mux"
)

func TestSpinnerGlyphCyclesThroughIconSetFrames(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		icons IconSet
		want  string
	}{
		{name: "unicode", icons: UnicodeIconSet(), want: "⠋⠙⠹⠸⠼⠴⠦⠧⠇⠏"},
		{name: "nerd", icons: NerdFontIconSet(), want: "⠋⠙⠹⠸⠼⠴⠦⠧⠇⠏"},
		{name: "ascii", icons: ASCIIIconSet(), want: `|/-\`},
		{name: "zero value is unicode", want: "⠋⠙⠹⠸⠼⠴⠦⠧⠇⠏"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			frames := len([]rune(tt.want))
			var got strings.Builder
			for step := range frames {
				glyph := spinnerGlyph(tt.icons, step)
				if runewidth.StringWidth(glyph) != 1 || ansi.StringWidth(glyph) != 1 {
					t.Errorf("step %d: %q is not one cell wide", step, glyph)
				}
				got.WriteString(glyph)
			}
			if got.String() != tt.want {
				t.Errorf("frames = %q, want %q", got.String(), tt.want)
			}
			if first, wrapped := spinnerGlyph(tt.icons, 0), spinnerGlyph(tt.icons, frames); first != wrapped {
				t.Errorf("step %d = %q, want it to wrap to %q", frames, wrapped, first)
			}
			if last, before := spinnerGlyph(tt.icons, frames-1), spinnerGlyph(tt.icons, -1); last != before {
				t.Errorf("step -1 = %q, want %q", before, last)
			}
		})
	}

	if got := spinnerGlyph(IconSet{PaneBusy: "o"}, 3); got != "" {
		t.Errorf("icon set without spinner frames gives %q, want none", got)
	}
}

func spinnerTestPane(id uint32, idle bool) *statusPaneData {
	return &statusPaneData{id: id, name: "p", color: config.TextColorHex, idle: idle}
}

func TestSpinnerStepWritesOnlyIconAndCursor(t *testing.T) {
	t.Parallel()

	root := mux.NewLeafByID(1, 0, 0, 20, 4)
	pane := spinnerTestPane(1, false)
	comp := NewCompositor(20, 5, "test")
	comp.SetIconSet(ASCIIIconSet())
	lookup := func(uint32) PaneData { return pane }

	if got := comp.RenderSpinnerStep(1); got != "" {
		t.Fatalf("step before any frame wrote %q, want nothing", got)
	}
	_, stats := comp.RenderDiffWithOverlayDirtyStats(root, 1, lookup, OverlayState{Spinner: &SpinnerOverlay{}}, nil, true)
	if stats.SpinnerCells != 1 || comp.SpinnerCells() != 1 {
		t.Fatalf("spinner cells = %d (stats), %d; want 1", stats.SpinnerCells, comp.SpinnerCells())
	}
	if got := comp.RenderSpinnerStep(4); got != "" {
		t.Fatalf("step showing the glyph already drawn wrote %q, want nothing", got)
	}

	got := comp.RenderSpinnerStep(1)
	icon := "\x1b[H\x1b[38;2;205;214;244;48;2;49;50;68m/"
	want := HideCursor + Reset + icon + Reset + "\x1b[2;1H" + ShowCursor
	if got != want {
		t.Fatalf("spinner step wrote\n%q\nwant\n%q", got, want)
	}
}

func TestSpinnerSkipsPanesWithoutVisibleBusyIcon(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		root    *mux.LayoutCell
		idle    bool
		overlay OverlayState
		icons   IconSet
		want    int
	}{
		{name: "busy", root: mux.NewLeafByID(1, 0, 0, 20, 4), want: 1},
		{name: "idle", root: mux.NewLeafByID(1, 0, 0, 20, 4), idle: true},
		{name: "one column wide", root: mux.NewLeafByID(1, 0, 0, 1, 4)},
		{name: "below the layout", root: mux.NewLeafByID(1, 0, 4, 20, 4)},
		{name: "right of the screen", root: mux.NewLeafByID(1, 20, 0, 20, 4)},
		{name: "pane without data", root: mux.NewLeafByID(2, 0, 0, 20, 4)},
		{name: "icon set without frames", root: mux.NewLeafByID(1, 0, 0, 20, 4), icons: IconSet{PaneBusy: "o"}},
		{name: "chooser open", root: mux.NewLeafByID(1, 0, 0, 20, 4), overlay: OverlayState{Chooser: &ChooserOverlay{}}},
		{name: "message shown", root: mux.NewLeafByID(1, 0, 0, 20, 4), overlay: OverlayState{Message: "hi"}, want: 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			comp := NewCompositor(20, 5, "test")
			comp.SetIconSet(tt.icons)
			tt.overlay.Spinner = &SpinnerOverlay{}
			lookup := func(id uint32) PaneData {
				if id != 1 {
					return nil
				}
				return spinnerTestPane(1, tt.idle)
			}
			_, stats := comp.RenderDiffWithOverlayDirtyStats(tt.root, 1, lookup, tt.overlay, nil, true)
			if stats.SpinnerCells != tt.want {
				t.Fatalf("spinner cells = %d, want %d", stats.SpinnerCells, tt.want)
			}
		})
	}
}
