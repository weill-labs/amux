package server

import (
	"encoding/json"
	"strings"
	"time"

	caputil "github.com/weill-labs/amux/internal/capture"
	"github.com/weill-labs/amux/internal/mux"
	"github.com/weill-labs/amux/internal/proto"
)

type capturePaneTarget struct {
	pane        *mux.Pane
	columnIndex int
	inWindow    bool
	active      bool
	zoomed      bool
	lead        bool
}

func (s *Session) resolveCapturePaneTargetForActor(actorPaneID uint32, ref string) (capturePaneTarget, error) {
	return enqueueSessionQueryOnState(s.context(), s, func(s *Session) (capturePaneTarget, error) {
		pane, w, err := s.resolvePaneAcrossWindowsForActor(actorPaneID, ref)
		if err != nil {
			return capturePaneTarget{}, err
		}
		activeWindow := s.activeWindow()
		columnIndex := 0
		if w != nil {
			if idx, err := w.ColumnIndexForPaneID(pane.ID); err == nil {
				columnIndex = idx
			}
		}
		return capturePaneTarget{
			pane:        pane,
			columnIndex: columnIndex,
			inWindow:    w != nil,
			active:      activeWindow != nil && activeWindow.ActivePane != nil && activeWindow.ActivePane.ID == pane.ID,
			zoomed:      activeWindow != nil && activeWindow.ZoomedPaneID == pane.ID,
			lead:        activeWindow != nil && activeWindow.LeadPaneID == pane.ID,
		}, nil
	})
}

func (s *Session) buildServerCapturePane(target capturePaneTarget, req caputil.Request, includeHistory bool) proto.CapturePane {
	// --rewrap rewraps the text, so its rows no longer match the cells.
	styles := caputil.IncludeStyles(req) && !req.RewrapSpecified
	var textSnap mux.CaptureSnapshot
	if styles {
		textSnap = target.pane.CaptureSnapshotStyled(includeHistory)
	} else {
		textSnap = target.pane.CaptureSnapshot()
	}
	cursor := caputil.CursorFromState(textSnap.CursorCol, textSnap.CursorRow, textSnap.CursorHidden, textSnap.Terminal)
	history := textSnap.History
	content := textSnap.Content
	if req.RewrapSpecified {
		liveHistory := make([]caputil.HistoryLine, len(textSnap.LiveHistory))
		for i, line := range textSnap.LiveHistory {
			liveHistory[i] = caputil.NewHistoryLine(line.Text, line.Wrapped, textSnap.Width)
		}
		contentRows := make([]caputil.HistoryLine, len(textSnap.ContentRows))
		for i, line := range textSnap.ContentRows {
			contentRows[i] = caputil.NewHistoryLine(line.Text, line.Wrapped, textSnap.Width)
		}
		rewrapped := caputil.RewrapHistoryBuffer(textSnap.BaseHistory, liveHistory, contentRows, cursor, req.RewrapWidth)
		history = rewrapped.History
		content = rewrapped.Content
		cursor = rewrapped.Cursor
	}
	if !includeHistory {
		history = nil
	}

	// Gather fresh CWD for capture (pure getter, no mutation).
	captureCwd, _ := target.pane.DetectCwdBranch()

	capturePane := caputil.BuildPane(caputil.PaneInput{
		ID:            target.pane.ID,
		Name:          target.pane.Meta.Name,
		Active:        target.active,
		Lead:          target.lead,
		Zoomed:        target.zoomed,
		Host:          target.pane.Meta.Host,
		Task:          target.pane.Meta.Task,
		Color:         target.pane.Meta.Color,
		ColumnIndex:   target.columnIndex,
		Cwd:           captureCwd,
		GitBranch:     target.pane.Meta.GitBranch,
		PR:            target.pane.Meta.PR,
		KV:            mux.CloneMetaKV(mux.NormalizedMetaKV(target.pane.Meta)),
		TrackedPRs:    target.pane.Meta.TrackedPRs,
		TrackedIssues: target.pane.Meta.TrackedIssues,
		Cursor:        cursor,
		Terminal:      caputil.TerminalFromState(textSnap.Terminal, caputil.IncludePalette(req)),
		Content:       content,
		History:       history,
	}, s.captureAgentStatus([]*mux.Pane{target.pane}))
	if styles {
		capturePane.Styles = caputil.StyledLineStyles(textSnap.StyledContent)
		if includeHistory {
			capturePane.HistoryStyles = caputil.StyledLineStyles(textSnap.StyledHistory)
		}
	}
	if !target.inWindow {
		capturePane.Active = false
		capturePane.Zoomed = false
	}
	return capturePane
}

