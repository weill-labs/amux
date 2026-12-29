package server

import (
	"sync/atomic"
	"testing"
	"time"

	"github.com/weill-labs/amux/internal/agentsession"
	"github.com/weill-labs/amux/internal/mux"
)

// paneMetaFixture is a session with one pane whose metadata sources the test
// controls, on a fake clock. The pane only goes idle if the test says so.
type paneMetaFixture struct {
	t       *testing.T
	sess    *Session
	pane    *mux.Pane
	clock   *FakeClock
	cwd     atomic.Value // string
	branch  atomic.Value // string
	group   atomic.Int64
	detects atomic.Int64
}

func newPaneMetaFixture(t *testing.T) *paneMetaFixture {
	t.Helper()
	sess, pane := newAgentSessionTestSession(t, "test-pane-meta-refresh")
	f := &paneMetaFixture{t: t, sess: sess, pane: pane, clock: NewFakeClock(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))}
	f.cwd.Store("/tmp/repo")
	f.branch.Store("main")
	f.group.Store(100)
	mustSessionMutation(t, sess, func(sess *Session) {
		sess.Clock = f.clock
		sess.ensureIdleTracker().VTIdleSettle = time.Hour
		pane.SetCreatedAt(f.clock.Now())
		sess.PaneMetaResolver = func(*mux.Pane) (string, string) {
			f.detects.Add(1)
			return f.cwd.Load().(string), f.branch.Load().(string)
		}
		sess.PaneAgentResolver = func(*mux.Pane) agentsession.Info { return testClaudeAgent }
		sess.PaneForegroundGroupResolver = func(*mux.Pane) int { return int(f.group.Load()) }
	})
	return f
}

func (f *paneMetaFixture) start() {
	f.sess.enqueueEvent(f.sess.context(), paneMetaStartEvent{})
	f.awaitChecks()
}

func (f *paneMetaFixture) output() {
	f.sess.enqueuePaneOutput(f.pane.ID, []byte("tick"), 0)
	f.awaitChecks()
}

// awaitChecks returns once every event so far is handled and no check is in
// flight.
func (f *paneMetaFixture) awaitChecks() {
	f.t.Helper()
	waitUntil(f.t, func() bool {
		return mustSessionQuery(f.t, f.sess, func(sess *Session) bool {
			for _, st := range sess.ensurePaneMetaRefresher().panes {
				if st.inFlight {
					return false
				}
			}
			return true
		})
	})
}

func (f *paneMetaFixture) meta() paneMeta {
	return mustSessionQuery(f.t, f.sess, func(*Session) paneMeta { return cachedPaneMeta(f.pane) })
}

func (f *paneMetaFixture) isIdle() bool {
	return mustSessionQuery(f.t, f.sess, func(sess *Session) bool { return sess.snapshotIdleState()[f.pane.ID] })
}

func TestBusyPaneThatNeverIdlesIsListedWithCwdBranchAndAgent(t *testing.T) {
	t.Parallel()

	f := newPaneMetaFixture(t)
	mustSessionMutation(t, f.sess, func(sess *Session) { sess.ensurePaneMetaRefresher().started = true })

	f.output()

	if f.isIdle() {
		t.Fatal("pane is idle, want it busy throughout")
	}
	entries, err := f.sess.queryPaneListContext(f.sess.context())
	if err != nil {
		t.Fatal(err)
	}
	listed := toListingPaneEntries(entries)
	if len(listed) != 1 || listed[0].Cwd != "/tmp/repo" || listed[0].GitBranch != "main" || listed[0].Agent != testClaudeAgent {
		t.Fatalf("listed panes = %+v, want one with cwd /tmp/repo, branch main and agent %+v", listed, testClaudeAgent)
	}
}

func TestStartRefreshesRestoredPanesWithoutOutput(t *testing.T) {
	t.Parallel()

	f := newPaneMetaFixture(t)
	f.start()

	want := paneMeta{cwd: "/tmp/repo", branch: "main", agent: testClaudeAgent}
	if got := f.meta(); got != want {
		t.Fatalf("metadata after start = %+v, want %+v", got, want)
	}
	if f.isIdle() {
		t.Fatal("the refresh made the pane idle")
	}
}

func TestBusyPaneRefreshSchedule(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name         string
		elapsed      time.Duration
		groupChanges bool
		silent       bool
		wantDetects  int64
	}{
		{name: "same job, soon after", elapsed: paneMetaProbeInterval},
		{name: "new job", elapsed: paneMetaProbeInterval, groupChanges: true, wantDetects: 1},
		{name: "new job within the probe interval", elapsed: paneMetaProbeInterval - 1, groupChanges: true},
		{name: "same job, just before the refresh interval", elapsed: paneMetaRefreshInterval - 1},
		{name: "same job, after the refresh interval", elapsed: paneMetaRefreshInterval, wantDetects: 1},
		{name: "no output", elapsed: 10 * paneMetaRefreshInterval, groupChanges: true, silent: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f := newPaneMetaFixture(t)
			f.start()
			f.detects.Store(0)

			if tt.groupChanges {
				f.group.Store(200)
			}
			f.clock.Advance(tt.elapsed)
			if !tt.silent {
				f.output()
			}
			f.awaitChecks()

			if got := f.detects.Load(); got != tt.wantDetects {
				t.Fatalf("detections = %d, want %d", got, tt.wantDetects)
			}
		})
	}
}

