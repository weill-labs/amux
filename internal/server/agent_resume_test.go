package server

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/weill-labs/amux/internal/agentsession"
	"github.com/weill-labs/amux/internal/checkpoint"
	"github.com/weill-labs/amux/internal/mux"
)

const (
	testAgentSessionID = "e30397f9-656d-4f79-b56d-69e92f6672b7"
	testCodexSessionID = "01a2423f-2208-7472-877b-1133c5b8cdb7"
)

// newTranscriptDetector returns a detector whose Claude config holds a
// transcript for testAgentSessionID and whose Codex home holds a session
// log for testCodexSessionID.
func newTranscriptDetector(t *testing.T) *agentsession.Detector {
	t.Helper()
	configDir := t.TempDir()
	project := filepath.Join(configDir, "projects", "-repo")
	if err := os.MkdirAll(project, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(project, testAgentSessionID+".jsonl"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	codexSessions := filepath.Join(t.TempDir(), "sessions")
	day := filepath.Join(codexSessions, "2026", "12", "04")
	if err := os.MkdirAll(day, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(day, "rollout-2026-12-04T10-09-23-"+testCodexSessionID+".jsonl"), []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return &agentsession.Detector{ClaudeConfigDir: configDir, CodexSessionsDir: codexSessions}
}

// fakeAgentDetector reports a claude session for pid 42 with the given
// argv, a codex process for pid 43 and an antigravity process for pid 45.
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
			case 45:
				return agentsession.Process{PID: 45, Name: "antigravity"}, true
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
			name:     "codex keeps its launch flags; matchCodexAgents finds the session",
			state:    busy(43),
			detector: fakeAgentDetector([]string{"codex", "--yolo", "fix it"}, true),
			want:     &checkpoint.PaneAgent{Kind: "codex", Flags: []string{"--yolo"}},
		},
		{
			name:     "codex exec is not an interactive session",
			state:    busy(43),
			detector: fakeAgentDetector([]string{"codex", "exec", "hi"}, true),
			want:     nil,
		},
		{
			name:     "codex argv unknown",
			state:    busy(43),
			detector: fakeAgentDetector(nil, false),
			want:     &checkpoint.PaneAgent{Kind: "codex"},
		},
		{
			name:     "no argv lookup",
			state:    busy(42),
			detector: func() agentsession.Detector { d := fakeAgentDetector(nil, false); d.Args = nil; return d }(),
			want:     &checkpoint.PaneAgent{Kind: "claude", SessionID: testAgentSessionID},
		},
		{
			name:     "antigravity is not resumed",
			state:    busy(45),
			detector: fakeAgentDetector([]string{"antigravity", "--conversation", testAgentSessionID}, true),
			want:     nil,
		},
		{
			name:     "antigravity argv unknown",
			state:    busy(45),
			detector: fakeAgentDetector(nil, false),
			want:     nil,
		},
		{
			name:     "antigravity without argv lookup",
			state:    busy(45),
			detector: func() agentsession.Detector { d := fakeAgentDetector(nil, false); d.Args = nil; return d }(),
			want:     nil,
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

	detector := newTranscriptDetector(t)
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
			name:        "codex",
			agent:       &checkpoint.PaneAgent{Kind: "codex", SessionID: testCodexSessionID, Flags: []string{"--yolo", "-m", "gpt-5"}},
			cwd:         "/Users/me/repo",
			wantCommand: "cd /Users/me/repo && codex resume --yolo -m gpt-5 " + testCodexSessionID,
		},
		{
			name:       "codex not matched",
			agent:      &checkpoint.PaneAgent{Kind: "codex"},
			wantReason: "amux could not match this pane to exactly one Codex session",
		},
		{
			name:       "codex log gone",
			agent:      &checkpoint.PaneAgent{Kind: "codex", SessionID: "01a23f59-8f15-7651-be38-78a4d87d4b2b"},
			wantReason: "transcript no longer exists",
		},
		{
			name:       "antigravity",
			agent:      &checkpoint.PaneAgent{Kind: "antigravity", SessionID: testAgentSessionID},
			wantReason: "unknown agent kind antigravity",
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
			command, reason := agentResumeCommand(tt.agent, tt.cwd, detector)
			if command != tt.wantCommand || reason != tt.wantReason {
				t.Fatalf("agentResumeCommand() = %q, %q, want %q, %q", command, reason, tt.wantCommand, tt.wantReason)
			}
		})
	}
}

