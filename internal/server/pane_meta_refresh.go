package server

import (
	"context"
	"time"

	"github.com/weill-labs/amux/internal/agentsession"
	"github.com/weill-labs/amux/internal/mux"
)

const (
	// paneMetaProbeInterval is the shortest gap between checks of a busy
	// pane's foreground process group. A check is one ioctl.
	paneMetaProbeInterval = time.Second
	// paneMetaRefreshInterval is how often a pane that stays busy is detected
	// again although its foreground process group is the same: Codex creates
	// its session log some time after it starts, and /new switches logs.
	paneMetaRefreshInterval = 30 * time.Second
	// paneMetaMaxConcurrent bounds the detections running at once in a
	// session, so refreshing every pane after a restore does not start a git
	// process per pane at the same moment.
	paneMetaMaxConcurrent = 4
)

// paneMeta is what a refresh detects about a pane.
type paneMeta struct {
	cwd    string
	branch string
	agent  agentsession.Info
}

// paneMetaRefresher decides when each pane's cwd, git branch and agent are
// detected again: when the pane goes idle, once after the server starts or
// restores, and, while the pane is busy, when its foreground process group
// changes or paneMetaRefreshInterval has passed. The busy checks are driven by
// pane output, so an idle pane costs nothing.
//
// Event-loop only, apart from slots. Detection itself runs off the event loop.
type paneMetaRefresher struct {
	// started is set once the server runs and its options are final. Before
	// that, output does not trigger refreshes.
	started bool
	panes   map[uint32]*paneMetaState
	slots   chan struct{}
}

// paneMetaState is one pane's refresh state. A result is applied only while
// its state is still the pane's current one, so a result for a pane that was
// closed or respawned meanwhile is dropped.
type paneMetaState struct {
	pane *mux.Pane
	// inFlight is true from the start of a check until its result is handled.
	inFlight bool
	// again asks for a full refresh once the check in flight is done.
	again bool
	// foregroundGroup is the pane's foreground process group as of the last
	// detection.
	foregroundGroup int
	lastCheck       time.Time
	lastDetect      time.Time
}

func newPaneMetaRefresher() *paneMetaRefresher {
	return &paneMetaRefresher{
		panes: make(map[uint32]*paneMetaState),
		slots: make(chan struct{}, paneMetaMaxConcurrent),
	}
}

func (s *Session) ensurePaneMetaRefresher() *paneMetaRefresher {
	if s.paneMeta == nil {
		s.paneMeta = newPaneMetaRefresher()
	}
	return s.paneMeta
}

func (r *paneMetaRefresher) state(pane *mux.Pane) *paneMetaState {
	st := r.panes[pane.ID]
	if st == nil || st.pane != pane {
		st = &paneMetaState{pane: pane}
		r.panes[pane.ID] = st
	}
	return st
}

// forget drops a closed or replaced pane's state, and with it the result of
// any check in flight.
func (r *paneMetaRefresher) forget(paneID uint32) {
	delete(r.panes, paneID)
}

// refreshPaneMeta detects the pane's metadata now, or right after the check
// already in flight, which may have looked too early.
func (s *Session) refreshPaneMeta(pane *mux.Pane) {
	if pane == nil || s.DisablePaneMetaAutoRefresh {
		return
	}
	st := s.ensurePaneMetaRefresher().state(pane)
	if st.inFlight {
		st.again = true
		return
	}
	s.startPaneMetaCheck(st, true)
}

// refreshBusyPaneMeta runs on every output of a pane, so it returns at once
// unless a check is due.
func (s *Session) refreshBusyPaneMeta(pane *mux.Pane, now time.Time) {
	r := s.ensurePaneMetaRefresher()
	if pane == nil || !r.started || s.DisablePaneMetaAutoRefresh {
		return
	}
	st := r.state(pane)
	if st.inFlight || now.Sub(st.lastCheck) < paneMetaProbeInterval {
		return
	}
	s.startPaneMetaCheck(st, now.Sub(st.lastDetect) >= paneMetaRefreshInterval)
}

