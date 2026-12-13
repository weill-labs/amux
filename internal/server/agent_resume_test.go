package server

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/weill-labs/amux/internal/agentsession"
	"github.com/weill-labs/amux/internal/checkpoint"
	"github.com/weill-labs/amux/internal/mux"
)

const testAgentSessionID = "e30397f9-656d-4f79-b56d-69e92f6672b7"

// fakeAgentDetector reports a claude session for pid 42 with the given
// argv, and a codex process for pid 43.
func fakeAgentDetector(argv []string, argsOK bool) agentsession.Detector {
	return agentsession.Detector{
		ClaudeSessionsDir: "/c/sessions",
		ReadFile: func(name string) ([]byte, error) {
			if name == "/c/sessions/42.json" {
				return []byte(`{"pid":42,"sessionId":"` + testAgentSessionID + `","status":"idle"}`), nil
			}
			return nil, fs.ErrNotExist
		},
		Lookup: func(pid int) (agentsession.Process, bool) {
			switch pid {
			case 42:
				return agentsession.Process{PID: 42, Name: "claude"}, true
			case 43:
				return agentsession.Process{PID: 43, Name: "codex"}, true
			}
			return agentsession.Process{}, false
		},
		Args: func(int) ([]string, bool) { return argv, argsOK },
	}
}

