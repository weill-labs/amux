package test

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/weill-labs/amux/internal/proto"
	"github.com/weill-labs/amux/internal/testutil"
)

// transcriptScript prints a transcript like an agent's, with paragraphs
// long enough to wrap, short lines and blank lines, then waits without a
// shell prompt that would redraw on resize.
func transcriptScript() string {
	return `#!/bin/bash
for i in $(seq 1 40); do
  printf '\033[1;3%dm*\033[0m turn %02d:' $((i % 8)) "$i"
  for j in $(seq 1 $((i % 7))); do printf ' words that wrap around the pane'; done
  printf '\n'
  if [ $((i % 5)) -eq 0 ]; then printf '\n'; fi
done
printf 'TRANSCRIPT-END\n'
exec sleep 600
`
}

func historyAndContent(capture proto.CapturePane) []string {
	rows := append(append([]string(nil), capture.History...), capture.Content...)
	for len(rows) > 0 && strings.TrimSpace(rows[len(rows)-1]) == "" {
		rows = rows[:len(rows)-1]
	}
	return rows
}

func paneWidth(t *testing.T, h *AmuxHarness) int {
	t.Helper()
	var capture proto.CaptureJSON
	testutil.MustUnmarshalJSON(t, []byte(h.runCmd("capture", "--format", "json")), &capture)
	if len(capture.Panes) != 1 || capture.Panes[0].Position == nil {
		t.Fatalf("capture has %d panes, want one with a position", len(capture.Panes))
	}
	return capture.Panes[0].Position.Width
}

// resizeTo resizes the window and waits for the pane to take the new width,
// returning its history capture.
func resizeTo(t *testing.T, h *AmuxHarness, cols, width int) proto.CapturePane {
	t.Helper()
	h.runCmd("resize-window", fmt.Sprint(cols), "24")
	waitForOutput(t, 10*time.Second, func() string {
		return fmt.Sprint(paneWidth(t, h))
	}, func(out string) bool { return out == fmt.Sprint(width) })
	return captureHistoryPaneFromAmux(t, h, "pane-1")
}

func TestResizeRewrapsHistoryAndRoundTripsTheTranscript(t *testing.T) {
	t.Parallel()

	h := newAmuxHarness(t)
	h.runCmd("resize-window", "80", "24")
	h.sendKeys(writeTestScript(t, "amux-transcript.sh", transcriptScript()), "Enter")
	if !h.waitFor("TRANSCRIPT-END", 10*time.Second) {
		t.Fatalf("transcript did not finish\nScreen:\n%s", h.captureOuter())
	}
	width := paneWidth(t, h)
	want := historyAndContent(captureHistoryPaneFromAmux(t, h, "pane-1"))

	wide := resizeTo(t, h, 120, width+40)
	if slices.Equal(historyAndContent(wide), want) {
		t.Fatal("history 40 columns wider is the same as before: it was not rewrapped")
	}
	resizeTo(t, h, 60, width-20)
	after := resizeTo(t, h, 80, width)

	if got := historyAndContent(after); !slices.Equal(got, want) {
		t.Fatalf("history and screen after widening, narrowing and going back differ from the original\ngot:\n%s\nwant:\n%s",
			strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// rewrappedTurns returns the transcript lines in the pane's history,
// joined back up where they soft-wrapped.
func rewrappedTurns(t *testing.T, h *AmuxHarness) []string {
	t.Helper()
	var capture proto.CapturePane
	testutil.MustUnmarshalJSON(t, []byte(h.runCmd("capture", "--history", "--rewrap", "300", "--format", "json", "pane-1")), &capture)
	var turns []string
	for _, line := range capture.History {
		if strings.Contains(line, " turn ") {
			turns = append(turns, line)
		}
	}
	return turns
}

func TestServerReloadKeepsHistorySoftWraps(t *testing.T) {
	t.Parallel()

	h := newAmuxHarness(t)
	h.runCmd("resize-window", "80", "24")
	h.sendKeys(writeTestScript(t, "amux-reload-transcript.sh", transcriptScript()), "Enter")
	if !h.waitFor("TRANSCRIPT-END", 10*time.Second) {
		t.Fatalf("transcript did not finish\nScreen:\n%s", h.captureOuter())
	}
	want := rewrappedTurns(t, h)
	if len(want) < 20 || !slices.ContainsFunc(want, func(line string) bool { return len(line) > 2*80 }) {
		t.Fatalf("history before reload = %q, want 20 or more turns, some wrapping twice", want)
	}

	h.runCmd("reload-server")
	if !h.waitFor("[pane-", 5*time.Second) {
		t.Fatalf("session did not recover after reload\nScreen:\n%s", h.captureOuter())
	}

	// History restored as plain text would come back cut into 80-column
	// rows that no longer join. The turn that was on the screen's edge may
	// come back in history, so only the turns that were in history are
	// compared.
	wantText := strings.Join(want, "\n")
	got := waitForOutput(t, 10*time.Second, func() string {
		return strings.Join(rewrappedTurns(t, h), "\n")
	}, func(out string) bool { return strings.HasPrefix(out, wantText) })
	if !strings.HasPrefix(got, wantText) {
		t.Fatalf("history after reload, rewrapped:\n%s\nwant it to start with:\n%s", got, wantText)
	}
}
