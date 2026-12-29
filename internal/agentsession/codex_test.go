package agentsession

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestParseCodexLaunch(t *testing.T) {
	t.Parallel()

	const id = "01a2423f-2208-7472-877b-1133c5b8cdb7"
	tests := []struct {
		name   string
		argv   []string
		want   CodexLaunch
		wantOK bool
	}{
		{
			name:   "plain tui",
			argv:   []string{"codex"},
			wantOK: true,
		},
		{
			name:   "keeps launch flags and drops the prompt",
			argv:   []string{"/opt/homebrew/bin/codex", "--yolo", "-m", "gpt-5", "--search", "fix the bug"},
			want:   CodexLaunch{Flags: []string{"--yolo", "-m", "gpt-5", "--search"}},
			wantOK: true,
		},
		{
			name:   "node wrapper",
			argv:   []string{"node", "/opt/homebrew/bin/codex", "--model=gpt-5"},
			want:   CodexLaunch{Flags: []string{"--model=gpt-5"}},
			wantOK: true,
		},
		{
			name:   "resume by id",
			argv:   []string{"codex", "--yolo", "resume", id},
			want:   CodexLaunch{Flags: []string{"--yolo"}, ResumeID: id},
			wantOK: true,
		},
		{
			name:   "resume by name is not an id",
			argv:   []string{"codex", "resume", "my-session"},
			wantOK: true,
		},
		{
			name:   "resume drops session pickers",
			argv:   []string{"codex", "resume", "--last", "--all", "-s", "workspace-write"},
			want:   CodexLaunch{Flags: []string{"-s", "workspace-write"}},
			wantOK: true,
		},
		{
			name:   "drops images and cloud flags with their values",
			argv:   []string{"codex", "-i", "a.png", "b.png", "--env", "e1", "--cloud", "--worktree", "-a", "never"},
			want:   CodexLaunch{Flags: []string{"-a", "never"}},
			wantOK: true,
		},
		{
			name:   "drops unknown flags",
			argv:   []string{"codex", "--brand-new", "-p", "work"},
			want:   CodexLaunch{Flags: []string{"-p", "work"}},
			wantOK: true,
		},
		{
			name:   "cd directory",
			argv:   []string{"codex", "-C", "sub/dir", "--no-alt-screen"},
			want:   CodexLaunch{Flags: []string{"-C", "sub/dir", "--no-alt-screen"}, Dir: "sub/dir"},
			wantOK: true,
		},
		{
			name:   "cd directory with equals",
			argv:   []string{"codex", "--cd=/repo"},
			want:   CodexLaunch{Flags: []string{"--cd=/repo"}, Dir: "/repo"},
			wantOK: true,
		},
		{
			name:   "config override keeps its value",
			argv:   []string{"codex", "-c", "model_reasoning_effort=high"},
			want:   CodexLaunch{Flags: []string{"-c", "model_reasoning_effort=high"}},
			wantOK: true,
		},
		{
			name:   "fork is interactive under a new session",
			argv:   []string{"codex", "fork", id},
			wantOK: true,
		},
		{
			name:   "prompt after double dash",
			argv:   []string{"codex", "--search", "--", "--yolo"},
			want:   CodexLaunch{Flags: []string{"--search"}},
			wantOK: true,
		},
		{name: "exec", argv: []string{"codex", "exec", "hi"}},
		{name: "exec alias", argv: []string{"codex", "--yolo", "e", "hi"}},
		{name: "review", argv: []string{"codex", "review"}},
		{name: "app server", argv: []string{"codex", "app-server", "--listen", "unix://"}},
		{name: "help", argv: []string{"codex", "--help"}},
		{name: "version", argv: []string{"codex", "-V"}},
		{
			name:   "no codex argument",
			argv:   []string{"node", "cli.js"},
			wantOK: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, ok := ParseCodexLaunch(tt.argv)
			if ok != tt.wantOK || !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("ParseCodexLaunch(%q) = %+v, %v, want %+v, %v", tt.argv, got, ok, tt.want, tt.wantOK)
			}
		})
	}
}

