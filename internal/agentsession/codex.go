package agentsession

import (
	"bufio"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// codexKeptFlags are the Codex flags (as of 0.177) that a resumed session
// keeps; `codex resume` accepts each of them. Flags not listed here are
// dropped with their values.
var codexKeptFlags = map[string]flagArity{
	"-c":                              arityOne,
	"--config":                        arityOne,
	"--enable":                        arityOne,
	"--disable":                       arityOne,
	"--remote":                        arityOne,
	"--remote-auth-token-env":         arityOne,
	"--strict-config":                 arityNone,
	"-m":                              arityOne,
	"--model":                         arityOne,
	"--oss":                           arityNone,
	"--local-provider":                arityOne,
	"-p":                              arityOne,
	"--profile":                       arityOne,
	"-s":                              arityOne,
	"--sandbox":                       arityOne,
	"-a":                              arityOne,
	"--ask-for-approval":              arityOne,
	"--add-dir":                       arityOne,
	"--search":                        arityNone,
	"--no-alt-screen":                 arityNone,
	"--no-daemon":                     arityNone,
	"--yolo":                          arityNone,
	"-C":                              arityOne,
	"--cd":                            arityOne,
	"--dangerously-bypass-hook-trust": arityNone,
	"--dangerously-bypass-approvals-and-sandbox": arityNone,
}

// codexDroppedFlags are flags a resumed session must not repeat: they pick
// a different session, start a cloud session or a new worktree, or attach
// the first prompt's images.
var codexDroppedFlags = map[string]flagArity{
	"--last":                    arityNone,
	"--all":                     arityNone,
	"--include-non-interactive": arityNone,
	"--cloud":                   arityNone,
	"--env":                     arityOne,
	"-i":                        arityMany,
	"--image":                   arityMany,
	"--approve-for-me":          arityNone,
	"--worktree":                arityNone,
}

// CodexLaunch is what a Codex command line says about its session.
type CodexLaunch struct {
	// Flags are the flags a resumed session keeps, such as --model or
	// --yolo.
	Flags []string
	// ResumeID is the session named by `codex resume <id>`, when it is an ID.
	ResumeID string
	// Dir is the -C/--cd directory, as given; empty when absent. Flags
	// keeps it too.
	Dir string
}

// ParseCodexLaunch reads a Codex command line. ok is false when the
// command is not the interactive TUI (a subcommand such as exec or review,
// or --help/--version), which has no session to resume.
//
// argv may start with an interpreter, as in "node /opt/homebrew/bin/codex":
// the arguments are read after the first one named codex.
func ParseCodexLaunch(argv []string) (launch CodexLaunch, ok bool) {
	start := -1
	for i, arg := range argv {
		if filepath.Base(arg) == KindCodex {
			start = i + 1
			break
		}
	}
	if start < 0 {
		return CodexLaunch{}, true
	}
	args := argv[start:]
	positional := 0
	resume := false
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			break // the rest is the prompt
		}
		if !strings.HasPrefix(arg, "-") || arg == "-" {
			switch {
			case positional == 0 && arg == "resume":
				resume = true
			case positional == 0 && isCodexSubcommand(arg):
				return CodexLaunch{}, false
			case positional == 1 && resume && ValidSessionID(arg):
				launch.ResumeID = arg
			}
			positional++
			continue
		}
		name, value, hasValue := strings.Cut(arg, "=")
		switch name {
		case "-h", "--help", "-V", "--version":
			return CodexLaunch{}, false
		}
		arity, kept := codexKeptFlags[name]
		if !kept {
			arity = codexDroppedFlags[name]
		}
		end := i + 1
		if !hasValue {
			end = flagValuesEnd(args, i+1, arity)
			if end > i+1 {
				value = args[i+1]
			}
		}
		if name == "-C" || name == "--cd" {
			launch.Dir = value
		}
		if kept {
			launch.Flags = append(launch.Flags, args[i:end]...)
		}
		i = end - 1
	}
	return launch, true
}

// isCodexSubcommand reports whether arg is a Codex subcommand that does not
// run an interactive session (fork does, under a new session ID). A first
// positional argument that is no subcommand is a prompt.
func isCodexSubcommand(arg string) bool {
	switch arg {
	case "agents", "exec", "e", "exec-server", "review", "login", "logout", "mcp",
		"plugin", "app-server", "remote-control", "app", "completion", "update",
		"doctor", "sandbox", "debug", "queue", "archive", "unarchive", "delete",
		"features", "help", "migrate-rollouts", "migrate-nfs-db":
		return true
	}
	return false
}

