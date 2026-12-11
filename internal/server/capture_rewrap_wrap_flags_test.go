package server

import (
	"slices"
	"testing"

	caputil "github.com/weill-labs/amux/internal/capture"
	"github.com/weill-labs/amux/internal/config"
	"github.com/weill-labs/amux/internal/mux"
	"github.com/weill-labs/amux/internal/proto"
)

func TestCaptureRewrapJoinsOnlySoftWrappedRows(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		rows        int
		output      string
		wantHistory []string
		wantContent []string
	}{
		{
			// A row that exactly fills the width and then ends in a hard
			// newline must stay its own line. Guessing from the last cell
			// being filled joined it to the next row.
			name:        "full-width row then a hard newline",
			output:      "abcde\r\nfg\r\nlast",
			wantHistory: []string{"abcde", "fg"},
			wantContent: []string{"last"},
		},
		{
			name:        "soft-wrapped row",
			output:      "abcdefg\r\nlast",
			wantHistory: []string{"abcdefg"},
			wantContent: []string{"last"},
		},
		{
			// The blanks a soft-wrapped row ends with belong to the line,
			// in history and on the screen.
			name:        "soft wrap right after blanks",
			rows:        2,
			output:      "ab   cd\r\nef   gh",
			wantHistory: []string{"ab   cd"},
			wantContent: []string{"ef   gh"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			sess := newSession("test-rewrap-wrap-flags")
			stopCrashCheckpointLoop(t, sess)
			pane := mux.NewPaneWithoutProcess(1, mux.PaneMeta{
				Name:  "pane-1",
				Host:  mux.DefaultHost,
				Color: config.AccentColor(0),
			}, 5, max(tt.rows, 1), proto.ScrollbackLinesLimit(100), nil, nil, func(data []byte) (int, error) { return len(data), nil })
			pane.FeedOutput([]byte(tt.output))

			got := sess.buildServerCapturePane(capturePaneTarget{pane: pane}, caputil.Request{RewrapSpecified: true, RewrapWidth: 20}, true)

			if !slices.Equal(got.History, tt.wantHistory) {
				t.Fatalf("rewrapped history = %q, want %q", got.History, tt.wantHistory)
			}
			if !slices.Equal(got.Content, tt.wantContent) {
				t.Fatalf("rewrapped content = %q, want %q", got.Content, tt.wantContent)
			}
		})
	}
}