// The layout sent to clients carries a pane's branch, but not its cwd.
func TestPaneMetaRefreshBroadcastsOnlyLayoutChanges(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name           string
		cwd, branch    string
		wantBroadcasts uint64
	}{
		{name: "nothing changed", cwd: "/tmp/repo", branch: "main"},
		{name: "new cwd", cwd: "/tmp/other", branch: "main"},
		{name: "new branch", cwd: "/tmp/repo", branch: "topic", wantBroadcasts: 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f := newPaneMetaFixture(t)
			f.start()
			before := f.sess.generation.Load()

			f.cwd.Store(tt.cwd)
			f.branch.Store(tt.branch)
			f.clock.Advance(paneMetaRefreshInterval)
			f.output()

			if got, want := f.meta(), (paneMeta{cwd: tt.cwd, branch: tt.branch, agent: testClaudeAgent}); got != want {
				t.Fatalf("metadata = %+v, want %+v", got, want)
			}
			if got := f.sess.generation.Load() - before; got != tt.wantBroadcasts {
				t.Fatalf("layout broadcasts = %d, want %d", got, tt.wantBroadcasts)
			}
		})
	}
}

func TestPaneMetaRefreshDisabled(t *testing.T) {
	t.Parallel()

	f := newPaneMetaFixture(t)
	mustSessionMutation(t, f.sess, func(sess *Session) { sess.DisablePaneMetaAutoRefresh = true })
	f.start()
	f.output()

	if got := f.detects.Load(); got != 0 {
		t.Fatalf("detections = %d, want none while auto refresh is disabled", got)
	}
}

func TestOutputBeforeStartDoesNotRefresh(t *testing.T) {
	t.Parallel()

	f := newPaneMetaFixture(t)
	f.output()

	if got := f.detects.Load(); got != 0 {
		t.Fatalf("detections = %d, want none before the server's options are final", got)
	}
}

// blockDetection makes every detection report on started and then wait for a
// cwd to return.
func (f *paneMetaFixture) blockDetection() (started chan struct{}, results chan string) {
	started, results = make(chan struct{}, 8), make(chan string)
	mustSessionMutation(f.t, f.sess, func(sess *Session) {
		sess.PaneMetaResolver = func(*mux.Pane) (string, string) {
			f.detects.Add(1)
			started <- struct{}{}
			return <-results, ""
		}
	})
	return started, results
}

func TestPaneMetaRefreshRunsOneAtATimeAndKeepsTheNewest(t *testing.T) {
	t.Parallel()

	f := newPaneMetaFixture(t)
	started, results := f.blockDetection()
	f.sess.enqueueEvent(f.sess.context(), paneMetaStartEvent{})
	<-started

	// Two idle transitions and an overdue busy check arrive meanwhile.
	f.clock.Advance(paneMetaRefreshInterval)
	f.sess.enqueueIdleTimeout(f.pane.ID)
	f.sess.enqueueIdleTimeout(f.pane.ID)
	f.sess.enqueuePaneOutput(f.pane.ID, []byte("tick"), 0)
	f.meta() // every event above is handled
	if got := f.detects.Load(); got != 1 {
		t.Fatalf("detections started = %d, want 1 while the first is in flight", got)
	}

	results <- "/old"
	<-started
	results <- "/new"
	f.awaitChecks()

	if got := f.detects.Load(); got != 2 {
		t.Fatalf("detections = %d, want one more for everything asked meanwhile", got)
	}
	if got := f.meta().cwd; got != "/new" {
		t.Fatalf("cwd = %q, want /new", got)
	}
}

func TestPaneMetaResultForReplacedPaneIsDropped(t *testing.T) {
	t.Parallel()

	f := newPaneMetaFixture(t)
	started, results := f.blockDetection()
	stale := mustSessionQuery(t, f.sess, func(sess *Session) *paneMetaState {
		sess.refreshPaneMeta(f.pane)
		return sess.ensurePaneMetaRefresher().panes[f.pane.ID]
	})
	<-started

	replacement := newFakePane(f.pane.ID, f.pane.Meta, 80, 23, nil, nil, nil)
	mustSessionMutation(t, f.sess, func(sess *Session) {
		if err := sess.replacePaneInstance(f.pane, replacement, sess.Windows[0]); err != nil {
			t.Error(err)
		}
	})
	f.sess.enqueueEvent(f.sess.context(), paneMetaResultEvent{state: stale, detected: true, meta: paneMeta{cwd: "/stale"}})
	results <- "/stale"

	mustSessionMutation(t, f.sess, func(*Session) {
		if got := replacement.LiveCwd() + f.pane.LiveCwd(); got != "" {
			t.Errorf("cwd = %q, want the stale result dropped", got)
		}
	})
}
