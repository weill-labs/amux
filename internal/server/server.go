package server

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	charmlog "github.com/charmbracelet/log"
	"github.com/muesli/termenv"
	"github.com/weill-labs/amux/internal/agentsession"
	"github.com/weill-labs/amux/internal/auditlog"
	"github.com/weill-labs/amux/internal/checkpoint"
	"github.com/weill-labs/amux/internal/debugowner"
	"github.com/weill-labs/amux/internal/mux"
	"github.com/weill-labs/amux/internal/pprofsock"
	"github.com/weill-labs/amux/internal/proto"
	"github.com/weill-labs/amux/internal/termprofile"
)

// Default terminal dimensions when the client doesn't report a size.
const (
	DefaultTermCols = proto.DefaultTermCols
	DefaultTermRows = proto.DefaultTermRows
)

// DefaultOutputLines is how many lines `amux output` shows by default.
const DefaultOutputLines = 50

// DefaultSessionName is the implicit session used when callers do not specify one.
const DefaultSessionName = "main"

// WindowNameFormat is the default name for auto-created windows.
const WindowNameFormat = "window-%d"

// Session holds the state for one amux session.
type Session struct {
	Name           string
	startedAt      time.Time
	Windows        []*mux.Window // ordered list of windows
	ActiveWindowID uint32        // which window is displayed
	// PreviousWindowID tracks the last active window for `last-window`.
	PreviousWindowID   uint32
	Panes              []*mux.Pane // flat list of ALL panes across all windows
	logger             *charmlog.Logger
	launchColorProfile string
	eventLoopOwner     debugowner.Checker
	clientState        *clientManager
	paneLog            *PaneLog
	counter            atomic.Uint32 // pane ID counter
	windowCounter      atomic.Uint32 // window ID counter
	shutdown           atomic.Bool
	input              *inputRouter // cached active pane and paced input queues

	// Layout generation counter — incremented on every broadcastLayout.
	// Used by wait-layout to block until a layout change occurs.
	generation atomic.Uint64
	waiters    *waiterManager

	idle *IdleTracker

	// Event stream — used by `amux events` for push-based notifications.
	// Only accessed from the session event loop (no mutex needed).
	eventSubs []*eventSub
	// Latest emitted pane terminal metadata snapshot, used to suppress
	// duplicate terminal events.
	terminalEventState map[uint32]paneTerminalEventState

	undo *UndoManager

	// Configurable timing — zero values use defaults. Tests inject short durations.
	VTIdleSettle time.Duration // default: 2s
	Clock        Clock         // nil uses RealClock
	// PaneMetaResolver refreshes live cwd/git metadata for a pane. Nil uses
	// the pane's DetectCwdBranch implementation.
	PaneMetaResolver func(*mux.Pane) (cwd, branch string)
	// PaneAgentResolver identifies the agent session (Claude Code, Codex)
	// in a pane's foreground process. Nil uses
	// detectForegroundAgentSession.
	PaneAgentResolver func(*mux.Pane) agentsession.Info
	// PaneForegroundGroupResolver reads a pane's foreground process group.
	// Nil asks the pane's PTY.
	PaneForegroundGroupResolver func(*mux.Pane) int
	// paneMeta schedules the background cwd, git and agent refresh.
	paneMeta *paneMetaRefresher
	// DisablePaneMetaAutoRefresh skips that refresh. Tests use it to keep
	// snapshots stable.
	DisablePaneMetaAutoRefresh bool
	// pendingAgentResume holds, per pane, the agent resume that crash
	// recovery planned; it runs when the pane first goes idle. Owned by the
	// event loop once the restored panes start.
	pendingAgentResume map[uint32]pendingAgentResume

	// Internal capture timing overrides. Zero values use defaults.
	// Tests inject short timings here instead of mutating package globals.
	captureTiming captureTimingConfig

	// Internal event-loop watchdog timing. Zero uses the default 30s timeout.
	SessionEventWatchdogTimeout time.Duration

	// Capture forwarding — routes capture requests through an attached
	// client so the result reflects client-side emulator state.
	// The event loop owns the single in-flight request and queued requests.
	capture *captureForwarder

	// Crash checkpoint coordination owns debounce/periodic scheduling and disk writes.
	checkpointCoordinator crashCheckpointCoordinator
	// watchdogRecoveryCheckpoint is a cheap last-known-good reload snapshot
	// captured on the event loop immediately before each command handler starts.
	watchdogRecoveryCheckpoint           *checkpoint.ServerCheckpoint
	watchdogRecoveryCheckpointAt         time.Time
	watchdogRecoveryCheckpointGeneration uint64

	// Async session event loop — phase 1 serializes callback-driven writes.
	sessionCtx       context.Context
	cancelSessionCtx context.CancelFunc
	sessionEvents    chan sessionEvent
	sessionEventStop chan struct{}
	sessionEventDone chan struct{}

	// paneCloser runs the blocking Pane.Close path. Tests stub it to verify the
	// session event loop never waits on pane shutdown directly.
	paneCloser func(*mux.Pane)
	// localPaneBuilder builds PTY-backed local panes. Tests stub it to control
	// pane creation timing without mutable package-level state.
	localPaneBuilder func(localPaneBuildRequest) (*mux.Pane, error)
	localPaneBuilds  sync.WaitGroup

	// Exit-unattached: server exits when all clients disconnect after
	// at least one has connected. Used by test harness to avoid orphans.
	hadClient  bool    // true after first interactive client attaches
	exitServer *Server // back-reference to trigger shutdown

	// wantShutdown is set by event handlers that want the server to exit
	// (last client disconnected, last pane exited). The event loop checks
	// this after each event and triggers shutdown asynchronously — never
	// from inside the handler, which would deadlock.
	wantShutdown bool
	scrollback   ScrollbackConfig
}

