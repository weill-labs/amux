package server

import (
	"testing"

	"github.com/weill-labs/amux/internal/mux"
)

// mustSeedHistory seeds plain-text history, as a checkpoint from an older
// build restores it.
func mustSeedHistory(tb testing.TB, p *mux.Pane, lines []string) {
	tb.Helper()
	if err := p.SeedHistory(nil, lines); err != nil {
		tb.Fatalf("SeedHistory: %v", err)
	}
}
