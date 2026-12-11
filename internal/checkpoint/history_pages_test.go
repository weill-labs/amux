package checkpoint

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// TestReadOlderCheckpointWithTextHistory reads a checkpoint written by a
// build from before HistoryPages: hot reload from such a build must still
// restore its plain-text history.
func TestReadOlderCheckpointWithTextHistory(t *testing.T) {
	t.Parallel()

	data, err := os.ReadFile("testdata/server-checkpoint-v2-text-history.gob")
	if err != nil {
		t.Fatal(err)
	}
	// Read consumes the file it reads.
	path := filepath.Join(t.TempDir(), "checkpoint.gob")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}

	cp, err := Read(path)
	if err != nil {
		t.Fatalf("Read: %v", err)
	}

	if len(cp.Panes) != 1 {
		t.Fatalf("panes = %d, want 1", len(cp.Panes))
	}
	pane := cp.Panes[0]
	if want := []string{"saved by an older build", "\x1b-free plain text"}; !slices.Equal(pane.History, want) {
		t.Fatalf("History = %q, want %q", pane.History, want)
	}
	if pane.HistoryPages != nil {
		t.Fatalf("HistoryPages = %d bytes, want none from an older build", len(pane.HistoryPages))
	}
}

func TestHistoryPagesRoundTrip(t *testing.T) {
	t.Parallel()

	cp := &ServerCheckpoint{
		Version: ServerCheckpointVersion,
		Panes: []PaneCheckpoint{{
			ID:           1,
			History:      []string{"text"},
			HistoryPages: []byte("AMXH\x01packed"),
		}},
	}
	path, err := Write(cp)
	if err != nil {
		t.Fatalf("Write: %v", err)
	}

	got, err := Read(path)
	if err != nil {
		t.Fatalf("Read: %v", err)
	}

	if pages := string(got.Panes[0].HistoryPages); pages != "AMXH\x01packed" {
		t.Fatalf("HistoryPages = %q, want %q", pages, "AMXH\x01packed")
	}
	if !slices.Equal(got.Panes[0].History, []string{"text"}) {
		t.Fatalf("History = %q, want [text]", got.Panes[0].History)
	}
}
