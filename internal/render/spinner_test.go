package render

import (
	"fmt"
	"image/color"
	"strings"
	"testing"
	"time"

	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
	"github.com/mattn/go-runewidth"
	"github.com/weill-labs/amux/internal/config"
	"github.com/weill-labs/amux/internal/mux"
	"github.com/weill-labs/amux/internal/vt"
)

func TestSpinnerGlyphCyclesThroughIconSetFrames(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		icons IconSet
		want  string
	}{
		{name: "unicode", icons: UnicodeIconSet(), want: "⣾⣽⣻⢿⡿⣟⣯⣷"},
		{name: "nerd", icons: NerdFontIconSet(), want: "⣾⣽⣻⢿⡿⣟⣯⣷"},
		{name: "ascii", icons: ASCIIIconSet(), want: `|/-\`},
		{name: "zero value is unicode", want: "⣾⣽⣻⢿⡿⣟⣯⣷"},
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
	icon := "\x1b[H\x1b[1;38;2;166;227;161;48;2;49;50;68m/"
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

// spinnerLook is one state of a pane whose status line the spinner tests draw.
type spinnerLook struct {
	style   string
	color   string // pane color; blue if empty
	active  bool
	lead    bool
	pressed bool
	idle    bool
	width   int // 12 if zero
	agent   string
}

// spinnerLookWidth is wide enough for the global bar, which would otherwise wrap
// in full frames and scroll the terminal.
const spinnerLookWidth = 60

func (l spinnerLook) draw(comp *Compositor, full bool, step int) string {
	pane := &statusPaneData{id: 1, name: "pane-1", color: l.color, lead: l.lead, idle: l.idle, agentKind: l.agent}
	if pane.color == "" {
		pane.color = config.BlueHex
	}
	width := l.width
	if width == 0 {
		width = 12
	}
	activeID := uint32(99)
	if l.active {
		activeID = 1
	}
	overlay := OverlayState{Spinner: &SpinnerOverlay{Step: step}}
	if l.pressed {
		overlay.PressedPaneID = 1
	}
	comp.SetStatusStyle(l.style)
	root := mux.NewLeafByID(1, 0, 0, width, 3)
	lookup := func(uint32) PaneData { return pane }
	if full {
		out, _ := comp.RenderFullWithOverlayStats(root, activeID, lookup, overlay, true)
		return out
	}
	out, _ := comp.RenderDiffWithOverlayDirtyStats(root, activeID, lookup, overlay, nil, true)
	return out
}

func newSpinnerLookCompositor() *Compositor {
	comp := NewCompositor(spinnerLookWidth, 4, "test")
	comp.TimeNow = func() time.Time { return time.Date(2026, time.December, 30, 12, 0, 0, 0, time.UTC) }
	return comp
}

func newSpinnerLookTerminal(t *testing.T) (screen *vt.Emulator, write func(string)) {
	t.Helper()
	screen = vt.NewEmulator(spinnerLookWidth, 4)
	t.Cleanup(func() { _ = screen.Close() })
	return screen, func(out string) {
		if _, err := screen.WriteString(out); err != nil {
			t.Fatalf("writing to the terminal: %v", err)
		}
	}
}

// describeStatusCells spells out the first n cells of the top row, such as
// "⣾ surface0 on green bold".
func describeStatusCells(screen *vt.Emulator, n int) string {
	names := map[string]string{
		config.GreenHex: "green", config.BlueHex: "blue", config.DimColorHex: "dim", config.TextColorHex: "text",
		config.Surface0Hex: "surface0", config.Surface1Hex: "surface1",
	}
	var cells []string
	for x := range n {
		cell := screen.CellAt(x, 0)
		char := cell.Content
		if char == powerlineRightSeparator {
			char = "arrow"
		}
		text := fmt.Sprintf("%s %s on %s", char, names[rgbHex(cell.Style.Fg)], names[rgbHex(cell.Style.Bg)])
		if cell.Style.Attrs&uv.AttrBold != 0 {
			text += " bold"
		}
		cells = append(cells, text)
	}
	return strings.Join(cells, " | ")
}

func rgbHex(c color.Color) string {
	if c == nil {
		return ""
	}
	r, g, b, _ := c.RGBA()
	return fmt.Sprintf("%02x%02x%02x", r>>8, g>>8, b>>8)
}

func TestSpinnerColors(t *testing.T) {
	t.Parallel()

	const compact, powerline = config.StatusStyleCompact, config.StatusStylePowerline
	tests := []struct {
		name string
		look spinnerLook
		want string // the first two cells while busy
	}{
		{name: "compact inactive", look: spinnerLook{style: compact}, want: "⣾ green on surface0 bold |    on surface0"},
		{name: "compact active", look: spinnerLook{style: compact, active: true}, want: "⣾ green on surface0 bold |    on surface0"},
		{name: "compact lead", look: spinnerLook{style: compact, lead: true}, want: "⣾ green on surface0 bold |    on surface0"},
		{name: "compact pressed", look: spinnerLook{style: compact, pressed: true}, want: "⣾ green on surface1 bold |    on surface1"},
		{name: "compact two columns", look: spinnerLook{style: compact, width: 2}, want: "⣾ green on surface0 bold | … dim on surface0"},

		{name: "powerline inactive", look: spinnerLook{style: powerline}, want: "⣾ surface0 on green bold | arrow green on surface1"},
		{name: "powerline active", look: spinnerLook{style: powerline, active: true}, want: "⣾ surface0 on green bold | arrow green on blue"},
		{name: "powerline lead", look: spinnerLook{style: powerline, lead: true}, want: "⣾ surface0 on green bold | arrow green on surface1"},
		{name: "powerline active lead", look: spinnerLook{style: powerline, active: true, lead: true}, want: "⣾ surface0 on green bold | arrow green on blue"},
		{name: "powerline green inactive", look: spinnerLook{style: powerline, color: config.GreenHex}, want: "⣾ surface0 on green bold | arrow green on surface1"},
		{name: "powerline green active", look: spinnerLook{style: powerline, color: config.GreenHex, active: true}, want: "⣾ surface0 on green bold |   surface0 on green bold"},
		{name: "powerline pressed", look: spinnerLook{style: powerline, pressed: true}, want: "⣾ surface0 on green bold | arrow green on surface0"},
		{name: "powerline two columns", look: spinnerLook{style: powerline, width: 2}, want: "⣾ surface0 on green bold | … surface0 on dim"},
		{name: "powerline three columns", look: spinnerLook{style: powerline, width: 3}, want: "⣾ surface0 on green bold | … surface0 on dim"},
	}
	for _, tt := range tests {
		for _, full := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/full=%v", tt.name, full), func(t *testing.T) {
				t.Parallel()

				comp := newSpinnerLookCompositor()
				screen, write := newSpinnerLookTerminal(t)
				idle := tt.look
				idle.idle = true

				write(idle.draw(comp, full, 0))
				before := screen.Render()

				write(tt.look.draw(comp, full, 0))
				if got := describeStatusCells(screen, 2); got != tt.want {
					t.Errorf("busy cells = %q, want %q", got, tt.want)
				}

				tick := comp.RenderSpinnerStep(1)
				if strings.Contains(tick, powerlineRightSeparator) {
					t.Errorf("tick redraws the arrow: %q", tick)
				}
				write(tick)
				if got, want := describeStatusCells(screen, 2), strings.Replace(tt.want, "⣾", "⣽", 1); got != want {
					t.Errorf("cells after a tick = %q, want %q", got, want)
				}

				write(idle.draw(comp, full, 1))
				if after := screen.Render(); after != before {
					t.Errorf("idle again:\n%q\nwant the screen from before:\n%q", after, before)
				}
			})
		}
	}
}

// TestSpinnerFollowsPaneStateChanges moves a pane between every two states
// with diff frames, and compares each screen with the state drawn afresh.
func TestSpinnerFollowsPaneStateChanges(t *testing.T) {
	t.Parallel()

	for _, style := range []string{config.StatusStyleCompact, config.StatusStylePowerline} {
		var looks []spinnerLook
		for bits := range 16 {
			for _, color := range []string{config.BlueHex, config.GreenHex} {
				looks = append(looks, spinnerLook{
					style: style, color: color,
					active: bits&1 != 0, lead: bits&2 != 0, pressed: bits&4 != 0, idle: bits&8 != 0,
				})
			}
		}
		for _, from := range looks {
			t.Run(fmt.Sprintf("%+v", from), func(t *testing.T) {
				t.Parallel()

				comp := newSpinnerLookCompositor()
				screen, write := newSpinnerLookTerminal(t)
				for step, to := range looks {
					write(from.draw(comp, false, step))
					write(to.draw(comp, false, step))

					fresh, writeFresh := newSpinnerLookTerminal(t)
					writeFresh(to.draw(newSpinnerLookCompositor(), false, step))
					if got, want := screen.Render(), fresh.Render(); got != want {
						t.Errorf("to %+v:\n%q\nwant\n%q", to, got, want)
					}
				}
			})
		}
	}
}
