package client

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/weill-labs/amux/internal/proto"
)

const clientStyledPromptOutput = "❯  \x1b[2mtake\x1b[m \x1b[2mthe\x1b[m \x1b[2msymlink\x1b[m \x1b[2mtest\x1b[m\r\n" +
	"❯  make \x1b[2minstall\x1b[m\r\n"

var clientStyledPromptStyles = []string{
	"0:3 dim: take the symlink test",
	"1:8 dim: install",
}

func TestClientCaptureJSONListsStyledText(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		args    []string
		session bool
		want    []string
	}{
		{name: "pane", args: []string{"--client", "--format", "json", "pane-1"}, want: clientStyledPromptStyles},
		{name: "session", args: []string{"--client", "--format", "json"}, session: true, want: clientStyledPromptStyles},
		{name: "pane without styles", args: []string{"--client", "--format", "json", "--no-styles", "pane-1"}},
		{name: "session without styles", args: []string{"--client", "--format", "json", "--no-styles"}, session: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			cr := NewClientRenderer(80, 24)
			cr.HandleLayout(twoPane80x23())
			cr.HandlePaneOutput(1, []byte(clientStyledPromptOutput))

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
				if tt.want == nil && strings.Contains(msg.CmdOutput, "styles") {
					t.Fatalf("%s: --no-styles output lists styles:\n%s", handler.name, msg.CmdOutput)
				}
				var pane proto.CapturePane
				if tt.session {
					var capture proto.CaptureJSON
					if err := json.Unmarshal([]byte(msg.CmdOutput), &capture); err != nil || len(capture.Panes) == 0 {
						t.Fatalf("%s: decode %v\n%s", handler.name, err, msg.CmdOutput)
					}
					pane = capture.Panes[0]
				} else if err := json.Unmarshal([]byte(msg.CmdOutput), &pane); err != nil {
					t.Fatalf("%s: decode %v\n%s", handler.name, err, msg.CmdOutput)
				}
				if !slices.Equal(pane.Styles, tt.want) {
					t.Fatalf("%s styles:\n got %q\nwant %q", handler.name, pane.Styles, tt.want)
				}
			}
		})
	}
}

func TestClientCaptureJSONWithHistoryListsScreenStylesAfterScrollback(t *testing.T) {
	t.Parallel()

	cr := NewClientRenderer(80, 24)
	cr.HandleLayout(twoPane80x23())
	cr.HandlePaneOutput(1, []byte(strings.Repeat("filler\r\n", 30)+clientStyledPromptOutput))

	var capture proto.CaptureJSON
	if err := json.Unmarshal([]byte(cr.renderer.CaptureJSONWithHistory(nil)), &capture); err != nil || len(capture.Panes) == 0 {
		t.Fatalf("decode: %v", err)
	}
	pane := capture.Panes[0]
	if len(pane.Styles) != 2 {
		t.Fatalf("styles = %+v, want the two prompt rows", pane.Styles)
	}
	last := len(pane.Content) - 1 // the empty row after the final newline
	want := []string{
		fmt.Sprintf("%d:3 dim: take the symlink test", last-2),
		fmt.Sprintf("%d:8 dim: install", last-1),
	}
	if !slices.Equal(pane.Styles, want) {
		t.Fatalf("styles = %q, want %q (content %q)", pane.Styles, want, pane.Content)
	}

	// The actor path (no published snapshot for the pane) lists the same.
	value, ok := cr.renderer.capturePaneValueFromActor(1, nil, captureOptions{history: true, styles: true})
	if !ok || !slices.Equal(value.Styles, want) {
		t.Fatalf("actor capture styles = %q, want %q", value.Styles, want)
	}
}