type processEnviron struct{}

func (processEnviron) Environ() []string {
	return os.Environ()
}

func (processEnviron) Getenv(key string) string {
	return os.Getenv(key)
}

type sessionLaunchEnviron struct {
	base termenv.Environ
}

func ignoredLaunchEnvKey(key string) bool {
	return key == "NO_COLOR" || key == "CODEX_CI"
}

func filterLaunchEnv(env []string) []string {
	out := make([]string, 0, len(env))
	for _, entry := range env {
		key, _, ok := strings.Cut(entry, "=")
		if ok && ignoredLaunchEnvKey(key) {
			continue
		}
		out = append(out, entry)
	}
	return out
}

func (e sessionLaunchEnviron) Environ() []string {
	if e.base == nil {
		return filterLaunchEnv(processEnviron{}.Environ())
	}
	return filterLaunchEnv(e.base.Environ())
}

func (e sessionLaunchEnviron) Getenv(key string) string {
	if ignoredLaunchEnvKey(key) {
		return ""
	}
	if e.base == nil {
		return processEnviron{}.Getenv(key)
	}
	return e.base.Getenv(key)
}

func sessionLaunchColorProfile(environ termenv.Environ) string {
	return termprofile.Format(termprofile.DetectFromEnvironment(sessionLaunchEnviron{base: environ}))
}

func defaultSessionLaunchColorProfile() string {
	return sessionLaunchColorProfile(processEnviron{})
}

// serverInternalContext is the documented root for server-owned work that is
// not tied to a client request. Production sessions replace it with a
// session-scoped child that is canceled when the event loop stops.
func serverInternalContext() context.Context {
	return context.Background()
}

func (s *Session) context() context.Context {
	if s != nil && s.sessionCtx != nil {
		return s.sessionCtx
	}
	return serverInternalContext()
}

func (s *Session) clock() Clock {
	if s.Clock != nil {
		return s.Clock
	}
	return RealClock{}
}

func (s *Session) ensureIdleTracker() *IdleTracker {
	if s.idle == nil {
		s.idle = NewIdleTracker(s.clock)
	}
	return s.idle
}

func (s *Session) detectPaneCwdBranch(pane *mux.Pane) (cwd, branch string) {
	if pane == nil {
		return "", ""
	}
	if s.PaneMetaResolver != nil {
		return s.PaneMetaResolver(pane)
	}
	return pane.DetectCwdBranch()
}

func (s *Session) detectPaneAgent(pane *mux.Pane) agentsession.Info {
	if pane == nil {
		return agentsession.Info{}
	}
	if s.PaneAgentResolver != nil {
		return s.PaneAgentResolver(pane)
	}
	return detectForegroundAgentSession(pane.ForegroundJobState(), newAgentDetector())
}

// detectForegroundAgent identifies the agent session leading the pane's
// foreground job. An idle pane has only its shell in the foreground.
func detectForegroundAgent(state mux.ForegroundJobState, detector agentsession.Detector) agentsession.Info {
	if state.Idle {
		return agentsession.Info{}
	}
	return detector.DetectPID(state.ForegroundProcessGroup)
}

// detectForegroundAgentSession is detectForegroundAgent that also matches a
// Codex agent to its session log. That lists the machine's processes and
// walks Codex's sessions directory, so call it off the event loop.
func detectForegroundAgentSession(state mux.ForegroundJobState, detector agentsession.Detector) agentsession.Info {
	info := detectForegroundAgent(state, detector)
	if info.Kind != agentsession.KindCodex {
		return info
	}
	session := detector.MatchCodexSessions([]int{state.ForegroundProcessGroup})[0]
	info.SessionID, info.SessionPath = session.ID, session.Path
	return info
}

