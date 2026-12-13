package client

import (
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mattn/go-runewidth"
	"github.com/weill-labs/amux/internal/config"
	"github.com/weill-labs/amux/internal/render"
)

var updateHelpGoldens = flag.Bool("update", false, "rewrite testdata/help_panel_*.golden")

// helpPanelGolden renders panel lines as plain text, then a style map with one
// letter per column: T title, R rule, S section, K key, D description,
// '.' plain text.
func helpPanelGolden(lines [][]render.HelpSpan) string {
	letters := map[render.HelpSpanStyle]string{
		render.HelpSpanText:    ".",
		render.HelpSpanTitle:   "T",
		render.HelpSpanRule:    "R",
		render.HelpSpanSection: "S",
		render.HelpSpanKey:     "K",
		render.HelpSpanDesc:    "D",
	}
	var text, styles strings.Builder
	for _, line := range lines {
		var styleLine strings.Builder
		for _, span := range line {
			text.WriteString(span.Text)
			styleLine.WriteString(strings.Repeat(letters[span.Style], runewidth.StringWidth(span.Text)))
		}
		text.WriteString("\n")
		styles.WriteString(strings.TrimRight(styleLine.String(), ".") + "\n")
	}
	return text.String() + "--- styles ---\n" + styles.String()
}

func assertHelpPanelGolden(t *testing.T, name, actual string) {
	t.Helper()
	path := filepath.Join("testdata", name)
	if *updateHelpGoldens {
		if err := os.MkdirAll("testdata", 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(actual), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("reading %s: %v (run with -update)\nactual:\n%s", path, err, actual)
	}
	if actual != string(want) {
		t.Fatalf("%s mismatch\n--- want ---\n%s\n--- got ---\n%s", path, want, actual)
	}
}

func customHelpKeybindings() *config.Keybindings {
	kb := config.DefaultKeybindings()
	kb.Prefix = 0x02 // C-b
	delete(kb.Bindings, 'q')
	kb.Bindings['g'] = config.Binding{Action: "display-panes"}
	delete(kb.Bindings, 'h') // focus left unbound: the row must stop claiming it
	kb.Bindings['v'] = config.Binding{Action: "split", Args: []string{"v", "--focus"}}
	return kb
}

func TestHelpPanelGoldens(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		kb     *config.Keybindings
		width  int
		height int
	}{
		{name: "help_panel_wide.golden", kb: config.DefaultKeybindings(), width: 196, height: 50},
		{name: "help_panel_medium.golden", kb: config.DefaultKeybindings(), width: 90, height: 50},
		{name: "help_panel_narrow.golden", kb: config.DefaultKeybindings(), width: 50, height: 80},
		{name: "help_panel_short.golden", kb: config.DefaultKeybindings(), width: 90, height: 20},
		{name: "help_panel_custom_keys.golden", kb: customHelpKeybindings(), width: 120, height: 50},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			overlay := buildHelpBar(tt.kb).renderOverlay(tt.width, tt.height)
			if overlay == nil {
				t.Fatal("renderOverlay returned nil")
			}
			for i, line := range overlay.Lines {
				width := 0
				for _, span := range line {
					width += runewidth.StringWidth(span.Text)
				}
				if width > tt.width {
					t.Fatalf("line %d is %d columns, wider than %d", i, width, tt.width)
				}
			}
			if max := helpPanelMaxLines(tt.height); len(overlay.Lines) > max {
				t.Fatalf("panel has %d lines, want at most %d", len(overlay.Lines), max)
			}
			assertHelpPanelGolden(t, tt.name, helpPanelGolden(overlay.Lines))
		})
	}
}

func TestHelpPanelReflowsToFewerColumnsWhenNarrow(t *testing.T) {
	t.Parallel()

	sections := buildHelpBar(config.DefaultKeybindings()).sections
	tests := []struct {
		width       int
		wantColumns int
	}{
		{width: 200, wantColumns: len(sections)},
		{width: 90, wantColumns: 3},
		{width: 70, wantColumns: 2},
		{width: 40, wantColumns: 1},
		{width: 5, wantColumns: 1}, // nothing fits: one stacked column, clipped by the renderer
	}
	for _, tt := range tests {
		if got := len(chooseHelpColumns(sections, tt.width)); got != tt.wantColumns {
			t.Errorf("chooseHelpColumns(width %d) = %d columns, want %d", tt.width, got, tt.wantColumns)
		}
	}
	if got := chooseHelpColumns(nil, 80); got != nil {
		t.Errorf("chooseHelpColumns(nil) = %v, want nil", got)
	}
}