// codexRollout is one Codex session log, as far as matching needs it.
type codexRollout struct {
	id          string
	path        string
	dir         string
	interactive bool
	modified    time.Time
}

// CodexSession is a Codex session and its log.
type CodexSession struct {
	ID string
	// Path is the session's rollout-*.jsonl log.
	Path string
}

// MatchCodexSessions returns the session of the Codex TUI running as each
// of pids, or the zero value where it cannot tell.
//
// Codex writes no per-process record: every session's log is
// <codex-home>/sessions/YYYY/MM/DD/rollout-<time>-<id>.jsonl, whose first
// line names the session's directory. A process matches a session when it
// is the only interactive codex process in its directory, on the whole
// machine, and that session is the only interactive one in the directory
// written to since the process started. Matching is deliberately strict,
// since resuming the wrong session is worse than resuming none: a process
// whose start time, argv or directory is unknown, that shares its
// directory with another codex, or that has no candidate session or
// several, gets none.
//
// A process started as `codex resume <id>` takes that ID when no other
// session in its directory has been written to since, which covers a
// resumed session left idle.
func (d Detector) MatchCodexSessions(pids []int) []CodexSession {
	sessions := make([]CodexSession, len(pids))
	if d.CodexSessionsDir == "" || len(pids) == 0 || d.Lookup == nil {
		return sessions
	}
	dirCount, ok := d.codexProcessDirs()
	if !ok {
		return sessions
	}
	type pane struct {
		start    time.Time
		dir      string
		resumeID string
	}
	panes := make([]pane, len(pids))
	var since time.Time
	for i, pid := range pids {
		proc, ok := d.Lookup(pid)
		if !ok || proc.Start.IsZero() {
			continue
		}
		dir, launch, ok := d.codexProcess(pid)
		if !ok || dir == "" || dirCount[dir] != 1 {
			continue
		}
		panes[i] = pane{start: proc.Start, dir: dir, resumeID: launch.ResumeID}
		if since.IsZero() || proc.Start.Before(since) {
			since = proc.Start
		}
	}
	if since.IsZero() {
		return sessions
	}
	rollouts := d.codexRollouts(since.Add(-staleSlack))
	for i, p := range panes {
		if p.dir == "" {
			continue
		}
		var candidates []CodexSession
		for _, r := range rollouts.recent {
			if r.interactive && r.dir == p.dir && !r.modified.Before(p.start.Add(-staleSlack)) {
				candidates = append(candidates, CodexSession{ID: r.id, Path: r.path})
			}
		}
		switch {
		case p.resumeID != "" && len(candidates) == 0 && rollouts.paths[p.resumeID] != "":
			sessions[i] = CodexSession{ID: p.resumeID, Path: rollouts.paths[p.resumeID]}
		case p.resumeID != "" && len(candidates) == 1 && candidates[0].ID == p.resumeID:
			sessions[i] = candidates[0]
		case p.resumeID == "" && len(candidates) == 1:
			sessions[i] = candidates[0]
		}
	}
	return sessions
}

// codexProcess reports the session directory and launch of the codex
// process pid. ok is false when its argv or cwd is unknown or it is not the
// interactive TUI.
func (d Detector) codexProcess(pid int) (dir string, launch CodexLaunch, ok bool) {
	if d.Args == nil || d.Cwd == nil {
		return "", CodexLaunch{}, false
	}
	argv, ok := d.Args(pid)
	if !ok {
		return "", CodexLaunch{}, false
	}
	launch, interactive := ParseCodexLaunch(argv)
	if !interactive {
		return "", CodexLaunch{}, false
	}
	cwd := d.Cwd(pid)
	if cwd == "" {
		return "", CodexLaunch{}, false
	}
	dir = cwd
	if launch.Dir != "" {
		dir = launch.Dir
		if !filepath.IsAbs(dir) {
			dir = filepath.Join(cwd, dir)
		}
	}
	return canonicalDir(dir), launch, true
}

