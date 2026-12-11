package server

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/weill-labs/amux/internal/mux"
)

func TestSnapshotPaneHistoryScreensPreservesInputOrder(t *testing.T) {
	t.Parallel()

	panes := []*mux.Pane{
		{ID: 1},
		{ID: 2},
		{ID: 3},
	}
	delays := map[uint32]time.Duration{
		1: 40 * time.Millisecond,
		2: 0,
		3: 10 * time.Millisecond,
	}

	snapshots, err := snapshotPaneHistoryScreensContext(context.Background(), panes, func(p *mux.Pane) mux.CheckpointSnapshot {
		time.Sleep(delays[p.ID])
		return mux.CheckpointSnapshot{History: []string{fmt.Sprintf("history-%d", p.ID)}, Screen: fmt.Sprintf("screen-%d", p.ID), Seq: uint64(p.ID)}
	})
	if err != nil {
		t.Fatalf("snapshotPaneHistoryScreensContext: %v", err)
	}

	if len(snapshots) != len(panes) {
		t.Fatalf("len(snapshotPaneHistoryScreensContext(...)) = %d, want %d", len(snapshots), len(panes))
	}

	for i, p := range panes {
		if got := snapshots[i].History; len(got) != 1 || got[0] != fmt.Sprintf("history-%d", p.ID) {
			t.Fatalf("snapshots[%d].history = %v, want [history-%d]", i, got, p.ID)
		}
		if got := snapshots[i].Screen; got != fmt.Sprintf("screen-%d", p.ID) {
			t.Fatalf("snapshots[%d].screen = %q, want screen-%d", i, got, p.ID)
		}
	}
}

func TestSnapshotPaneHistoryScreensContextReturnsDeadlineExceeded(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()

	_, err := snapshotPaneHistoryScreensContext(ctx, []*mux.Pane{{ID: 1}}, func(*mux.Pane) mux.CheckpointSnapshot {
		time.Sleep(time.Second)
		return mux.CheckpointSnapshot{History: []string{"late"}, Screen: "late"}
	})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("snapshotPaneHistoryScreensContext() error = %v, want context deadline exceeded", err)
	}
}
