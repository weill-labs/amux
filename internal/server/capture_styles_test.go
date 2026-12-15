package server

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/weill-labs/amux/internal/mux"
	"github.com/weill-labs/amux/internal/proto"
)

// styledPromptOutput draws what Claude Code draws: a prompt with a dim
// suggestion, a typed word with a dim completion, and a coloured status line.
const styledPromptOutput = "❯\u00a0 \x1b[2mtake\x1b[m \x1b[2mthe\x1b[m \x1b[2msymlink\x1b[m \x1b[2mtest\x1b[m\r\n" +
	"❯\u00a0 make \x1b[2minstall\x1b[m\r\n" +
	"\x1b[1;38;2;203;166;247m main \x1b[m \x1b[30;42mok\x1b[m\r\n"

// styledPromptStyles is what capture lists for styledPromptOutput.
var styledPromptStyles = []string{
	"0:3 dim: take the symlink test",
	"1:8 dim: install",
	"2:1 bold fg=cba6f7: main",
	"2:7 fg=black bg=green: ok",
}

func newStyledCaptureSession(t *testing.T, scrolled bool) (*Server, *Session) {
	t.Helper()
	srv, sess, cleanup := newCommandTestSession(t)
	t.Cleanup(cleanup)
	pane := newStandaloneFakePane(1, "pane-1")
	pane.FeedOutput([]byte(styledPromptOutput))
	if scrolled {
		pane.FeedOutput([]byte(strings.Repeat("filler\r\n", 40)))
	}
	window := newTestWindowWithPanes(t, sess, 1, "main", pane)
	setSessionLayoutForTest(t, sess, window.ID, []*mux.Window{window}, pane)
	return srv, sess
}

func assertCaptureStyles(t *testing.T, label string, got, want []string) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Fatalf("%s:\n got %q\nwant %q", label, got, want)
	}
}

func TestCaptureJSONListsStyledText(t *testing.T) {
	t.Parallel()

	t.Run("pane", func(t *testing.T) {
		t.Parallel()
		srv, sess := newStyledCaptureSession(t, false)
		res := runTestCommand(t, srv, sess, "capture", "--format", "json", "pane-1")
		var pane proto.CapturePane
		if err := json.Unmarshal([]byte(res.output), &pane); err != nil {
			t.Fatalf("decode: %v\n%s %s", err, res.output, res.cmdErr)
		}
		assertCaptureStyles(t, "styles", pane.Styles, styledPromptStyles)
		if pane.HistoryStyles != nil {
			t.Fatalf("history_styles = %+v without --history", pane.HistoryStyles)
		}
	})

	t.Run("session", func(t *testing.T) {
		t.Parallel()
		srv, sess := newStyledCaptureSession(t, false)
		res := runTestCommand(t, srv, sess, "capture", "--format", "json")
		var capture proto.CaptureJSON
		if err := json.Unmarshal([]byte(res.output), &capture); err != nil || len(capture.Panes) != 1 {
			t.Fatalf("decode: %v\n%s %s", err, res.output, res.cmdErr)
		}
		assertCaptureStyles(t, "styles", capture.Panes[0].Styles, styledPromptStyles)
	})

	t.Run("pane history", func(t *testing.T) {
		t.Parallel()
		srv, sess := newStyledCaptureSession(t, true)
		res := runTestCommand(t, srv, sess, "capture", "--history", "--format", "json", "pane-1")
		var pane proto.CapturePane
		if err := json.Unmarshal([]byte(res.output), &pane); err != nil {
			t.Fatalf("decode: %v\n%s %s", err, res.output, res.cmdErr)
		}
		if len(pane.History) < 3 || !strings.HasPrefix(pane.History[0], "❯") {
			t.Fatalf("history = %q, want the prompt lines first", pane.History)
		}
		assertCaptureStyles(t, "history_styles", pane.HistoryStyles, styledPromptStyles)
		assertCaptureStyles(t, "styles", pane.Styles, nil)
	})

	t.Run("session history", func(t *testing.T) {
		t.Parallel()
		srv, sess := newStyledCaptureSession(t, true)
		res := runTestCommand(t, srv, sess, "capture", "--history", "--format", "json")
		var capture proto.CaptureJSON
		if err := json.Unmarshal([]byte(res.output), &capture); err != nil || len(capture.Panes) != 1 {
			t.Fatalf("decode: %v\n%s %s", err, res.output, res.cmdErr)
		}
		assertCaptureStyles(t, "history_styles", capture.Panes[0].HistoryStyles, styledPromptStyles)
	})

	t.Run("rewrap lists none", func(t *testing.T) {
		t.Parallel()
		srv, sess := newStyledCaptureSession(t, true)
		res := runTestCommand(t, srv, sess, "capture", "--history", "--rewrap", "40", "--format", "json", "pane-1")
		if strings.Contains(res.output, "styles") || res.cmdErr != "" {
			t.Fatalf("rewrapped capture lists styles or failed: %s %s", res.output, res.cmdErr)
		}
	})
}