type captureTimingConfig struct {
	attachMaxRetries int
	attachRetryDelay time.Duration
	responseTimeout  time.Duration
}

func (s *Session) captureAttachMaxRetries() int {
	if s.captureTiming.attachMaxRetries != 0 {
		return s.captureTiming.attachMaxRetries
	}
	return defaultCaptureAttachMaxRetries
}

func (s *Session) captureAttachRetryDelay() time.Duration {
	if s.captureTiming.attachRetryDelay != 0 {
		return s.captureTiming.attachRetryDelay
	}
	return defaultCaptureAttachRetryDelay
}

func (s *Session) captureResponseTimeout() time.Duration {
	if s.captureTiming.responseTimeout != 0 {
		return s.captureTiming.responseTimeout
	}
	return defaultCaptureResponseTimeout
}

// buildCrashCheckpoint builds a crash checkpoint from the current session state.
// Unlike the hot-reload checkpoint, this omits FDs/PIDs (they can't survive a crash)
// and captures retained history, screen content, and cwd for each pane.
func (s *Session) buildCrashCheckpoint() *checkpoint.CrashCheckpoint {
	return s.buildCrashCheckpointWithSnapshot(crashPaneSnapshot)
}

func (s *Session) buildCrashCheckpointWithSnapshot(snapshotFn paneHistoryScreenSnapshotFunc) *checkpoint.CrashCheckpoint {
	type pidEntry struct {
		index int
		pane  *mux.Pane
		pid   int
	}

	ctx, cancel := context.WithTimeout(s.context(), s.checkpointSnapshotTimeout())
	defer cancel()

	snap, err := enqueueSessionQuery(ctx, s, func(_ context.Context, s *Session) (crashCheckpointWork, error) {
		if len(s.Windows) == 0 {
			return crashCheckpointWork{}, nil
		}

		idleSnap := make(map[uint32]bool)
		layout := s.snapshotLayout(idleSnap)
		cp := &checkpoint.CrashCheckpoint{
			Version:       checkpoint.CrashVersion,
			SessionName:   s.Name,
			Counter:       s.counter.Load(),
			WindowCounter: s.windowCounter.Load(),
			Generation:    s.generation.Load(),
			Layout:        *layout,
			Timestamp:     time.Now(),
			PaneLog:       s.ensurePaneLog().Snapshot(),
		}

		return crashCheckpointWork{
			cp:    cp,
			panes: s.collectCheckpointPaneWork(),
		}, nil
	})
	if err != nil || snap.cp == nil {
		return nil
	}

	paneSnapshots, err := snapshotPaneHistoryScreensContext(ctx, checkpointPaneRefs(snap.panes), snapshotFn)
	if err != nil {
		return nil
	}
	snap.cp.PaneStates = make([]checkpoint.CrashPaneState, len(snap.panes))
	var cwdWork []pidEntry
	for i, pane := range snap.panes {
		ps := pane.crashPaneState(paneSnapshots[i])
		cwdWork = append(cwdWork, pidEntry{index: i, pane: pane.pane, pid: pane.pid})
		snap.cp.PaneStates[i] = ps
	}

	// Resolve cwds and agent status outside the lock concurrently —
	// both PaneCwd (lsof) and AgentStatus (pgrep/ps) fork subprocesses.
	type cwdResult struct {
		index   int
		cwd     string
		wasIdle bool
		command string
		agent   *checkpoint.PaneAgent
		pgid    int
	}
	detector := newAgentDetector()
	ch := make(chan cwdResult, len(cwdWork))
	for _, w := range cwdWork {
		go func(w pidEntry) {
			jobState := w.pane.ForegroundJobState()
			status := w.pane.AgentStatus()
			ch <- cwdResult{
				index:   w.index,
				cwd:     mux.PaneCwd(w.pid),
				wasIdle: jobState.Idle,
				command: status.CurrentCommand,
				agent:   checkpointPaneAgent(jobState, detector),
				pgid:    jobState.ForegroundProcessGroup,
			}
		}(w)
	}
	agents := make([]*checkpoint.PaneAgent, len(snap.cp.PaneStates))
	pgids := make([]int, len(snap.cp.PaneStates))
	for range cwdWork {
		r := <-ch
		snap.cp.PaneStates[r.index].Cwd = r.cwd
		snap.cp.PaneStates[r.index].WasIdle = r.wasIdle
		snap.cp.PaneStates[r.index].Command = r.command
		snap.cp.PaneStates[r.index].Agent = r.agent
		agents[r.index], pgids[r.index] = r.agent, r.pgid
	}
	matchCodexAgents(agents, pgids, detector)

	return snap.cp
}

func (s *Session) hasClient(cc *clientConn) bool {
	return s.ensureClientManager().hasClient(cc)
}

