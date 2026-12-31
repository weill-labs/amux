// Package agentsession identifies the coding-agent session (Claude Code,
// Codex, Antigravity) running as a pane's foreground process, so `amux list`
// can link a pane to the agent session inside it.
//
// Detection is cheap: one process lookup (sysctl or /proc read) and at most
// one small file read per call, no subprocesses.
//
// Claude Code writes <config-dir>/sessions/<pid>.json for each interactive
// process, holding its session ID, display name and status. The file name
// is the PID of the claude process, which is the foreground process-group
// leader of the pane. Codex writes no per-process file, so Detect reports a
// Codex pane by process name only; MatchCodexSessions matches Codex panes to
// sessions from Codex's session logs. Antigravity is known by process
// name only: its sessions are not looked up. To add another agent, extend
// Detect.
package agentsession

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"time"
)

// Agent kinds reported in Info.Kind.
const (
	KindClaude      = "claude"
	KindCodex       = "codex"
	KindAntigravity = "antigravity"
)

// staleSlack tolerates clock granularity between the process start time and
// the startedAt timestamp Claude Code records just after startup.
const staleSlack = 2 * time.Second

// shortIDLen is how much of a session ID the compact form keeps.
const shortIDLen = 8

// Info describes the agent session in a pane. The zero value means no agent
// was detected.
type Info struct {
	Kind string
	// SessionID is empty when the agent's session is unknown, as it always
	// is for Antigravity.
	SessionID   string
	SessionName string
	// SessionPath is the session's log file; set for Codex only.
	SessionPath string
	// State is the agent's self-reported status, verbatim (Claude Code
	// reports idle, busy or shell).
	State string
}

// IsZero reports whether no agent was detected.
func (i Info) IsZero() bool {
	return i == Info{}
}

// Short renders a compact label such as "claude:e30397f9", or just the kind
// when the session ID is unknown.
func (i Info) Short() string {
	if i.SessionID == "" {
		return i.Kind
	}
	id := i.SessionID
	if len(id) > shortIDLen {
		id = id[:shortIDLen]
	}
	return i.Kind + ":" + id
}

// Process describes a candidate agent process.
type Process struct {
	PID  int
	Name string
	// Start is the process start time; zero when the platform cannot report it.
	Start time.Time
}

// Detector identifies agent sessions. Construct it with NewDetector in
// production; tests fill the fields with fakes.
type Detector struct {
	// ClaudeConfigDir is Claude Code's config directory, which holds its
	// session transcripts under projects/.
	ClaudeConfigDir string
	// ClaudeSessionsDir holds Claude Code's per-process <pid>.json files.
	ClaudeSessionsDir string
	// CodexSessionsDir holds Codex's session logs (rollout-*.jsonl).
	CodexSessionsDir string
	ReadFile         func(name string) ([]byte, error)
	Lookup           func(pid int) (Process, bool)
	// Args reports a process's argv; nil or a false result means unknown.
	Args func(pid int) ([]string, bool)
	// Cwd reports a process's working directory; nil or "" means unknown.
	// NewDetector leaves it nil: the mux package owns cwd lookup.
	Cwd func(pid int) string
	// ListProcesses lists every process on the machine; nil or a false
	// result means unknown.
	ListProcesses func() ([]Process, bool)
}

// NewDetector returns a Detector reading Claude Code's sessions directory
// under $CLAUDE_CONFIG_DIR, or ~/.claude when that is unset, and Codex's
// under $CODEX_HOME, or ~/.codex.
func NewDetector(getenv func(string) string, home string) Detector {
	configDir := getenv("CLAUDE_CONFIG_DIR")
	if configDir == "" && home != "" {
		configDir = filepath.Join(home, ".claude")
	}
	sessionsDir := ""
	if configDir != "" {
		sessionsDir = filepath.Join(configDir, "sessions")
	}
	codexHome := getenv("CODEX_HOME")
	if codexHome == "" && home != "" {
		codexHome = filepath.Join(home, ".codex")
	}
	codexSessionsDir := ""
	if codexHome != "" {
		codexSessionsDir = filepath.Join(codexHome, "sessions")
	}
	return Detector{
		ClaudeConfigDir:   configDir,
		ClaudeSessionsDir: sessionsDir,
		CodexSessionsDir:  codexSessionsDir,
		ReadFile:          os.ReadFile,
		Lookup:            LookupProcess,
		Args:              LookupArgs,
		ListProcesses:     ListProcesses,
	}
}

// DetectPID identifies the agent session whose process has the given PID.
func (d Detector) DetectPID(pid int) Info {
	if pid <= 0 {
		return Info{}
	}
	proc, ok := d.Lookup(pid)
	if !ok {
		return Info{}
	}
	return d.Detect(proc)
}

// Detect identifies the agent session running as proc.
func (d Detector) Detect(proc Process) Info {
	if proc.PID <= 0 {
		return Info{}
	}
	if info, ok := d.detectClaude(proc); ok {
		return info
	}
	switch proc.Name {
	case "codex":
		// Codex keeps no per-process session file, so only the kind is
		// known here; see MatchCodexSessions.
		return Info{Kind: KindCodex}
	case "antigravity", "agy":
		// The agy command is usually a wrapper that execs antigravity.
		return Info{Kind: KindAntigravity}
	}
	return Info{}
}

type claudeSessionFile struct {
	PID       int    `json:"pid"`
	SessionID string `json:"sessionId"`
	Name      string `json:"name"`
	Status    string `json:"status"`
	StartedAt int64  `json:"startedAt"` // Unix milliseconds
}

func (d Detector) detectClaude(proc Process) (Info, bool) {
	if d.ClaudeSessionsDir == "" {
		return Info{}, false
	}
	data, err := d.ReadFile(filepath.Join(d.ClaudeSessionsDir, strconv.Itoa(proc.PID)+".json"))
	if err != nil {
		return Info{}, false
	}
	var file claudeSessionFile
	if err := json.Unmarshal(data, &file); err != nil {
		return Info{}, false
	}
	if file.PID != proc.PID || file.SessionID == "" {
		return Info{}, false
	}
	// A file left behind by a crashed claude whose PID was reused predates
	// the current process.
	if !proc.Start.IsZero() && time.UnixMilli(file.StartedAt).Before(proc.Start.Add(-staleSlack)) {
		return Info{}, false
	}
	return Info{
		Kind:        KindClaude,
		SessionID:   file.SessionID,
		SessionName: file.Name,
		State:       file.Status,
	}, true
}