func TestMatchCodexAgents(t *testing.T) {
	t.Parallel()

	claude := &checkpoint.PaneAgent{Kind: "claude", SessionID: testAgentSessionID}
	codexA := &checkpoint.PaneAgent{Kind: "codex"}
	codexB := &checkpoint.PaneAgent{Kind: "codex"}
	agents := []*checkpoint.PaneAgent{claude, nil, codexA, codexB}
	pgids := []int{42, 0, 43, 44}

	var asked []int
	d := agentsession.Detector{
		CodexSessionsDir: "/cx/sessions",
		Lookup: func(pid int) (agentsession.Process, bool) {
			return agentsession.Process{PID: pid, Name: "codex", Start: time.Unix(1, 0)}, true
		},
		ListProcesses: func() ([]agentsession.Process, bool) {
			asked = append(asked, -1)
			return nil, false
		},
	}
	matchCodexAgents(agents, pgids, d)
	// The process list is unavailable, so nothing matches, but both Codex
	// panes were asked about in one pass.
	if len(asked) != 1 || codexA.SessionID != "" || codexB.SessionID != "" || claude.SessionID != testAgentSessionID {
		t.Fatalf("after matchCodexAgents: asked %v, codexA %+v, codexB %+v, claude %+v", asked, codexA, codexB, claude)
	}

	asked = nil
	matchCodexAgents([]*checkpoint.PaneAgent{claude, nil}, []int{42, 0}, d)
	if len(asked) != 0 {
		t.Fatal("matchCodexAgents listed processes with no Codex pane")
	}
}

func TestMatchCodexAgentsFillsSessionIDs(t *testing.T) {
	t.Parallel()

	repo := t.TempDir()
	repoResolved, err := filepath.EvalSymlinks(repo)
	if err != nil {
		t.Fatal(err)
	}
	sessions := filepath.Join(t.TempDir(), "sessions")
	day := filepath.Join(sessions, "2026", "12", "13")
	if err := os.MkdirAll(day, 0o700); err != nil {
		t.Fatal(err)
	}
	meta := `{"type":"session_meta","payload":{"id":"` + testCodexSessionID + `","cwd":"` + repoResolved + `","originator":"codex-tui"}}` + "\n"
	if err := os.WriteFile(filepath.Join(day, "rollout-2026-12-13T10-00-00-"+testCodexSessionID+".jsonl"), []byte(meta), 0o600); err != nil {
		t.Fatal(err)
	}
	start := time.Now().Add(-time.Minute)
	d := agentsession.Detector{
		CodexSessionsDir: sessions,
		Lookup: func(pid int) (agentsession.Process, bool) {
			return agentsession.Process{PID: pid, Name: "codex", Start: start}, true
		},
		Args: func(int) ([]string, bool) { return []string{"codex", "--yolo"}, true },
		Cwd:  func(int) string { return repo },
		ListProcesses: func() ([]agentsession.Process, bool) {
			return []agentsession.Process{{PID: 43, Name: "codex", Start: start}}, true
		},
	}
	agent := &checkpoint.PaneAgent{Kind: "codex", Flags: []string{"--yolo"}}
	matchCodexAgents([]*checkpoint.PaneAgent{agent}, []int{43}, d)
	if agent.SessionID != testCodexSessionID {
		t.Fatalf("SessionID = %q, want %q", agent.SessionID, testCodexSessionID)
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

	agents := newTranscriptDetector(t)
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
			name: "resumes codex",
			ps: checkpoint.CrashPaneState{
				ID:    1,
				Cwd:   "/repo",
				Agent: &checkpoint.PaneAgent{Kind: "codex", SessionID: testCodexSessionID, Flags: []string{"--yolo"}},
			},
			opts:      CrashRestoreOptions{ResumeAgents: true, Agents: agents},
			jobState:  idle,
			wantTyped: "cd /repo && codex resume --yolo " + testCodexSessionID + "\r",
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
