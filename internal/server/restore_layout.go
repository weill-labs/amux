package server

import (
	"github.com/weill-labs/amux/internal/mux"
	"github.com/weill-labs/amux/internal/proto"
)

// restoreWindows rebuilds the session's windows from a checkpoint layout.
// Windows whose panes were all dropped during restore are skipped, and the
// active/previous window IDs are repointed when they named a skipped window.
func (s *Session) restoreWindows(layout proto.LayoutSnapshot, paneMap map[uint32]*mux.Pane) {
	restored := make(map[uint32]bool, len(layout.Windows))
	for _, ws := range layout.Windows {
		w := mux.RebuildWindowFromSnapshot(ws, layout.Width, layout.Height, paneMap)
		if w == nil {
			continue
		}
		s.Windows = append(s.Windows, w)
		restored[w.ID] = true
	}

	s.ActiveWindowID = layout.ActiveWindowID
	if !restored[s.ActiveWindowID] {
		s.ActiveWindowID = 0
		if len(s.Windows) > 0 {
			s.ActiveWindowID = s.Windows[0].ID
		}
	}
	s.PreviousWindowID = layout.PreviousWindowID
	if !restored[s.PreviousWindowID] || s.PreviousWindowID == s.ActiveWindowID {
		s.PreviousWindowID = 0
	}
}

// logDroppedProxyPane records a mirror pane that restore no longer rebuilds.
func (s *Session) logDroppedProxyPane(kind string, paneID uint32, paneName string) {
	s.logger.Warn("dropped remote mirror pane during restore",
		"event", "checkpoint_restore",
		"checkpoint_kind", kind,
		"pane_id", paneID,
		"pane_name", paneName,
	)
}