// codexProcessDirs counts the interactive codex processes on the machine
// by session directory. ok is false when the process list is unavailable.
// A codex process whose argv or cwd cannot be read (one of another user's)
// is not counted.
func (d Detector) codexProcessDirs() (map[string]int, bool) {
	if d.ListProcesses == nil {
		return nil, false
	}
	procs, ok := d.ListProcesses()
	if !ok {
		return nil, false
	}
	counts := make(map[string]int)
	for _, proc := range procs {
		if proc.Name != KindCodex {
			continue
		}
		if dir, _, ok := d.codexProcess(proc.PID); ok {
			counts[dir]++
		}
	}
	return counts, true
}

type codexRolloutSet struct {
	// recent holds the logs modified at or after the cutoff.
	recent []codexRollout
	// paths maps the session ID of every log, recent or not, to its path.
	paths map[string]string
}

// codexRollouts lists Codex's session logs, reading the first line of each
// log modified at or after since.
func (d Detector) codexRollouts(since time.Time) codexRolloutSet {
	set := codexRolloutSet{paths: make(map[string]string)}
	_ = filepath.WalkDir(d.CodexSessionsDir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return nil
		}
		id, ok := codexRolloutID(entry.Name())
		if !ok || !entry.Type().IsRegular() {
			return nil
		}
		set.paths[id] = path
		info, err := entry.Info()
		if err != nil || info.ModTime().Before(since) {
			return nil
		}
		meta, ok := readCodexSessionMeta(path)
		if !ok || meta.ID != id {
			return nil
		}
		set.recent = append(set.recent, codexRollout{
			id:          id,
			path:        path,
			dir:         canonicalDir(meta.Cwd),
			interactive: meta.interactive(),
			modified:    info.ModTime(),
		})
		return nil
	})
	return set
}

// codexRolloutID returns the session ID in a log name such as
// rollout-2026-12-04T10-09-23-01a2423f-2208-7472-877b-1133c5b8cdb7.jsonl.
func codexRolloutID(name string) (string, bool) {
	const uuidLen = 36
	rest, ok := strings.CutPrefix(name, "rollout-")
	if !ok {
		return "", false
	}
	rest, ok = strings.CutSuffix(rest, ".jsonl")
	if !ok || len(rest) < uuidLen {
		return "", false
	}
	id := rest[len(rest)-uuidLen:]
	if !ValidSessionID(id) || strings.Count(id, "-") != 4 {
		return "", false
	}
	return id, true
}

// maxCodexMetaLine bounds the first line of a session log, which holds the
// session's base instructions.
const maxCodexMetaLine = 4 << 20

type codexSessionMeta struct {
	ID         string          `json:"id"`
	Cwd        string          `json:"cwd"`
	Originator string          `json:"originator"`
	Source     json.RawMessage `json:"source"`
}

// interactive reports whether the session came from the Codex TUI, as
// opposed to `codex exec`, a subagent, or an editor or app client.
func (m codexSessionMeta) interactive() bool {
	switch m.Originator {
	case "codex-tui", "codex_cli_rs":
		return true
	case "":
		var source string
		return json.Unmarshal(m.Source, &source) == nil && source == "cli"
	}
	return false
}

func readCodexSessionMeta(path string) (codexSessionMeta, bool) {
	f, err := os.Open(path)
	if err != nil {
		return codexSessionMeta{}, false
	}
	defer f.Close()
	r := bufio.NewReaderSize(f, 64<<10)
	var line []byte
	for {
		chunk, err := r.ReadSlice('\n')
		line = append(line, chunk...)
		if !errors.Is(err, bufio.ErrBufferFull) || len(line) > maxCodexMetaLine {
			break
		}
	}
	var entry struct {
		Type    string           `json:"type"`
		Payload codexSessionMeta `json:"payload"`
	}
	if json.Unmarshal(line, &entry) != nil || entry.Type != "session_meta" {
		return codexSessionMeta{}, false
	}
	return entry.Payload, true
}

// CodexRolloutExists reports whether Codex still has the log of session id.
func (d Detector) CodexRolloutExists(id string) bool {
	if d.CodexSessionsDir == "" || !ValidSessionID(id) {
		return false
	}
	return d.codexRollouts(time.Now().Add(time.Hour)).paths[id] != ""
}

// canonicalDir resolves symlinks in dir, so /tmp and /private/tmp compare
// equal; a directory that cannot be resolved is only cleaned.
func canonicalDir(dir string) string {
	if dir == "" {
		return ""
	}
	if resolved, err := filepath.EvalSymlinks(dir); err == nil {
		return resolved
	}
	return filepath.Clean(dir)
}
