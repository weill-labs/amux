package server

import (
	"os"
	"strings"

	"github.com/weill-labs/amux/internal/agentsession"
	"github.com/weill-labs/amux/internal/checkpoint"
	"github.com/weill-labs/amux/internal/mux"
)

// CrashRestoreOptions tune how a server restores from a crash checkpoint.
type CrashRestoreOptions struct {
	// ResumeAgents restarts the coding agent each pane was running (the
	// config's [restore] resume_agents), in its resume form.
	ResumeAgents bool
	// Agents finds agent transcripts; the zero value uses the real
	// Claude Code config directory.
	Agents *agentsession.Detector
}

// checkpointPaneAgent records the coding agent leading the pane's
// foreground job, or nil when there is none or it cannot be resumed.
func checkpointPaneAgent(state mux.ForegroundJobState, d agentsession.Detector) *checkpoint.PaneAgent {
	info := detectForegroundAgent(state, d)
	if info.Kind == "" {
		return nil
	}
	agent := &checkpoint.PaneAgent{Kind: info.Kind, SessionID: info.SessionID}
	if info.Kind != agentsession.KindClaude || d.Args == nil {
		return agent
	}
	argv, ok := d.Args(state.ForegroundProcessGroup)
	if !ok {
		return agent
	}
	flags, interactive := agentsession.ClaudeLaunchFlags(argv)
	if !interactive {
		return nil
	}
	agent.Flags = flags
	return agent
}

// agentResumeCommand returns the shell command line that resumes agent in
// cwd, or why it cannot be resumed.
func agentResumeCommand(agent *checkpoint.PaneAgent, cwd string, transcriptExists func(string) bool) (command, skipReason string) {
	switch {
	case agent.Kind == agentsession.KindCodex:
		return "", "Codex records no session ID per pane, so amux cannot tell which session to resume"
	case agent.Kind != agentsession.KindClaude:
		return "", "unknown agent kind " + agent.Kind
	case agent.SessionID == "":
		return "", "session ID unknown"
	case !agentsession.ValidSessionID(agent.SessionID):
		return "", "invalid session ID"
	case !transcriptExists(agent.SessionID):
		return "", "transcript no longer exists"
	}
	words := append([]string{"claude"}, agent.Flags...)
	words = append(words, "--resume", agent.SessionID)
	quoted := make([]string, len(words))
	for i, w := range words {
		quoted[i] = shellQuote(w)
	}
	command = strings.Join(quoted, " ")
	if cwd != "" {
		command = "cd " + shellQuote(cwd) + " && " + command
	}
	return command, ""
}

// shellQuote quotes s for a POSIX shell, leaving plain words as they are.
func shellQuote(s string) string {
	if s != "" && strings.IndexFunc(s, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("_@%+=:,./-", r))
	}) < 0 {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// planAgentResume decides whether crash recovery restarts the agent a pane
// was running. A resume waits in pendingAgentResume until the pane's shell
// first goes idle; every other outcome is logged here.
func (s *Session) planAgentResume(paneID uint32, ps checkpoint.CrashPaneState, opts CrashRestoreOptions) {
	if ps.Agent == nil {
		return
	}
	if !opts.ResumeAgents {
		s.logAgentResume(paneID, ps.Agent, "skipped", "disabled by [restore] resume_agents", "")
		return
	}
	detector := opts.Agents
	if detector == nil {
		home, _ := os.UserHomeDir()
		d := agentsession.NewDetector(os.Getenv, home)
		detector = &d
	}
	command, reason := agentResumeCommand(ps.Agent, ps.Cwd, detector.ClaudeTranscriptExists)
	if command == "" {
		s.logAgentResume(paneID, ps.Agent, "skipped", reason, "")
		return
	}
	if s.pendingAgentResume == nil {
		s.pendingAgentResume = make(map[uint32]pendingAgentResume)
	}
	s.pendingAgentResume[paneID] = pendingAgentResume{agent: *ps.Agent, command: command}
}

type pendingAgentResume struct {
	agent   checkpoint.PaneAgent
	command string
}

// startPendingAgentResume types a planned resume command into the pane's
// shell once it first goes idle, so the shell has drawn its prompt. Only
// the command line is sent: the resumed agent gets no input. jobState
// reports the pane's foreground job; it is read only when a resume is
// pending.
func (s *Session) startPendingAgentResume(pane *mux.Pane, jobState func() mux.ForegroundJobState) {
	resume, ok := s.pendingAgentResume[pane.ID]
	if !ok {
		return
	}
	delete(s.pendingAgentResume, pane.ID)
	if !jobState().Idle {
		s.logAgentResume(pane.ID, &resume.agent, "skipped", "pane is already running a command", resume.command)
		return
	}
	if _, err := pane.Write([]byte(resume.command + "\r")); err != nil {
		s.logAgentResume(pane.ID, &resume.agent, "failed", err.Error(), resume.command)
		return
	}
	s.logAgentResume(pane.ID, &resume.agent, "started", "", resume.command)
}

func (s *Session) logAgentResume(paneID uint32, agent *checkpoint.PaneAgent, outcome, reason, command string) {
	fields := []any{
		"event", "agent_resume",
		"pane_id", paneID,
		"agent", agent.Kind,
		"agent_session_id", agent.SessionID,
		"outcome", outcome,
	}
	if reason != "" {
		fields = append(fields, "reason", reason)
	}
	if command != "" {
		fields = append(fields, "command", command)
	}
	s.logger.Info("agent resume "+outcome, fields...)
}
