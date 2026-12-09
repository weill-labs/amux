package server

import (
	"time"

	"github.com/weill-labs/amux/internal/mux"
	"github.com/weill-labs/amux/internal/proto"
)

const paneMetaUpdateAfterInputDelay = 150 * time.Millisecond

func (s *Session) broadcastPaneMetaUpdate(paneID uint32) {
	_, _ = enqueueSessionQueryOnState(s.context(), s, func(s *Session) (struct{}, error) {
		s.broadcastPaneMetaUpdateNow(paneID)
		return struct{}{}, nil
	})
}

func (s *Session) schedulePaneMetaUpdateAfterInput(paneID uint32) {
	time.AfterFunc(paneMetaUpdateAfterInputDelay, func() {
		s.broadcastPaneMetaUpdate(paneID)
	})
}

func (s *Session) broadcastScopedPaneMetaUpdatesNow() {
	seen := map[uint32]struct{}{}
	for _, cc := range s.ensureClientManager().snapshotClients() {
		if !cc.isPaneScoped() || cc.isBootstrapping() {
			continue
		}
		if _, ok := seen[cc.scopedPaneID]; ok {
			continue
		}
		seen[cc.scopedPaneID] = struct{}{}
		s.broadcastPaneMetaUpdateNow(cc.scopedPaneID)
	}
}

func (s *Session) broadcastPaneMetaUpdateNow(paneID uint32) {
	clients := s.scopedPaneClientsNow(paneID)
	if len(clients) == 0 {
		return
	}
	pane := s.findPaneByID(paneID)
	if pane == nil {
		return
	}
	msg := s.paneMetaUpdateMessage(pane)
	for _, cc := range clients {
		_ = cc.Send(msg)
	}
}

func (s *Session) scopedPaneClientsNow(paneID uint32) []*clientConn {
	var clients []*clientConn
	for _, cc := range s.ensureClientManager().snapshotClients() {
		if cc.isScopedToPane(paneID) && !cc.isBootstrapping() {
			clients = append(clients, cc)
		}
	}
	return clients
}

func (s *Session) hasScopedPaneClientsNow(paneID uint32) bool {
	for _, cc := range s.ensureClientManager().snapshotClients() {
		if cc.isScopedToPane(paneID) && !cc.isBootstrapping() {
			return true
		}
	}
	return false
}

func (s *Session) paneMetaUpdateMessage(pane *mux.Pane) *Message {
	return &Message{
		Type:           MsgTypePaneMetaUpdate,
		PaneID:         pane.ID,
		PaneMetaUpdate: s.paneMetaUpdate(pane),
	}
}

func (s *Session) paneMetaUpdate(pane *mux.Pane) *proto.PaneMetaUpdate {
	update := &proto.PaneMetaUpdate{
		GitBranch:     pane.Meta.GitBranch,
		PR:            pane.Meta.PR,
		TrackedPRs:    proto.CloneTrackedPRs(pane.Meta.TrackedPRs),
		TrackedIssues: proto.CloneTrackedIssues(pane.Meta.TrackedIssues),
	}
	_, sinceSnap := s.snapshotIdleFull()
	update.AgentStatus = s.paneAgentStatusFromState(pane, pane.AgentStatus(), sinceSnap, s.clock().Now())
	return update
}