func (s *Session) currentSizeClient() *clientConn {
	return s.ensureClientManager().currentSizeClient()
}

func (s *Session) noteClientActivity(cc *clientConn) bool {
	return s.ensureClientManager().noteClientActivity(cc)
}

func (s *Session) effectiveSizeClient() *clientConn {
	return s.ensureClientManager().effectiveSizeClient()
}

// removeClient removes a client from the session and recalculates
// the session size if the active size owner disconnected.
func (s *Session) removeClient(cc *clientConn) {
	s.removeClientWithLayout(cc, true)
}

func (s *Session) removeClientWithoutLayout(cc *clientConn) {
	s.removeClientWithLayout(cc, false)
}

func (s *Session) removeClientWithLayout(cc *clientConn, broadcastLayout bool) {
	remainingClients := s.ensureClientManager().removeClient(cc)
	if !broadcastLayout {
		return
	}
	shouldExit := s.exitServer != nil && s.exitServer.Env.ExitUnattached && s.hadClient && remainingClients == 0 && !s.shutdown.Load()
	s.recalcSize()
	if shouldExit {
		s.wantShutdown = true
	}
	s.broadcastLayoutNow()
}

// BuildVersion is set by main at startup for version reporting in status.
var BuildVersion string

// Server listens on a Unix socket and manages sessions.
type Server struct {
	Env ServerEnv
	// CheckpointDebounce overrides every session's crash checkpoint
	// debounce when Run starts (the `_server --checkpoint-debounce` flag);
	// zero keeps the default.
	CheckpointDebounce time.Duration
	listener           net.Listener
	accepts            acceptGate // closed while a reload runs
	sessions           map[string]*Session
	sockPath           string
	sessionLock        *os.File
	pprof              *pprofsock.Endpoint
	logger             *charmlog.Logger

	// Shutdown is serialized with atomics so concurrent callers all observe
	// one cleanup pass and later callers can wait for completion.
	// Reload also claims it (shutdownExecing) around its exec, so a stop and
	// a reload never both proceed: either the reload sees the stop and gives
	// up, or the stop waits until the exec has failed.
	shutdownState atomic.Uint32
	// discardCrashCheckpoints marks a deliberate stop (Stop): shutdown
	// leaves no crash checkpoint behind for the next start to recover.
	discardCrashCheckpoints atomic.Bool
	shutdownDone            chan struct{}

	// attachBootstrapHook is a test-only hook invoked after the initial
	// attach replay is sent but before bootstrap flushes queued messages.
	attachBootstrapHook func()

	// ResolveReloadExecPath resolves the executable path for server reload.
	// Defaults to reload.ResolveExecutable; tests inject stubs.
	ResolveReloadExecPath func() (string, error)
	// reloadNoticeTimeout bounds the wait for each client to accept the
	// reload notice. Zero uses defaultReloadNoticeTimeout.
	reloadNoticeTimeout time.Duration
	// reloadExec replaces the process image during hot reload.
	// Nil uses syscall.Exec; tests inject a stub.
	reloadExec func(string, []string, []string) error
	// watchdogRecoveryExec replaces the process image during watchdog recovery.
	// Nil uses syscall.Exec; tests inject a stub.
	watchdogRecoveryExec func(string, []string, []string) error
	// watchdogRecoverySleep applies retry backoff before exec. Nil uses time.Sleep.
	watchdogRecoverySleep func(time.Duration)
	// watchdogGoroutineDump emits a SIGQUIT-style goroutine dump at timeout.
	// Nil writes the runtime goroutine dump to stderr; tests inject a no-op.
	watchdogGoroutineDump func() error

	// commands overrides the default commandRegistry for handler lookup.
	// When nil, handleCommand falls back to the package-level registry.
	commands map[string]CommandHandler

	// shutdownCheckpointTimeout bounds the final crash checkpoint write during
	// shutdown. Zero uses the default timeout.
	shutdownCheckpointTimeout time.Duration
	// shutdownPaneCloseTimeout bounds each pane close wait during shutdown.
	// Zero uses the default timeout.
	shutdownPaneCloseTimeout time.Duration
	// paneHistoryChunkSize caps the encoded size of each pane-history message
	// sent during attach. Zero uses paneHistoryChunkThreshold.
	paneHistoryChunkSize int
}

const defaultShutdownCheckpointTimeout = 2 * time.Second
const defaultShutdownPaneCloseTimeout = 3 * time.Second

// lookupCommand returns the handler for the given command name, consulting the
// server-level override first, then the package-level commandRegistry.
func (s *Server) lookupCommand(name string) (CommandHandler, bool) {
	if s.commands != nil {
		h, ok := s.commands[name]
		return h, ok
	}
	h, ok := commandRegistry[name]
	return h, ok
}