func TestHelpPanelFitsHeight(t *testing.T) {
	t.Parallel()

	bar := buildHelpBar(config.DefaultKeybindings())
	full := layoutHelpPanel(bar, 196, 0)
	tests := []struct {
		name      string
		maxLines  int
		wantLines int
		wantLast  string
	}{
		{name: "no limit keeps spacing and footer", maxLines: 0, wantLines: len(full), wantLast: "? / esc  close"},
		{name: "one row short drops spacing lines", maxLines: len(full) - 1, wantLines: len(full) - 2, wantLast: "? / esc  close"},
		{name: "shorter cuts the columns", maxLines: 6, wantLines: 6, wantLast: "more rows; enlarge the terminal"},
		{name: "one row keeps the title", maxLines: 1, wantLines: 1, wantLast: "Keyboard shortcuts"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			lines := layoutHelpPanel(bar, 196, tt.maxLines)
			if len(lines) != tt.wantLines {
				t.Fatalf("got %d lines, want %d", len(lines), tt.wantLines)
			}
			var last strings.Builder
			for _, span := range lines[len(lines)-1] {
				last.WriteString(span.Text)
			}
			if !strings.Contains(last.String(), tt.wantLast) {
				t.Fatalf("last line = %q, want it to contain %q", last.String(), tt.wantLast)
			}
		})
	}
}

func TestHelpPanelEmptyInputs(t *testing.T) {
	t.Parallel()

	var nilBar *helpBarState
	if got := nilBar.renderOverlay(80, 40); got != nil {
		t.Errorf("nil state renderOverlay = %v, want nil", got)
	}
	if got := buildHelpBar(nil); got != nil {
		t.Errorf("buildHelpBar(nil) = %v, want nil", got)
	}
	if got := buildHelpBar(&config.Keybindings{Bindings: map[byte]config.Binding{}}); got != nil {
		t.Errorf("buildHelpBar(no bindings) = %v, want nil", got)
	}
	if got := buildHelpBar(config.DefaultKeybindings()).renderOverlay(0, 40); got != nil {
		t.Errorf("renderOverlay(width 0) = %v, want nil", got)
	}
	if got := helpPanelMaxLines(0); got != 0 {
		t.Errorf("helpPanelMaxLines(0) = %d, want 0 (no limit)", got)
	}
	if got := helpPanelMaxLines(3); got != 1 {
		t.Errorf("helpPanelMaxLines(3) = %d, want 1", got)
	}
}

func TestHelpBarDisplayOnlyAndDismiss(t *testing.T) {
	t.Parallel()

	cr := buildTestRenderer(t)
	if !cr.ShowHelpBar(config.DefaultKeybindings()) {
		t.Fatal("ShowHelpBar should succeed")
	}
	if !cr.HelpBarActive() {
		t.Fatal("HelpBarActive should be true after ShowHelpBar")
	}

	cr.RenderDiff()

	display := cr.CaptureDisplay()
	for _, want := range []string{"Keyboard shortcuts", "Panes", "Kill pane", "Close window", "New window"} {
		if !strings.Contains(display, want) {
			t.Fatalf("display capture should include %q in the help panel, got:\n%s", want, display)
		}
	}

	plain := cr.Capture(true)
	if strings.Contains(plain, "Keyboard shortcuts") {
		t.Fatalf("plain capture should not include the client-local help panel, got:\n%s", plain)
	}

	if !cr.HideHelpBar() {
		t.Fatal("HideHelpBar should report a state change")
	}
	if cr.HelpBarActive() {
		t.Fatal("HelpBarActive should be false after HideHelpBar")
	}
}

func TestHelpBarConsumedEvents(t *testing.T) {
	t.Parallel()

	kb := config.DefaultKeybindings()

	tests := []struct {
		name  string
		input []byte
		want  int
	}{
		{name: "empty input", want: 0},
		{name: "single dismiss key", input: []byte{'?'}, want: 1},
		{name: "escape dismisses", input: []byte{0x1b}, want: 1},
		{name: "prefix question toggles", input: []byte{kb.Prefix, '?'}, want: 2},
		{name: "prefix other key replays full prefix sequence", input: []byte{kb.Prefix, 'x'}, want: 0},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := helpBarConsumedEvents(decodeInputEvents(tt.input), kb); got != tt.want {
				t.Fatalf("helpBarConsumedEvents(%q) = %d, want %d", tt.input, got, tt.want)
			}
		})
	}
}
