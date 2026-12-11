package server

import (
	"slices"
	"testing"

	"github.com/weill-labs/amux/internal/config"
	"github.com/weill-labs/amux/internal/mux"
	"github.com/weill-labs/amux/internal/proto"
)

func TestSeedPaneHistoryPrefersPagesAndFallsBackToText(t *testing.T) {
	t.Parallel()

	newPane := func() *mux.Pane {
		return mux.NewPaneWithoutProcess(1, mux.PaneMeta{
			Name:  "pane-1",
			Host:  mux.DefaultHost,
			Color: config.AccentColor(0),
		}, 20, 1, proto.ScrollbackLimit{}, nil, nil, func(data []byte) (int, error) { return len(data), nil })
	}
	saved := newPane()
	saved.FeedOutput([]byte("from pages\r\nscreen"))
	pages := saved.CheckpointSnapshot(true).Packed

	tests := []struct {
		name  string
		pages []byte
		text  []string
		want  []string
	}{
		{name: "pages win over text", pages: pages, text: []string{"from text"}, want: []string{"from pages"}},
		{name: "unreadable pages fall back to text", pages: []byte("AMXH\x09"), text: []string{"from text"}, want: []string{"from text"}},
		{name: "a checkpoint from an older build has text only", text: []string{"from text"}, want: []string{"from text"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			sess := newSession("test-seed-history")
			stopCrashCheckpointLoop(t, sess)
			pane := newPane()

			sess.seedPaneHistory(pane, tt.pages, tt.text)

			if got := pane.ScrollbackLines(); !slices.Equal(got, tt.want) {
				t.Fatalf("history = %q, want %q", got, tt.want)
			}
		})
	}
}