// firstSession returns any session from the immutable session map, or nil.
func (s *Server) firstSession() *Session {
	for _, sess := range s.sessions {
		return sess
	}
	return nil
}

// SocketDir returns the directory for amux Unix sockets.
func SocketDir() string {
	return proto.SocketDir()
}

// SocketPath returns the socket path for a session.
func SocketPath(session string) string {
	return proto.SocketPath(session)
}

func listenForSession(sessionName string) (net.Listener, string, *os.File, error) {
	sockPath := SocketPath(sessionName)
	sessionLock, err := acquireSessionLock(sessionName)
	if err != nil {
		return nil, "", nil, err
	}

	_ = os.Remove(sockPath)
	listener, err := net.Listen("unix", sockPath)
	if err != nil {
		closeSessionLock(sessionLock)
		return nil, "", nil, fmt.Errorf("listening: %w", err)
	}
	if err := os.Chmod(sockPath, 0700); err != nil {
		listener.Close()
		closeSessionLock(sessionLock)
		return nil, "", nil, fmt.Errorf("chmod socket: %w", err)
	}
	return listener, sockPath, sessionLock, nil
}

func newSessionWithScrollbackConfigLogger(name string, scrollback ScrollbackConfig, logger *charmlog.Logger) *Session {
	if logger == nil {
		logger = auditlog.Discard()
	}
	sess := &Session{
		Name:               name,
		startedAt:          time.Now(),
		scrollback:         scrollback,
		logger:             logger,
		launchColorProfile: defaultSessionLaunchColorProfile(),
		clientState:        newClientManager(),
		paneLog:            newPaneLog(defaultPaneLogSize),
	}
	sess.idle = NewIdleTracker(sess.clock)
	sess.terminalEventState = make(map[uint32]paneTerminalEventState)
	sess.waiters = newWaiterManager()
	sess.capture = newCaptureForwarder()
	sess.input = newInputRouter()
	sess.checkpointCoordinator = newSessionCheckpointCoordinator(sess)
	sess.undo = newUndoManager(undoManagerConfig{})
	sess.startEventLoop()
	return sess
}

func (s *Session) scrollbackLimit() proto.ScrollbackLimit {
	if s == nil {
		return proto.ScrollbackLimit{}
	}
	return s.scrollback.Limit
}

// NewServerWithScrollbackConfigLogger creates a new server with explicit
// retained scrollback limits for the panes in the session.
func NewServerWithScrollbackConfigLogger(sessionName string, scrollback ScrollbackConfig, logger *charmlog.Logger) (*Server, error) {
	if logger == nil {
		logger = auditlog.Discard()
	}

	listener, sockPath, sessionLock, err := listenForSession(sessionName)
	if err != nil {
		return nil, err
	}

	sess := newSessionWithScrollbackConfigLogger(sessionName, scrollback, logger.With("session", sessionName))

	s := &Server{
		listener:     listener,
		sessions:     map[string]*Session{sessionName: sess},
		sockPath:     sockPath,
		sessionLock:  sessionLock,
		logger:       logger,
		shutdownDone: make(chan struct{}),
	}
	sess.exitServer = s

	return s, nil
}