func TestCodexRolloutID(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		file   string
		want   string
		wantOK bool
	}{
		{
			name:   "rollout",
			file:   "rollout-2026-12-04T10-09-23-01a2423f-2208-7472-877b-1133c5b8cdb7.jsonl",
			want:   "01a2423f-2208-7472-877b-1133c5b8cdb7",
			wantOK: true,
		},
		{name: "not a rollout", file: "notes-2026-12-04T10-09-23-01a2423f-2208-7472-877b-1133c5b8cdb7.jsonl"},
		{name: "not jsonl", file: "rollout-2026-12-04T10-09-23-01a2423f-2208-7472-877b-1133c5b8cdb7.json"},
		{name: "too short", file: "rollout-1.jsonl"},
		{name: "not a uuid", file: "rollout-2026-12-04T10-09-23-zzzzzzzz-2208-7472-877b-1133c5b8cdb7.jsonl"},
		{name: "wrong shape", file: "rollout-2026-12-04T10-01a2423f22087472877b1133c5b8cdb7aaaa.jsonl"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, ok := codexRolloutID(tt.file)
			if got != tt.want || ok != tt.wantOK {
				t.Fatalf("codexRolloutID(%q) = %q, %v, want %q, %v", tt.file, got, ok, tt.want, tt.wantOK)
			}
		})
	}
}

// codexWorld is a fake machine for MatchCodexSessions: codex processes by
// PID, and a Codex home whose session logs the test writes.
type codexWorld struct {
	t        *testing.T
	sessions string
	paths    map[string]string // log path by session ID
	procs    map[int]codexProc
	listOK   bool
}

type codexProc struct {
	name  string
	start time.Time
	argv  []string
	cwd   string
}

func newCodexWorld(t *testing.T) *codexWorld {
	return &codexWorld{t: t, sessions: filepath.Join(t.TempDir(), "sessions"), paths: map[string]string{}, procs: map[int]codexProc{}, listOK: true}
}

func (w *codexWorld) detector() Detector {
	return Detector{
		CodexSessionsDir: w.sessions,
		Lookup: func(pid int) (Process, bool) {
			p, ok := w.procs[pid]
			return Process{PID: pid, Name: p.name, Start: p.start}, ok
		},
		Args: func(pid int) ([]string, bool) {
			p, ok := w.procs[pid]
			return p.argv, ok && p.argv != nil
		},
		Cwd: func(pid int) string { return w.procs[pid].cwd },
		ListProcesses: func() ([]Process, bool) {
			var out []Process
			for pid, p := range w.procs {
				out = append(out, Process{PID: pid, Name: p.name, Start: p.start})
			}
			return out, w.listOK
		},
	}
}

// rollout writes a session log for id, last written at modified.
func (w *codexWorld) rollout(id, cwd, originator string, modified time.Time) string {
	w.t.Helper()
	meta := `{"timestamp":"2026-12-04T04:39:23.675Z","type":"session_meta","payload":{"id":"` + id +
		`","cwd":"` + cwd + `","originator":"` + originator + `","source":"cli"}}` + "\n"
	return w.writeRollout(id, meta, modified)
}

func (w *codexWorld) writeRollout(id, content string, modified time.Time) string {
	w.t.Helper()
	dir := filepath.Join(w.sessions, "2026", "12", "04")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		w.t.Fatal(err)
	}
	path := filepath.Join(dir, "rollout-2026-12-04T10-09-23-"+id+".jsonl")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		w.t.Fatal(err)
	}
	if err := os.Chtimes(path, modified, modified); err != nil {
		w.t.Fatal(err)
	}
	w.paths[id] = path
	return path
}

