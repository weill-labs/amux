package server

import (
	"context"

	"github.com/weill-labs/amux/internal/mux"
)

// snapshotPaneHistoryScreensContext fans out per-pane snapshot work and writes the
// results back into a pre-sized slice by pane index so callers keep sess.Panes
// ordering even when snapshots complete out of order. Production callers pass
// a mux.Pane.CheckpointSnapshot wrapper, which is safe to run concurrently
// across distinct panes because each pane serializes emulator access through
// its own actor goroutine.
func snapshotPaneHistoryScreensContext(ctx context.Context, panes []*mux.Pane, snapshot paneHistoryScreenSnapshotFunc) ([]mux.CheckpointSnapshot, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if len(panes) == 0 {
		return nil, nil
	}

	type paneSnapshotResult struct {
		index int
		snap  mux.CheckpointSnapshot
	}

	ch := make(chan paneSnapshotResult, len(panes))
	for i, p := range panes {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		go func(index int, pane *mux.Pane) {
			ch <- paneSnapshotResult{index: index, snap: snapshot(pane)}
		}(i, p)
	}

	snapshots := make([]mux.CheckpointSnapshot, len(panes))
	for range panes {
		select {
		case r := <-ch:
			snapshots[r.index] = r.snap
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}

	return snapshots, nil
}
