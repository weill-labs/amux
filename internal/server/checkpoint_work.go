package server

import (
	"time"

	"github.com/weill-labs/amux/internal/checkpoint"
	"github.com/weill-labs/amux/internal/mux"
	"github.com/weill-labs/amux/internal/proto"
)

type paneHistoryScreenSnapshotFunc func(*mux.Pane) mux.CheckpointSnapshot

// reloadPaneSnapshot is a pane's history and screen for a reload
// checkpoint: the reload restores the packed history, styles included.
func reloadPaneSnapshot(p *mux.Pane) mux.CheckpointSnapshot { return p.CheckpointSnapshot(true) }

// crashPaneSnapshot is a pane's history and screen for a crash checkpoint,
// which is written every few seconds and keeps the plain-text rows only.
func crashPaneSnapshot(p *mux.Pane) mux.CheckpointSnapshot { return p.CheckpointSnapshot(false) }

type reloadCheckpointWork struct {
	cp    *checkpoint.ServerCheckpoint
	panes []checkpointPaneWork
}

type crashCheckpointWork struct {
	cp    *checkpoint.CrashCheckpoint
	panes []checkpointPaneWork
}

type checkpointPaneWork struct {
	pane         *mux.Pane
	id           uint32
	meta         mux.PaneMeta
	manualBranch bool
	cols         int
	rows         int
	createdAt    time.Time
	ptmxFd       int
	pid          int
}

func (w checkpointPaneWork) paneCheckpoint(snapshot mux.CheckpointSnapshot) checkpoint.PaneCheckpoint {
	return checkpoint.PaneCheckpoint{
		ID:           w.id,
		Meta:         w.meta,
		ManualBranch: w.manualBranch,
		PtmxFd:       w.ptmxFd,
		PID:          w.pid,
		Cols:         w.cols,
		Rows:         w.rows,
		History:      snapshot.History,
		HistoryPages: snapshot.Packed,
		Screen:       snapshot.Screen,
		CreatedAt:    w.createdAt,
	}
}

func (w checkpointPaneWork) crashPaneState(snapshot mux.CheckpointSnapshot) checkpoint.CrashPaneState {
	return checkpoint.CrashPaneState{
		ID:           w.id,
		Meta:         w.meta,
		ManualBranch: w.manualBranch,
		Cols:         w.cols,
		Rows:         w.rows,
		History:      snapshot.History,
		Screen:       snapshot.Screen,
		CreatedAt:    w.createdAt,
	}
}

func (s *Session) collectCheckpointPaneWork() []checkpointPaneWork {
	work := make([]checkpointPaneWork, len(s.Panes))
	for i, p := range s.Panes {
		cols, rows := s.checkpointPaneDimensions(p.ID)
		item := checkpointPaneWork{
			pane:         p,
			id:           p.ID,
			meta:         cloneCheckpointPaneMeta(p.Meta),
			manualBranch: p.MetaManualBranch(),
			cols:         cols,
			rows:         rows,
			createdAt:    p.CreatedAt(),
		}
		item.ptmxFd = p.PtmxFd()
		item.pid = p.ProcessPid()
		work[i] = item
	}
	return work
}

func (s *Session) checkpointPaneDimensions(paneID uint32) (int, int) {
	for _, w := range s.Windows {
		if cell := w.Root.FindPane(paneID); cell != nil {
			return cell.W, mux.PaneContentHeight(cell.H)
		}
	}
	return 0, 0
}

func checkpointPaneRefs(work []checkpointPaneWork) []*mux.Pane {
	panes := make([]*mux.Pane, len(work))
	for i := range work {
		panes[i] = work[i].pane
	}
	return panes
}

func cloneCheckpointPaneMeta(meta mux.PaneMeta) mux.PaneMeta {
	meta.KV = mux.CloneMetaKV(meta.KV)
	meta.TrackedPRs = proto.CloneTrackedPRs(meta.TrackedPRs)
	meta.TrackedIssues = proto.CloneTrackedIssues(meta.TrackedIssues)
	return meta
}