func TestMatchCodexSessions(t *testing.T) {
	t.Parallel()

	const (
		idA = "01a2423f-2208-7472-877b-1133c5b8cdb7"
		idB = "01a23f59-8f15-7651-be38-78a4d87d4b2b"
		idC = "01a2259b-d9b2-7cc3-aa16-82b51180e381"
	)
	start := time.Date(2026, 12, 10, 11, 41, 0, 0, time.UTC)
	before := start.Add(-time.Hour)
	after := start.Add(time.Minute)

	tests := []struct {
		name  string
		setup func(w *codexWorld, repo, other string)
		pids  []int
		want  []string
	}{
		{
			name: "only session written since start",
			setup: func(w *codexWorld, repo, other string) {
				w.procs[10] = codexProc{name: "codex", start: start, argv: []string{"codex", "--yolo"}, cwd: repo}
				w.rollout(idA, repo, "codex-tui", after)
				w.rollout(idB, repo, "codex-tui", before)
				w.rollout(idC, other, "codex-tui", after)
			},
			pids: []int{10},
			want: []string{idA},
		},
		{
			name: "two panes in separate directories",
			setup: func(w *codexWorld, repo, other string) {
				w.procs[10] = codexProc{name: "codex", start: start, argv: []string{"codex"}, cwd: repo}
				w.procs[11] = codexProc{name: "codex", start: start, argv: []string{"codex"}, cwd: other}
				w.rollout(idA, repo, "codex-tui", after)
				w.rollout(idC, other, "codex_cli_rs", after)
			},
			pids: []int{10, 11},
			want: []string{idA, idC},
		},
		{
			name: "two sessions written since start is ambiguous",
			setup: func(w *codexWorld, repo, other string) {
				w.procs[10] = codexProc{name: "codex", start: start, argv: []string{"codex"}, cwd: repo}
				w.rollout(idA, repo, "codex-tui", after)
				w.rollout(idB, repo, "codex-tui", after)
			},
			pids: []int{10},
			want: []string{""},
		},
		{
			name: "another codex in the same directory is ambiguous",
			setup: func(w *codexWorld, repo, other string) {
				w.procs[10] = codexProc{name: "codex", start: start, argv: []string{"codex"}, cwd: repo}
				w.procs[99] = codexProc{name: "codex", start: before, argv: []string{"codex"}, cwd: repo}
				w.rollout(idA, repo, "codex-tui", after)
			},
			pids: []int{10},
			want: []string{""},
		},
		{
			name: "non-interactive codex in the same directory does not count",
			setup: func(w *codexWorld, repo, other string) {
				w.procs[10] = codexProc{name: "codex", start: start, argv: []string{"codex"}, cwd: repo}
				w.procs[98] = codexProc{name: "codex", start: before, argv: []string{"codex", "exec", "hi"}, cwd: repo}
				w.procs[97] = codexProc{name: "node", start: before, argv: []string{"node", "/bin/codex"}, cwd: repo}
				w.rollout(idA, repo, "codex-tui", after)
				w.rollout(idB, repo, "codex_exec", after)
			},
			pids: []int{10},
			want: []string{idA},
		},
		{
			name: "sessions from editors and subagents do not count",
			setup: func(w *codexWorld, repo, other string) {
				w.procs[10] = codexProc{name: "codex", start: start, argv: []string{"codex"}, cwd: repo}
				w.rollout(idA, repo, "codex-tui", after)
				w.writeRollout(idB, `{"type":"session_meta","payload":{"id":"`+idB+`","cwd":"`+repo+`","source":{"subagent":"review"}}}`+"\n", after)
				w.rollout(idC, repo, "Codex Desktop", after)
			},
			pids: []int{10},
			want: []string{idA},
		},
		{
			name: "older logs without an originator count when from the cli",
			setup: func(w *codexWorld, repo, other string) {
				w.procs[10] = codexProc{name: "codex", start: start, argv: []string{"codex"}, cwd: repo}
				w.rollout(idA, repo, "", after)
			},
			pids: []int{10},
			want: []string{idA},
		},
		{
			name: "nothing written since start",
			setup: func(w *codexWorld, repo, other string) {
				w.procs[10] = codexProc{name: "codex", start: start, argv: []string{"codex"}, cwd: repo}
				w.rollout(idA, repo, "codex-tui", before)
			},
			pids: []int{10},
			want: []string{""},
		},
		{
			name: "resumed session left idle",
			setup: func(w *codexWorld, repo, other string) {
				w.procs[10] = codexProc{name: "codex", start: start, argv: []string{"codex", "resume", idB}, cwd: repo}
				w.rollout(idB, repo, "codex-tui", before)
			},
			pids: []int{10},
			want: []string{idB},
		},
		{
			name: "resumed session written since start",
			setup: func(w *codexWorld, repo, other string) {
				w.procs[10] = codexProc{name: "codex", start: start, argv: []string{"codex", "resume", idB}, cwd: repo}
				w.rollout(idB, repo, "codex-tui", after)
			},
			pids: []int{10},
			want: []string{idB},
		},
		{
			name: "resumed id but another session was written since",
			setup: func(w *codexWorld, repo, other string) {
				w.procs[10] = codexProc{name: "codex", start: start, argv: []string{"codex", "resume", idB}, cwd: repo}
				w.rollout(idA, repo, "codex-tui", after)
				w.rollout(idB, repo, "codex-tui", before)
			},
			pids: []int{10},
			want: []string{""},
		},
		{
			name: "resumed id whose log is gone",
			setup: func(w *codexWorld, repo, other string) {
				w.procs[10] = codexProc{name: "codex", start: start, argv: []string{"codex", "resume", idB}, cwd: repo}
				w.rollout(idA, other, "codex-tui", before)
			},
			pids: []int{10},
			want: []string{""},
		},
		{
			name: "cd flag names the session directory",
			setup: func(w *codexWorld, repo, other string) {
				w.procs[10] = codexProc{name: "codex", start: start, argv: []string{"codex", "-C", filepath.Base(other)}, cwd: filepath.Dir(other)}
				w.rollout(idC, other, "codex-tui", after)
			},
			pids: []int{10},
			want: []string{idC},
		},
		{
			name: "absolute cd flag",
			setup: func(w *codexWorld, repo, other string) {
				w.procs[10] = codexProc{name: "codex", start: start, argv: []string{"codex", "--cd", other}, cwd: repo}
				w.rollout(idC, other, "codex-tui", after)
			},
			pids: []int{10},
			want: []string{idC},
		},
		{
			name: "start time unknown",
			setup: func(w *codexWorld, repo, other string) {
				w.procs[10] = codexProc{name: "codex", argv: []string{"codex"}, cwd: repo}
				w.rollout(idA, repo, "codex-tui", after)
			},
			pids: []int{10},
			want: []string{""},
		},
		{
			name: "argv unknown",
			setup: func(w *codexWorld, repo, other string) {
				w.procs[10] = codexProc{name: "codex", start: start, cwd: repo}
				w.rollout(idA, repo, "codex-tui", after)
			},
			pids: []int{10},
			want: []string{""},
		},
		{
			name: "cwd unknown",
			setup: func(w *codexWorld, repo, other string) {
				w.procs[10] = codexProc{name: "codex", start: start, argv: []string{"codex"}}
				w.rollout(idA, repo, "codex-tui", after)
			},
			pids: []int{10},
			want: []string{""},
		},
		{
			name: "process gone",
			setup: func(w *codexWorld, repo, other string) {
				w.rollout(idA, repo, "codex-tui", after)
			},
			pids: []int{10},
			want: []string{""},
		},
		{
			name: "process list unavailable",
			setup: func(w *codexWorld, repo, other string) {
				w.procs[10] = codexProc{name: "codex", start: start, argv: []string{"codex"}, cwd: repo}
				w.rollout(idA, repo, "codex-tui", after)
				w.listOK = false
			},
			pids: []int{10},
			want: []string{""},
		},
		{
			name: "logs that are not session logs are ignored",
			setup: func(w *codexWorld, repo, other string) {
				w.procs[10] = codexProc{name: "codex", start: start, argv: []string{"codex"}, cwd: repo}
				w.rollout(idA, repo, "codex-tui", after)
				w.writeRollout(idB, "not json\n", after)
				w.writeRollout(idC, `{"type":"response_item","payload":{"id":"`+idC+`","cwd":"`+repo+`","originator":"codex-tui"}}`+"\n", after)
				// A log whose first line names another session.
				w.writeRollout("01a2259b-d9b2-7cc3-aa16-82b51180e382", `{"type":"session_meta","payload":{"id":"`+idB+`","cwd":"`+repo+`","originator":"codex-tui"}}`+"\n", after)
			},
			pids: []int{10},
			want: []string{idA},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			w := newCodexWorld(t)
			repo := filepath.Join(t.TempDir(), "repo")
			other := filepath.Join(t.TempDir(), "other")
			for _, dir := range []string{repo, other} {
				if err := os.Mkdir(dir, 0o700); err != nil {
					t.Fatal(err)
				}
			}
			// The logs name the resolved directory, as Codex does.
			repo, other = canonicalDir(repo), canonicalDir(other)
			tt.setup(w, repo, other)
			want := make([]CodexSession, len(tt.want))
			for i, id := range tt.want {
				want[i] = CodexSession{ID: id, Path: w.paths[id]}
			}
			if got := w.detector().MatchCodexSessions(tt.pids); !reflect.DeepEqual(got, want) {
				t.Fatalf("MatchCodexSessions(%v) = %q, want %q", tt.pids, got, want)
			}
		})
	}
}