func newServerFromCrashCheckpointWithScrollbackConfigListenerLogger(sessionName string, listener net.Listener, sockPath string, sessionLock *os.File, cp *checkpoint.CrashCheckpoint, crashPath string, scrollback ScrollbackConfig, restore CrashRestoreOptions, logger *charmlog.Logger) (*Server, error) {
	if logger == nil {
		logger = auditlog.Discard()
	}
	restoreStarted := time.Now()
	sess := newSessionWithScrollbackConfigLogger(sessionName, scrollback, logger.With("session", sessionName))
	sess.startedAt = cp.Timestamp
	sess.counter.Store(cp.Counter)
	sess.windowCounter.Store(cp.WindowCounter)
	sess.generation.Store(cp.Generation)
	sess.restorePaneLog(cp.PaneLog)

	s := &Server{
		listener:     listener,
		sessions:     map[string]*Session{sessionName: sess},
		sockPath:     sockPath,
		sessionLock:  sessionLock,
		logger:       logger,
		shutdownDone: make(chan struct{}),
	}
	sess.exitServer = s

	// Restore panes — spawn fresh shells (FDs/PIDs are lost on crash)
	paneMap := make(map[uint32]*mux.Pane, len(cp.PaneStates))
	for _, ps := range cp.PaneStates {
		onOutput := sess.paneOutputCallback()
		onExit := sess.paneExitCallback()

		meta := ps.Meta
		meta.Dir = ps.Cwd
		newPane, newErr := mux.NewPaneWithScrollback(ps.ID, meta, ps.Cols, ps.Rows, sessionName, sess.scrollbackLimit(),
			onOutput, onExit,
		)
		if newErr != nil {
			sess.logger.Warn("crash recovery skipped pane",
				"event", "checkpoint_restore",
				"checkpoint_kind", "crash",
				"pane_id", ps.ID,
				"error", newErr,
			)
			continue
		}
		pane := sess.ownPane(newPane)
		sess.ensureIdleTracker().PrimeSettling(ps.ID, pane.CreatedAt())

		pane.SetOnClipboard(sess.clipboardCallback())
		pane.SetOnMetaUpdate(sess.metaCallback())
		restorePaneRuntimeState(pane, ps.ManualBranch)

		if !ps.CreatedAt.IsZero() {
			pane.SetCreatedAt(ps.CreatedAt)
		}
		sess.seedPaneHistory(pane, nil, restoreCrashHistory(ps))
		replayCrashRecoveredScreen(pane, ps)
		sess.planAgentResume(ps.ID, ps, restore)

		paneMap[ps.ID] = pane
		sess.Panes = append(sess.Panes, pane)
	}

	if len(sess.Panes) == 0 {
		listener.Close()
		closeSessionLock(sessionLock)
		return nil, fmt.Errorf("no panes restored from crash checkpoint")
	}

	// Rebuild windows from snapshot
	if len(cp.Layout.Windows) > 0 {
		sess.restoreWindows(cp.Layout, paneMap)
	} else {
		// Fallback: single window from legacy root
		w := mux.RebuildFromSnapshot(cp.Layout, paneMap)
		winID := sess.windowCounter.Add(1)
		w.ID = winID
		w.Name = fmt.Sprintf(WindowNameFormat, winID)
		sess.Windows = append(sess.Windows, w)
		sess.ActiveWindowID = winID
	}
	sess.refreshInputTarget()

	// Start PTY read loops for all panes
	for _, p := range sess.Panes {
		p.Start()
	}

	// Remove crash checkpoint — recovery is complete
	if crashPath != "" {
		_ = checkpoint.RemoveCrashFile(crashPath)
	}
	sess.logCheckpointRestore("crash", crashPath, len(sess.Panes), len(sess.Windows), time.Since(restoreStarted))

	return s, nil
}

// NewServerFromCrashCheckpointWithScrollbackConfigLogger restores a server
// from a crash checkpoint with explicit retained scrollback limits. The
// crash took the panes' processes with it, so restore may resume the
// coding agents they ran.
func NewServerFromCrashCheckpointWithScrollbackConfigLogger(sessionName string, cp *checkpoint.CrashCheckpoint, crashPath string, scrollback ScrollbackConfig, restore CrashRestoreOptions, logger *charmlog.Logger) (*Server, error) {
	listener, sockPath, sessionLock, err := listenForSession(sessionName)
	if err != nil {
		return nil, err
	}

	return newServerFromCrashCheckpointWithScrollbackConfigListenerLogger(sessionName, listener, sockPath, sessionLock, cp, crashPath, scrollback, restore, logger)
}

func NewServerFromCrashCheckpointWithScrollbackConfigListenerAndLockFdLogger(sessionName string, listenerFd, sessionLockFd int, cp *checkpoint.CrashCheckpoint, crashPath string, scrollback ScrollbackConfig, logger *charmlog.Logger) (*Server, error) {
	listener, err := restoreListenerFromFD(listenerFd)
	if err != nil {
		return nil, fmt.Errorf("restoring listener: %w", err)
	}
	sessionLock, err := restoreOrAcquireSessionLock(sessionName, sessionLockFd)
	if err != nil {
		listener.Close()
		return nil, err
	}
	// This restores an exec'd server (a reload whose checkpoint it cannot
	// read, or watchdog recovery). The old panes' agents may still be
	// running, so it never starts a second copy of them.
	return newServerFromCrashCheckpointWithScrollbackConfigListenerLogger(sessionName, listener, SocketPath(sessionName), sessionLock, cp, crashPath, scrollback, CrashRestoreOptions{}, logger)
}

// Run accepts client connections in a loop.
func (s *Server) Run() error {
	// CheckpointDebounce is set before Run starts and no client can trigger
	// a checkpoint until Accept, so applying it here needs no extra call
	// from the bootstrap.
	s.applyCheckpointDebounce(s.CheckpointDebounce)
	s.startPaneMetaRefresh()
	for {
		conn, err := s.accepts.accept(s.listener)
		if err != nil {
			return err
		}
		go s.handleConn(conn)
	}
}

// Values of Server.shutdownState.
const (
	shutdownRunning  uint32 = iota
	shutdownStopping        // Shutdown is cleaning up
	shutdownStopped         // Shutdown has finished
	shutdownExecing         // Reload is exec'ing the new binary
)

