package server

import (
	"encoding/json"
	"maps"
	"reflect"
	"slices"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/weill-labs/amux/internal/proto"
)

// terminalKeys returns the keys of each pane's terminal object in a JSON
// capture, for one pane or a whole session.
func terminalKeys(t *testing.T, output string, session bool) [][]string {
	t.Helper()
	type rawPane struct {
		Terminal map[string]json.RawMessage `json:"terminal"`
	}
	var panes []rawPane
	if session {
		var capture struct {
			Panes []rawPane `json:"panes"`
		}
		if err := json.Unmarshal([]byte(output), &capture); err != nil {
			t.Fatalf("decode: %v\n%s", err, output)
		}
		panes = capture.Panes
	} else {
		var pane rawPane
		if err := json.Unmarshal([]byte(output), &pane); err != nil {
			t.Fatalf("decode: %v\n%s", err, output)
		}
		panes = []rawPane{pane}
	}
	keys := make([][]string, len(panes))
	for i, pane := range panes {
		keys[i] = slices.Sorted(maps.Keys(pane.Terminal))
	}
	return keys
}

var (
	defaultTerminalKeys = []string{"alt_screen", "background_color", "cursor_color", "foreground_color", "mouse"}
	paletteTerminalKeys = []string{"alt_screen", "background_color", "cursor_color", "foreground_color", "mouse", "palette"}
)

func TestCaptureJSONPaletteIsOptIn(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		args    []string
		session bool
		want    [][]string
	}{
		{name: "pane", args: []string{"--format", "json", "pane-1"}, want: [][]string{defaultTerminalKeys}},
		{name: "pane with palette", args: []string{"--format", "json", "--palette", "pane-1"}, want: [][]string{paletteTerminalKeys}},
		{name: "pane history", args: []string{"--history", "--format", "json", "pane-1"}, want: [][]string{defaultTerminalKeys}},
		{name: "pane history with palette", args: []string{"--history", "--format", "json", "--palette", "pane-1"}, want: [][]string{paletteTerminalKeys}},
		{name: "session", args: []string{"--format", "json"}, session: true, want: [][]string{defaultTerminalKeys}},
		{name: "session with palette", args: []string{"--format", "json", "--palette"}, session: true, want: [][]string{paletteTerminalKeys}},
		{name: "session history", args: []string{"--history", "--format", "json"}, session: true, want: [][]string{defaultTerminalKeys}},
		{name: "session history with palette", args: []string{"--history", "--format", "json", "--palette"}, session: true, want: [][]string{paletteTerminalKeys}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			srv, sess := newStyledCaptureSession(t, false)
			res := runTestCommand(t, srv, sess, "capture", tt.args...)
			if res.cmdErr != "" {
				t.Fatal(res.cmdErr)
			}
			if got := terminalKeys(t, res.output, tt.session); !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("terminal keys = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestCaptureJSONPaletteListsAll256Colors(t *testing.T) {
	t.Parallel()

	srv, sess := newStyledCaptureSession(t, false)
	res := runTestCommand(t, srv, sess, "capture", "--format", "json", "--palette", "pane-1")
	var pane proto.CapturePane
	if err := json.Unmarshal([]byte(res.output), &pane); err != nil {
		t.Fatalf("decode: %v\n%s %s", err, res.output, res.cmdErr)
	}
	if got := len(pane.Terminal.Palette); got != 256 {
		t.Fatalf("palette len = %d, want 256", got)
	}
	if got, want := pane.Terminal.Palette[2], testCaptureHexColor(ansi.IndexedColor(2)); got != want {
		t.Fatalf("palette[2] = %q, want %q", got, want)
	}
}