func TestMatchCodexSessionsWithoutInputs(t *testing.T) {
	t.Parallel()

	w := newCodexWorld(t)
	tests := []struct {
		name string
		d    Detector
		pids []int
	}{
		{name: "no pids", d: w.detector()},
		{name: "no sessions dir", d: Detector{Lookup: w.detector().Lookup}, pids: []int{1}},
		{name: "no lookup", d: Detector{CodexSessionsDir: w.sessions}, pids: []int{1}},
		{name: "no process list", d: Detector{CodexSessionsDir: w.sessions, Lookup: w.detector().Lookup}, pids: []int{1}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := tt.d.MatchCodexSessions(tt.pids)
			if want := make([]CodexSession, len(tt.pids)); !reflect.DeepEqual(got, want) {
				t.Fatalf("MatchCodexSessions(%v) = %q, want no matches", tt.pids, got)
			}
		})
	}
}

func TestMatchCodexSessionsReadsALongFirstLine(t *testing.T) {
	t.Parallel()

	const id = "01a2423f-2208-7472-877b-1133c5b8cdb7"
	w := newCodexWorld(t)
	repo := canonicalDir(t.TempDir())
	start := time.Now().Add(-time.Minute)
	w.procs[10] = codexProc{name: "codex", start: start, argv: []string{"codex"}, cwd: repo}
	// Codex puts the session's base instructions in the first line.
	meta := `{"type":"session_meta","payload":{"base_instructions":"` + strings.Repeat("x", 200<<10) +
		`","id":"` + id + `","cwd":"` + repo + `","originator":"codex-tui"}}` + "\n{}\n"
	w.writeRollout(id, meta, time.Now())

	if got := w.detector().MatchCodexSessions([]int{10}); got[0].ID != id {
		t.Fatalf("MatchCodexSessions() = %q, want %q", got, id)
	}
}