func TestCheckpointPaneAgent(t *testing.T) {
	t.Parallel()

	busy := func(pgid int) mux.ForegroundJobState { return mux.ForegroundJobState{ForegroundProcessGroup: pgid} }
	tests := []struct {
		name     string
		state    mux.ForegroundJobState
		detector agentsession.Detector
		want     *checkpoint.PaneAgent
	}{
		{
			name:     "claude keeps its launch flags",
			state:    busy(42),
			detector: fakeAgentDetector([]string{"claude", "--dangerously-skip-permissions", "--continue", "fix it"}, true),
			want:     &checkpoint.PaneAgent{Kind: "claude", SessionID: testAgentSessionID, Flags: []string{"--dangerously-skip-permissions"}},
		},
		{
			name:     "claude argv unknown",
			state:    busy(42),
			detector: fakeAgentDetector(nil, false),
			want:     &checkpoint.PaneAgent{Kind: "claude", SessionID: testAgentSessionID},
		},
		{
			name:     "claude in print mode is not an interactive session",
			state:    busy(42),
			detector: fakeAgentDetector([]string{"claude", "-p", "hi"}, true),
			want:     nil,
		},
		{
			name:     "codex records its kind only",
			state:    busy(43),
			detector: fakeAgentDetector([]string{"codex", "--yolo"}, true),
			want:     &checkpoint.PaneAgent{Kind: "codex"},
		},
		{
			name:     "idle shell",
			state:    mux.ForegroundJobState{Idle: true},
			detector: fakeAgentDetector(nil, false),
			want:     nil,
		},
		{
			name:     "some other program",
			state:    busy(44),
			detector: fakeAgentDetector(nil, false),
			want:     nil,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := checkpointPaneAgent(tt.state, tt.detector); !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("checkpointPaneAgent() = %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestAgentResumeCommand(t *testing.T) {
	t.Parallel()

	exists := func(id string) bool { return id == testAgentSessionID }
	claude := func(flags ...string) *checkpoint.PaneAgent {
		return &checkpoint.PaneAgent{Kind: "claude", SessionID: testAgentSessionID, Flags: flags}
	}
	tests := []struct {
		name        string
		agent       *checkpoint.PaneAgent
		cwd         string
		wantCommand string
		wantReason  string
	}{
		{
			name:        "flags and cwd",
			agent:       claude("--dangerously-skip-permissions", "--model", "opus"),
			cwd:         "/Users/me/repo",
			wantCommand: "cd /Users/me/repo && claude --dangerously-skip-permissions --model opus --resume " + testAgentSessionID,
		},
		{
			name:        "words that need quoting",
			agent:       claude("--append-system-prompt", "be brief, it's late"),
			cwd:         "/tmp/my repo",
			wantCommand: `cd '/tmp/my repo' && claude --append-system-prompt 'be brief, it'\''s late' --resume ` + testAgentSessionID,
		},
		{
			name:        "no cwd",
			agent:       claude(),
			wantCommand: "claude --resume " + testAgentSessionID,
		},
		{
			name:       "codex",
			agent:      &checkpoint.PaneAgent{Kind: "codex"},
			wantReason: "Codex records no session ID per pane, so amux cannot tell which session to resume",
		},
		{
			name:       "unknown kind",
			agent:      &checkpoint.PaneAgent{Kind: "aider"},
			wantReason: "unknown agent kind aider",
		},
		{
			name:       "session id unknown",
			agent:      &checkpoint.PaneAgent{Kind: "claude"},
			wantReason: "session ID unknown",
		},
		{
			name:       "invalid session id",
			agent:      &checkpoint.PaneAgent{Kind: "claude", SessionID: "x; rm -rf ~"},
			wantReason: "invalid session ID",
		},
		{
			name:       "transcript gone",
			agent:      &checkpoint.PaneAgent{Kind: "claude", SessionID: "11111111-2222-3333-4444-555555555555"},
			wantReason: "transcript no longer exists",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			command, reason := agentResumeCommand(tt.agent, tt.cwd, exists)
			if command != tt.wantCommand || reason != tt.wantReason {
				t.Fatalf("agentResumeCommand() = %q, %q, want %q, %q", command, reason, tt.wantCommand, tt.wantReason)
			}
		})
	}
}

func TestShellQuote(t *testing.T) {
	t.Parallel()

	tests := map[string]string{
		"--model":  "--model",
		"":         "''",
		"a b":      "'a b'",
		"it's":     `'it'\''s'`,
		"$HOME":    "'$HOME'",
		"/a/b.c-d": "/a/b.c-d",
	}
	for in, want := range tests {
		if got := shellQuote(in); got != want {
			t.Errorf("shellQuote(%q) = %q, want %q", in, got, want)
		}
	}
}

// newAgentResumeTestSession returns a session with an audit logger and one
// process-less pane whose input lands in *typed, or fails with inputErr.
func newAgentResumeTestSession(t *testing.T, inputErr error) (*Session, *mux.Pane, *lockedBuffer, *[]byte) {
	t.Helper()
	logger, buf := newAuditTestLogger()
	sess := newSession("agent-resume")
	sess.logger = logger
	stopCrashCheckpointLoop(t, sess)
	t.Cleanup(func() { stopSessionBackgroundLoops(t, sess) })

	var typed []byte
	pane := newFakePane(1, mux.PaneMeta{Name: "pane-1", Host: mux.DefaultHost}, 80, 23, nil, nil, func(data []byte) (int, error) {
		if inputErr != nil {
			return 0, inputErr
		}
		typed = append(typed, data...)
		return len(data), nil
	})
	return sess, pane, buf, &typed
}

// agentResumeRecords returns the agent_resume audit records as
// outcome/reason pairs.
func agentResumeRecords(t *testing.T, buf *lockedBuffer) [][2]any {
	t.Helper()
	var out [][2]any
	for _, r := range parseAuditRecords(t, buf) {
		if r["event"] == "agent_resume" {
			out = append(out, [2]any{r["outcome"], r["reason"]})
		}
	}
	return out
}

func TestPlanAndStartAgentResume(t *testing.T) {
	t.Parallel()

	configDir := t.TempDir()
	project := filepath.Join(configDir, "projects", "-repo")
	if err := os.MkdirAll(project, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(project, testAgentSessionID+".jsonl"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	agents := &agentsession.Detector{ClaudeConfigDir: configDir}
	claudePane := checkpoint.CrashPaneState{
		ID:    1,
		Cwd:   "/repo",
		Agent: &checkpoint.PaneAgent{Kind: "claude", SessionID: testAgentSessionID, Flags: []string{"--model", "opus"}},
	}
	idle := func() mux.ForegroundJobState { return mux.ForegroundJobState{Idle: true} }
	busy := func() mux.ForegroundJobState { return mux.ForegroundJobState{ForegroundProcessGroup: 7} }
	const wantTyped = "cd /repo && claude --model opus --resume " + testAgentSessionID + "\r"

	tests := []struct {
		name      string
		ps        checkpoint.CrashPaneState
		opts      CrashRestoreOptions
		jobState  func() mux.ForegroundJobState
		inputErr  error
		wantTyped string
		wantLog   [][2]any
	}{
		{
			name:      "resumes once the shell is idle",
			ps:        claudePane,
			opts:      CrashRestoreOptions{ResumeAgents: true, Agents: agents},
			jobState:  idle,
			wantTyped: wantTyped,
			wantLog:   [][2]any{{"started", nil}},
		},
		{
			name:     "disabled",
			ps:       claudePane,
			opts:     CrashRestoreOptions{Agents: agents},
			jobState: idle,
			wantLog:  [][2]any{{"skipped", "disabled by [restore] resume_agents"}},
		},
		{
			name:     "no agent",
			ps:       checkpoint.CrashPaneState{ID: 1, Cwd: "/repo"},
			opts:     CrashRestoreOptions{ResumeAgents: true, Agents: agents},
			jobState: idle,
		},
		{
			name: "session id unknown",
			ps: checkpoint.CrashPaneState{
				ID:    1,
				Agent: &checkpoint.PaneAgent{Kind: "claude"},
			},
			opts:     CrashRestoreOptions{ResumeAgents: true, Agents: agents},
			jobState: idle,
			wantLog:  [][2]any{{"skipped", "session ID unknown"}},
		},
		{
			name:     "transcript gone",
			ps:       claudePane,
			opts:     CrashRestoreOptions{ResumeAgents: true, Agents: &agentsession.Detector{ClaudeConfigDir: t.TempDir()}},
			jobState: idle,
			wantLog:  [][2]any{{"skipped", "transcript no longer exists"}},
		},
		{
			name:     "shell already busy",
			ps:       claudePane,
			opts:     CrashRestoreOptions{ResumeAgents: true, Agents: agents},
			jobState: busy,
			wantLog:  [][2]any{{"skipped", "pane is already running a command"}},
		},
		{
			name:     "typing fails",
			ps:       claudePane,
			opts:     CrashRestoreOptions{ResumeAgents: true, Agents: agents},
			jobState: idle,
			inputErr: errors.New("pty closed"),
			wantLog:  [][2]any{{"failed", "pty closed"}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			sess, pane, buf, typed := newAgentResumeTestSession(t, tt.inputErr)

			sess.planAgentResume(pane.ID, tt.ps, tt.opts)
			sess.startPendingAgentResume(pane, tt.jobState)
			// A later idle transition must not type the command again.
			sess.startPendingAgentResume(pane, tt.jobState)

			if string(*typed) != tt.wantTyped {
				t.Errorf("typed %q, want %q", *typed, tt.wantTyped)
			}
			if got := agentResumeRecords(t, buf); !reflect.DeepEqual(got, tt.wantLog) {
				t.Errorf("agent_resume log = %v, want %v", got, tt.wantLog)
			}
		})
	}
}

func TestPlanAgentResumeDefaultsToTheUsersClaudeConfig(t *testing.T) {
	t.Parallel()

	sess, pane, buf, _ := newAgentResumeTestSession(t, nil)
	ps := checkpoint.CrashPaneState{
		ID:    1,
		Agent: &checkpoint.PaneAgent{Kind: "claude", SessionID: "00000000-0000-0000-0000-000000000000"},
	}
	sess.planAgentResume(pane.ID, ps, CrashRestoreOptions{ResumeAgents: true})

	want := [][2]any{{"skipped", "transcript no longer exists"}}
	if got := agentResumeRecords(t, buf); !reflect.DeepEqual(got, want) {
		t.Fatalf("agent_resume log = %v, want %v", got, want)
	}
}