// startPaneMetaCheck reads the pane's foreground process group off the event
// loop, and detects its metadata if the group changed or detect is set.
func (s *Session) startPaneMetaCheck(st *paneMetaState, detect bool) {
	slots := s.ensurePaneMetaRefresher().slots
	known := st.foregroundGroup
	st.inFlight = true
	st.lastCheck = s.clock().Now()
	if detect {
		st.lastDetect = st.lastCheck
	}
	go func() {
		result := paneMetaResultEvent{state: st, foregroundGroup: s.paneForegroundGroup(st.pane)}
		if detect || result.foregroundGroup != known {
			slots <- struct{}{}
			result.detected = true
			result.meta.cwd, result.meta.branch = s.detectPaneCwdBranch(st.pane)
			result.meta.agent = s.detectPaneAgent(st.pane)
			<-slots
		}
		s.enqueueEvent(s.context(), result)
	}()
}

func (s *Session) paneForegroundGroup(pane *mux.Pane) int {
	if s.PaneForegroundGroupResolver != nil {
		return s.PaneForegroundGroupResolver(pane)
	}
	return pane.ForegroundProcessGroup()
}

// paneMetaResultEvent delivers a finished check to the event loop.
type paneMetaResultEvent struct {
	state           *paneMetaState
	foregroundGroup int
	detected        bool
	meta            paneMeta
}

func (e paneMetaResultEvent) handle(_ context.Context, s *Session) {
	st := e.state
	if s.ensurePaneMetaRefresher().panes[st.pane.ID] != st {
		return
	}
	st.inFlight = false
	if e.detected {
		st.foregroundGroup = e.foregroundGroup
		st.lastDetect = s.clock().Now()
		s.applyPaneMeta(st.pane, e.meta)
	}
	if st.again {
		st.again = false
		s.refreshPaneMeta(st.pane)
	}
}

// applyPaneMeta caches detected metadata on the pane. The layout clients get
// carries only the branch and the kind of agent, so any other change, such as
// a new cwd or agent session, just updates the crash checkpoint, which records
// them.
func (s *Session) applyPaneMeta(pane *mux.Pane, meta paneMeta) {
	before := cachedPaneMeta(pane)
	pane.ApplyCwdBranch(meta.cwd, meta.branch)
	pane.ApplyAgentSession(meta.agent)
	switch after := cachedPaneMeta(pane); {
	case after.branch != before.branch || after.agent.Kind != before.agent.Kind:
		s.broadcastLayoutNow()
	case after != before:
		s.triggerCrashCheckpoint()
	}
}

func cachedPaneMeta(pane *mux.Pane) paneMeta {
	return paneMeta{cwd: pane.LiveCwd(), branch: pane.Meta.GitBranch, agent: pane.AgentSession()}
}

// paneMetaStartEvent turns on refreshes for busy panes and refreshes the panes
// the server already has, which are the ones it restored.
type paneMetaStartEvent struct{}

func (paneMetaStartEvent) handle(_ context.Context, s *Session) {
	s.ensurePaneMetaRefresher().started = true
	for _, pane := range s.Panes {
		s.refreshPaneMeta(pane)
	}
}

// startPaneMetaRefresh starts every session's background metadata refresh.
// Run calls it, once the server's options are set.
func (s *Server) startPaneMetaRefresh() {
	for _, sess := range s.sessions {
		if sess.sessionEvents == nil {
			continue // no event loop to refresh from
		}
		sess.enqueueEvent(sess.context(), paneMetaStartEvent{})
	}
}

// SetPaneMetaAutoRefresh enables or disables background cwd, git and agent
// refresh for all current sessions. Callers must use this during startup
// before the server begins mutating s.sessions concurrently.
func (s *Server) SetPaneMetaAutoRefresh(enabled bool) {
	if s == nil {
		return
	}
	for _, sess := range s.sessions {
		sess.DisablePaneMetaAutoRefresh = !enabled
	}
}

// SetIdleSettle overrides the vt-idle settle window for every session; zero
// keeps config.VTIdleSettle. The tracker is owned by each session's event
// loop, so the change runs there.
func (s *Server) SetIdleSettle(d time.Duration) {
	if s == nil || d <= 0 {
		return
	}
	for _, sess := range s.sessions {
		_, _ = enqueueSessionQueryOnState(context.Background(), sess, func(sess *Session) (struct{}, error) {
			sess.ensureIdleTracker().VTIdleSettle = d
			return struct{}{}, nil
		})
	}
}