func TestCodexRolloutExists(t *testing.T) {
	t.Parallel()

	const id = "01a2423f-2208-7472-877b-1133c5b8cdb7"
	w := newCodexWorld(t)
	w.rollout(id, "/repo", "codex-tui", time.Now().Add(-48*time.Hour))
	d := w.detector()

	tests := []struct {
		name string
		d    Detector
		id   string
		want bool
	}{
		{name: "old log", d: d, id: id, want: true},
		{name: "missing", d: d, id: "01a23f59-8f15-7651-be38-78a4d87d4b2b"},
		{name: "invalid id", d: d, id: "../x"},
		{name: "no sessions dir", d: Detector{}, id: id},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := tt.d.CodexRolloutExists(tt.id); got != tt.want {
				t.Fatalf("CodexRolloutExists(%q) = %v, want %v", tt.id, got, tt.want)
			}
		})
	}
}

func TestCanonicalDir(t *testing.T) {
	t.Parallel()

	real := t.TempDir()
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	if got, want := canonicalDir(link), canonicalDir(real); got != want {
		t.Fatalf("canonicalDir(symlink) = %q, want %q", got, want)
	}
	if got := canonicalDir("/no/such/dir/../x"); got != "/no/such/x" {
		t.Fatalf("canonicalDir(missing) = %q, want the cleaned path", got)
	}
	if got := canonicalDir(""); got != "" {
		t.Fatalf("canonicalDir(\"\") = %q, want empty", got)
	}
}

func TestListProcessesFindsThisProcess(t *testing.T) {
	t.Parallel()

	procs, ok := ListProcesses()
	if !ok {
		t.Fatal("ListProcesses() failed")
	}
	for _, p := range procs {
		if p.PID == os.Getpid() {
			return
		}
	}
	t.Fatalf("ListProcesses() has no entry for this process (pid %d) among %d", os.Getpid(), len(procs))
}