// applyCheckpointDebounce overrides every session's crash checkpoint debounce;
// zero keeps the default.
func (s *Server) applyCheckpointDebounce(d time.Duration) {
	if d <= 0 {
		return
	}
	for _, sess := range s.sessions {
		sess.setCheckpointDebounce(d)
	}
}

func (s *Server) Shutdown() {
	if s == nil {
		return
	}
	for {
		switch s.shutdownState.Load() {
		case shutdownRunning:
			// Any reload that has not reached its exec now sees the stop and
			// returns without exec'ing a server that would outlive it.
			if s.shutdownState.CompareAndSwap(shutdownRunning, shutdownStopping) {
				s.shutdown()
				s.shutdownState.Store(shutdownStopped)
				if s.shutdownDone != nil {
					close(s.shutdownDone)
				}
				return
			}
		case shutdownExecing:
			// A reload is inside its exec. If the exec succeeds this process
			// image is gone; if it fails, the state goes back to running.
			time.Sleep(time.Millisecond)
		case shutdownStopping:
			if s.shutdownDone != nil {
				<-s.shutdownDone
			}
			return
		case shutdownStopped:
			return
		}
	}
}

// Stop shuts the server down for good, as `amux kill-server` asks. It is
// Shutdown, except that it leaves no crash checkpoint: Shutdown keeps one so
// that a server stopped by SIGTERM (a reboot, a logout) is restored at the
// next start, with its agents resumed when [restore] resume_agents is on.
// A session someone stopped on purpose must not come back that way.
func (s *Server) Stop() {
	if s == nil {
		return
	}
	s.discardCrashCheckpoints.Store(true)
	s.Shutdown()
}

// shutdown cleans up the server socket, remote connections, and panes.
func (s *Server) shutdown() {
	if s.pprof != nil {
		s.pprof.Close()
	}
	if s.listener != nil {
		s.listener.Close()
	}
	os.Remove(s.sockPath)

	discard := s.discardCrashCheckpoints.Load()
	for _, sess := range s.sessions {
		sess.shutdown.Store(true)
		timeout := s.shutdownCrashCheckpointTimeout()

		// Persist one final snapshot before the checkpoint coordinator stops so
		// the next start can restore the latest clean-shutdown state. A
		// deliberate stop keeps none.
		if !discard {
			checkpointDone := make(chan struct{})
			go func() {
				_, _ = sess.writeCrashCheckpointNow()
				close(checkpointDone)
			}()
			select {
			case <-checkpointDone:
			case <-time.After(timeout):
				if s.logger != nil {
					s.logger.Warn("timed out waiting for crash checkpoint during shutdown",
						"session", sess.Name,
						"timeout", timeout)
				}
			}
		}

		sess.stopEventLoop()

		// Stop crash checkpoint loop and wait for it to exit.
		// The shutdown flag prevents any further writes.
		sess.stopCrashCheckpointLoop()
		if discard {
			removeSessionCrashCheckpoints(sess.Name, s.logger)
		}

		panes := make([]*mux.Pane, len(sess.Panes))
		copy(panes, sess.Panes)
		paneCloseTimeout := s.shutdownPaneCloseWaitTimeout()
		var wg sync.WaitGroup
		for _, p := range panes {
			wg.Add(1)
			go func(p *mux.Pane) {
				defer wg.Done()
				s.closePaneDuringShutdown(p, paneCloseTimeout)
			}(p)
		}
		wg.Wait()
	}
	closeSessionLock(s.sessionLock)
}

// removeSessionCrashCheckpoints deletes every crash checkpoint the session
// has, so nothing recovers it after a deliberate stop.
func removeSessionCrashCheckpoints(session string, logger *charmlog.Logger) {
	for _, path := range checkpoint.FindCrashCheckpoints(session) {
		if err := checkpoint.RemoveCrashFile(path); err != nil && logger != nil {
			logger.Warn("removing crash checkpoint after stop failed",
				"event", "checkpoint_remove",
				"session", session,
				"path", path,
				"error", err)
		}
	}
}

func (s *Server) shutdownCrashCheckpointTimeout() time.Duration {
	if s == nil || s.shutdownCheckpointTimeout <= 0 {
		return defaultShutdownCheckpointTimeout
	}
	return s.shutdownCheckpointTimeout
}

func (s *Server) attachPaneHistoryChunkSize() int {
	if s == nil || s.paneHistoryChunkSize <= 0 {
		return paneHistoryChunkThreshold
	}
	return s.paneHistoryChunkSize
}

func (s *Server) shutdownPaneCloseWaitTimeout() time.Duration {
	if s == nil || s.shutdownPaneCloseTimeout <= 0 {
		return defaultShutdownPaneCloseTimeout
	}
	return s.shutdownPaneCloseTimeout
}