func (s *Session) capturePaneDirect(args []string, target capturePaneTarget) *proto.Message {
	req := caputil.ParseArgs(args)
	if err := caputil.ValidateScreenRequest(req); err != nil {
		return &proto.Message{Type: proto.MsgTypeCmdResult, CmdErr: err.Error()}
	}

	capturePane := s.buildServerCapturePane(target, req, false)

	switch {
	case req.FormatJSON:
		out, _ := json.MarshalIndent(capturePane, "", "  ")
		return &proto.Message{Type: proto.MsgTypeCmdResult, CmdOutput: string(out) + "\n"}
	case req.IncludeANSI:
		return &proto.Message{Type: proto.MsgTypeCmdResult, CmdOutput: target.pane.Render() + "\n"}
	default:
		return &proto.Message{Type: proto.MsgTypeCmdResult, CmdOutput: strings.Join(caputil.TrimOuterBlankRows(capturePane.Content), "\n") + "\n"}
	}
}

func (s *Session) captureHistory(actorPaneID uint32, args []string) *proto.Message {
	req := caputil.ParseArgs(args)
	if err := caputil.ValidateHistoryRequest(req); err != nil {
		return &proto.Message{Type: proto.MsgTypeCmdResult, CmdErr: err.Error()}
	}

	target, err := s.resolveCapturePaneTargetForActor(actorPaneID, req.PaneRef)
	if err != nil {
		return &proto.Message{Type: proto.MsgTypeCmdResult, CmdErr: err.Error()}
	}
	capturePane := s.buildServerCapturePane(target, req, true)

	if req.FormatJSON {
		out, _ := json.MarshalIndent(capturePane, "", "  ")
		return &proto.Message{Type: proto.MsgTypeCmdResult, CmdOutput: string(out) + "\n"}
	}

	lines := append(append([]string{}, capturePane.History...), capturePane.Content...)
	lines = caputil.TrimTrailingBlankRows(lines)
	return &proto.Message{Type: proto.MsgTypeCmdResult, CmdOutput: strings.Join(lines, "\n") + "\n"}
}

func (s *Session) captureAgentStatus(panes []*mux.Pane) map[uint32]proto.PaneAgentStatus {
	if len(panes) == 0 {
		return nil
	}

	agentStatus := make(map[uint32]proto.PaneAgentStatus, len(panes))
	localPanes := panes

	// Fetch AgentStatus for all panes concurrently — each call forks
	// pgrep/ps subprocesses that take 50-200ms, so sequential iteration
	// over 20+ panes creates multi-second stalls.
	type agentResult struct {
		paneID uint32
		status mux.AgentStatus
	}
	ch := make(chan agentResult, len(localPanes))
	for _, p := range localPanes {
		go func(p *mux.Pane) {
			ch <- agentResult{paneID: p.ID, status: p.AgentStatus()}
		}(p)
	}
	statuses := make(map[uint32]mux.AgentStatus, len(localPanes))
	for range localPanes {
		r := <-ch
		statuses[r.paneID] = r.status
	}

	_, sinceSnap := s.ensureIdleTracker().SnapshotFull()
	now := s.clock().Now()
	for _, p := range localPanes {
		agentStatus[p.ID] = s.paneAgentStatusFromState(p, statuses[p.ID], sinceSnap, now)
	}
	return agentStatus
}

func (s *Session) paneAgentStatusFromState(p *mux.Pane, st mux.AgentStatus, sinceSnap map[uint32]time.Time, now time.Time) proto.PaneAgentStatus {
	idle := s.paneIdleStatus(p.ID, p.CreatedAt(), now)
	pas := proto.PaneAgentStatus{
		Exited:         st.Idle,
		ExitedSince:    formatRFC3339Time(st.IdleSince),
		CurrentCommand: st.CurrentCommand,
		Idle:           idle.idle,
		IdleSince:      formatRFC3339Time(idle.idleSince),
		LastOutput:     formatRFC3339Time(idle.lastOutput),
	}
	if st.Idle {
		pas.CurrentCommand = p.ShellName()
	}
	if idle.idle {
		if t, ok := sinceSnap[p.ID]; ok {
			pas.IdleSince = formatRFC3339Time(t)
		}
	}
	return pas
}