// TestCaptureJSONNoStylesIsPlainJSON checks that --no-styles gives the JSON
// capture had before styles: the styled output with only its styles fields
// removed, byte for byte.
func TestCaptureJSONNoStylesIsPlainJSON(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		args    []string
		session bool
		history bool // scroll the styled lines into history
	}{
		{name: "pane", args: []string{"--format", "json", "pane-1"}},
		{name: "pane history", args: []string{"--history", "--format", "json", "pane-1"}, history: true},
		{name: "session", args: []string{"--format", "json"}, session: true},
		{name: "session history", args: []string{"--history", "--format", "json"}, session: true, history: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			srv, sess := newStyledCaptureSession(t, tt.history)
			styled := runTestCommand(t, srv, sess, "capture", tt.args...)
			plain := runTestCommand(t, srv, sess, "capture", append([]string{"--no-styles"}, tt.args...)...)
			if plain.cmdErr != "" || strings.Contains(plain.output, "styles") {
				t.Fatalf("--no-styles output lists styles or failed: %s %s", plain.output, plain.cmdErr)
			}

			var stripped any
			if tt.session {
				var capture proto.CaptureJSON
				if err := json.Unmarshal([]byte(styled.output), &capture); err != nil {
					t.Fatal(err)
				}
				for i := range capture.Panes {
					if capture.Panes[i].Styles == nil && capture.Panes[i].HistoryStyles == nil {
						t.Fatalf("styled capture lists no styles:\n%s", styled.output)
					}
					capture.Panes[i].Styles, capture.Panes[i].HistoryStyles = nil, nil
				}
				stripped = capture
			} else {
				var pane proto.CapturePane
				if err := json.Unmarshal([]byte(styled.output), &pane); err != nil {
					t.Fatal(err)
				}
				if pane.Styles == nil && pane.HistoryStyles == nil {
					t.Fatalf("styled capture lists no styles:\n%s", styled.output)
				}
				pane.Styles, pane.HistoryStyles = nil, nil
				stripped = pane
			}
			want, _ := json.MarshalIndent(stripped, "", "  ")
			if plain.output != string(want)+"\n" {
				t.Fatalf("--no-styles output differs from the styled output without styles:\n got %s\nwant %s", plain.output, want)
			}
		})
	}
}

func TestCaptureNoStylesRequiresJSON(t *testing.T) {
	t.Parallel()

	srv, sess := newStyledCaptureSession(t, false)
	for _, args := range [][]string{
		{"capture", "--no-styles", "pane-1"},
		{"capture", "--no-styles"},
		{"capture", "--history", "--no-styles", "pane-1"},
	} {
		res := runTestCommand(t, srv, sess, args[0], args[1:]...)
		if res.cmdErr != "--no-styles requires --format json" {
			t.Fatalf("%v: cmdErr = %q, output %q", args, res.cmdErr, res.output)
		}
	}
}
