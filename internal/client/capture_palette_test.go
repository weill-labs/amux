package client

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

func TestClientCaptureJSONPaletteIsOptIn(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		args    []string
		session bool
		want    [][]string
	}{
		{name: "pane", args: []string{"--client", "--format", "json", "pane-1"}, want: [][]string{defaultTerminalKeys}},
		{name: "pane with palette", args: []string{"--client", "--format", "json", "--palette", "pane-1"}, want: [][]string{paletteTerminalKeys}},
		{name: "session", args: []string{"--client", "--format", "json"}, session: true, want: [][]string{defaultTerminalKeys, defaultTerminalKeys}},
		{name: "session with palette", args: []string{"--client", "--format", "json", "--palette"}, session: true, want: [][]string{paletteTerminalKeys, paletteTerminalKeys}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			cr := NewClientRenderer(80, 24)
			cr.HandleLayout(twoPane80x23())
			cr.HandlePaneOutput(1, []byte("one"))
			cr.HandlePaneOutput(2, []byte("two"))

			for _, handler := range []struct {
				name   string
				handle func([]string, map[uint32]proto.PaneAgentStatus) *proto.Message
			}{
				{name: "client", handle: cr.HandleCaptureRequest},
				{name: "renderer", handle: cr.renderer.HandleCaptureRequest},
			} {
				msg := handler.handle(tt.args, nil)
				if msg.CmdErr != "" {
					t.Fatalf("%s: %s", handler.name, msg.CmdErr)
				}
				if got := terminalKeys(t, msg.CmdOutput, tt.session); !reflect.DeepEqual(got, tt.want) {
					t.Fatalf("%s: terminal keys = %q, want %q", handler.name, got, tt.want)
				}
			}
		})
	}
}

func TestClientCaptureJSONPaletteListsAll256Colors(t *testing.T) {
	t.Parallel()

	cr := NewClientRenderer(80, 24)
	cr.HandleLayout(twoPane80x23())
	cr.HandlePaneOutput(1, []byte("one"))
	msg := cr.HandleCaptureRequest([]string{"--client", "--format", "json", "--palette", "pane-1"}, nil)
	var pane proto.CapturePane
	if err := json.Unmarshal([]byte(msg.CmdOutput), &pane); err != nil {
		t.Fatalf("decode: %v\n%s %s", err, msg.CmdOutput, msg.CmdErr)
	}
	if got := len(pane.Terminal.Palette); got != 256 {
		t.Fatalf("palette len = %d, want 256", got)
	}
	if got, want := pane.Terminal.Palette[1], captureHexColor(ansi.IndexedColor(1)); got != want {
		t.Fatalf("palette[1] = %q, want %q", got, want)
	}
}
