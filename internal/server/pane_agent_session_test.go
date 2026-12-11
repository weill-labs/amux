package server

import (
	"testing"

	"github.com/weill-labs/amux/internal/agentsession"
	"github.com/weill-labs/amux/internal/mux"
)

var testClaudeAgent = agentsession.Info{
	Kind:        agentsession.KindClaude,
	SessionID:   "e30397f9-656d-4f79-b56d-69e92f6672b7",
	SessionName: "amux-dev",
	State:       "idle",
}

func newAgentSessionTestSession(t *testing.T, name string) (*Session, *mux.Pane) {
	t.Helper()
	sess := newSession(name)
	stopCrashCheckpointLoop(t, sess)
	t.Cleanup(func() { stopSessionBackgroundLoops(t, sess) })

	pane := newFakePane(1, mux.PaneMeta{
		Name:  "pane-1",
		Host:  mux.DefaultHost,
		Color: "f5e0dc",
	}, 80, 23, nil, nil, nil)
	w := mux.NewWindow(pane, 80, 23)
	w.ID = 1
	w.Name = "window-1"
	sess.Windows = []*mux.Window{w}
	sess.ActiveWindowID = w.ID
	sess.Panes = []*mux.Pane{pane}
	return sess, pane
}

func TestIdleTimeoutEventRefreshesPaneAgentSession(t *testing.T) {
	t.Parallel()

	sess, pane := newAgentSessionTestSession(t, "test-idle-timeout-agent-session")
	sess.PaneMetaResolver = func(*mux.Pane) (string, string) { return "/tmp/repo", "main" }
	sess.PaneAgentResolver = func(*mux.Pane) agentsession.Info { return testClaudeAgent }

	sess.enqueueIdleTimeout(pane.ID)

	waitUntil(t, func() bool {
		return mustSessionQuery(t, sess, func(sess *Session) agentsession.Info {
			return sess.findPaneByID(pane.ID).AgentSession()
		}) == testClaudeAgent
	})

	entries, err := sess.queryPaneListContext(sess.context())
	if err != nil {
		t.Fatalf("queryPaneListContext() error = %v", err)
	}
	listed := toListingPaneEntries(entries)
	if len(listed) != 1 || listed[0].Agent != testClaudeAgent {
		t.Fatalf("listed panes = %+v, want one pane with agent %+v", listed, testClaudeAgent)
	}
}

func TestCwdBranchResultEventClearsPaneAgentSession(t *testing.T) {
	t.Parallel()

	sess, pane := newAgentSessionTestSession(t, "test-cwd-branch-agent-cleared")
	pane.ApplyAgentSession(testClaudeAgent)

	cwdBranchResultEvent{paneID: pane.ID, cwd: "/tmp", branch: "main"}.handle(sess.context(), sess)

	if got := pane.AgentSession(); !got.IsZero() {
		t.Fatalf("AgentSession() = %+v, want cleared after the agent exited", got)
	}
}

func TestDetectPaneAgent(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		nilPane  bool
		resolver func(*mux.Pane) agentsession.Info
		want     agentsession.Info
	}{
		{name: "nil pane", nilPane: true, resolver: func(*mux.Pane) agentsession.Info { return testClaudeAgent }},
		{name: "injected resolver", resolver: func(*mux.Pane) agentsession.Info { return testClaudeAgent }, want: testClaudeAgent},
		{name: "default detector on a pane without a process"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			sess := &Session{PaneAgentResolver: tt.resolver}
			var pane *mux.Pane
			if !tt.nilPane {
				pane = newFakePane(1, mux.PaneMeta{Name: "pane-1"}, 80, 23, nil, nil, nil)
			}
			if got := sess.detectPaneAgent(pane); got != tt.want {
				t.Fatalf("detectPaneAgent() = %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestDetectForegroundAgent(t *testing.T) {
	t.Parallel()

	detector := agentsession.Detector{
		Lookup: func(pid int) (agentsession.Process, bool) {
			return agentsession.Process{PID: pid, Name: "codex"}, true
		},
	}
	tests := []struct {
		name  string
		state mux.ForegroundJobState
		want  agentsession.Info
	}{
		{name: "shell idle", state: mux.ForegroundJobState{Idle: true}},
		{name: "foreground agent", state: mux.ForegroundJobState{ForegroundProcessGroup: 4242}, want: agentsession.Info{Kind: agentsession.KindCodex}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := detectForegroundAgent(tt.state, detector); got != tt.want {
				t.Fatalf("detectForegroundAgent() = %+v, want %+v", got, tt.want)
			}
		})
	}
}