func (s *Server) closePaneDuringShutdown(p *mux.Pane, timeout time.Duration) {
	_ = p.Close()
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	if err := p.WaitClosed(ctx); errors.Is(err, context.DeadlineExceeded) {
		s.logPaneShutdownCloseTimeout(p, timeout, err)
	}
}

func (s *Server) logPaneShutdownCloseTimeout(p *mux.Pane, timeout time.Duration, err error) {
	if s == nil || s.logger == nil {
		return
	}
	fields := append([]any{"event", "pane_shutdown_close_timeout"}, paneAuditFields(p)...)
	fields = append(fields, "timeout", timeout, "error", err)
	s.logger.Warn("timed out waiting for pane close during shutdown", fields...)
}

func (s *Server) handleConn(conn net.Conn) {
	cc := newClientConn(conn)
	msg, err := cc.reader.ReadMsg()
	if err != nil {
		cc.Close()
		return
	}

	switch msg.Type {
	case proto.MsgTypeAttach:
		s.handleAttach(cc, msg)
	case proto.MsgTypeCommand:
		s.handleOneShot(cc, msg)
	default:
		cc.Close()
	}
}

// handleAttach registers an attached client and starts its read loop.
func (s *Server) handleAttach(cc *clientConn, msg *proto.Message) {
	sessionName := msg.Session
	if sessionName == "" {
		sessionName = DefaultSessionName
	}

	sess, ok := s.sessions[sessionName]

	if !ok {
		cc.Close()
		return
	}

	cc.ID = fmt.Sprintf("client-%d", sess.ensureClientManager().nextClientOrdinal())
	cc.logger = sess.logger.With("client_id", cc.ID)
	cc.nonInteractive = !msg.AttachMode.IsInteractive()
	cc.initTypeKeyQueue()
	cc.setNegotiatedCapabilities(proto.NegotiateClientCapabilities(msg.AttachCapabilities))
	cc.setColorProfile(msg.AttachColorProfile)
	cc.startBootstrap()

	cols, rows := msg.Cols, msg.Rows
	if cols <= 0 {
		cols = DefaultTermCols
	}
	if rows <= 0 {
		rows = DefaultTermRows
	}
	res := sess.enqueueAttachClient(s, cc, cols, rows)
	if res.err != nil {
		cc.Close()
		return
	}
	bootstrapped := false
	defer func() { abortAttachBootstrap(sess, cc, bootstrapped) }()

	if err := cc.Send(&proto.Message{Type: proto.MsgTypeLayout, Layout: res.snap}); err != nil {
		return
	}
	bootstrapSeqs := make(map[uint32]uint64, len(res.paneSnapshots))
	for _, ps := range res.paneSnapshots {
		for _, historyMsg := range packedPaneHistoryMessages(ps.paneID, ps.historyPages, s.attachPaneHistoryChunkSize()) {
			if err := cc.Send(historyMsg); err != nil {
				return
			}
		}
		if len(ps.styledHistory) > 0 {
			messages, err := chunkPaneHistoryMessagesWithCache(ps.paneID, ps.styledHistory, s.attachPaneHistoryChunkSize(), cc.capabilities.BinaryPaneHistory, ps.historyCache, ps.historyVersion)
			if err != nil {
				return
			}
			for _, historyMsg := range messages {
				if err := cc.Send(historyMsg); err != nil {
					return
				}
			}
		}
		if err := cc.Send(&proto.Message{Type: proto.MsgTypePaneOutput, PaneID: ps.paneID, PaneData: ps.screen}); err != nil {
			return
		}
		bootstrapSeqs[ps.paneID] = ps.outputSeq
	}
	if s.attachBootstrapHook != nil {
		s.attachBootstrapHook()
	}
	cc.finishBootstrap(bootstrapSeqs)
	if !res.layoutBroadcasted {
		// Broadcast layout to other clients so they see the new client.
		sess.broadcastLayout()
	}

	bootstrapped = true
	cc.readLoop(s, sess)
}

// abortAttachBootstrap unregisters and closes a client whose attach was
// registered with the session but whose bootstrap replay did not complete.
// Without the detach the dead connection stays in the client list: it keeps
// counting toward size negotiation and exit-unattached, and is offered to
// capture forwarding. Once bootstrapped, readLoop owns the detach.
func abortAttachBootstrap(sess *Session, cc *clientConn, bootstrapped bool) {
	if bootstrapped {
		return
	}
	sess.enqueueDetachClient(cc, DisconnectReasonSocketError)
	cc.Close()
}

func (s *Server) handleOneShot(cc *clientConn, msg *proto.Message) {
	defer func() {
		_ = cc.Flush()
		cc.Close()
	}()

	sess := s.firstSession()

	if sess == nil {
		_ = cc.Send(&proto.Message{Type: proto.MsgTypeCmdResult, CmdErr: "no session"})
		return
	}

	cc.handleCommand(s, sess, msg)
}
