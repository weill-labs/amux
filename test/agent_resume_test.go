package test

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/weill-labs/amux/internal/checkpoint"
)

const fakeClaudeSessionID = "5b0f3c1e-9d2a-4c55-8e7f-0a1b2c3d4e5f"

// fakeClaudeScript stands in for Claude Code. Each launch appends its
// arguments, cwd and any input lines it reads to $FAKE_CLAUDE_LOG, and
// registers its session in $CLAUDE_CONFIG_DIR/sessions/<pid>.json the way
// Claude Code does, so amux detects it. It then waits at its "prompt".
const fakeClaudeScript = `#!/usr/bin/env bash
{
  echo "launch"
  for a in "$@"; do echo "arg $a"; done
  echo "cwd $PWD"
} >> "$FAKE_CLAUDE_LOG"
id="$FAKE_CLAUDE_SESSION_ID"
prev=""
for a in "$@"; do
  if [ "$prev" = "--resume" ]; then id="$a"; fi
  prev="$a"
done
mkdir -p "$CLAUDE_CONFIG_DIR/sessions"
printf '{"pid":%d,"sessionId":"%s","status":"idle","startedAt":%d000}\n' $$ "$id" "$(date +%s)" \
  > "$CLAUDE_CONFIG_DIR/sessions/$$.json"
echo "ready" >> "$FAKE_CLAUDE_LOG"
while IFS= read -r line; do echo "input $line" >> "$FAKE_CLAUDE_LOG"; done
`

// fakeClaudeLaunch is one recorded launch of the fake claude.
type fakeClaudeLaunch struct {
	args  []string
	cwd   string
	input []string
	ready bool
}

type agentResumeFixture struct {
	h          *ServerHarness
	env        []string
	log        string
	workdir    string
	transcript string
}

// newAgentResumeFixture starts a persistent server whose panes find the
// fake claude on PATH, with a Claude config dir and a transcript for
// fakeClaudeSessionID under the test home. resumeAgents is written to the
// config the recovered server reads.
func newAgentResumeFixture(t *testing.T, resumeAgents string) *agentResumeFixture {
	t.Helper()

	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "claude"), []byte(fakeClaudeScript), 0o755); err != nil {
		t.Fatal(err)
	}
	f := &agentResumeFixture{log: filepath.Join(t.TempDir(), "claude.log"), workdir: t.TempDir()}
	claudeDir := filepath.Join(t.TempDir(), "claude-config")
	f.env = []string{
		"PATH=" + bin + string(os.PathListSeparator) + os.Getenv("PATH"),
		"CLAUDE_CONFIG_DIR=" + claudeDir,
		"FAKE_CLAUDE_LOG=" + f.log,
		"FAKE_CLAUDE_SESSION_ID=" + fakeClaudeSessionID,
	}
	project := filepath.Join(claudeDir, "projects", "-fake-project")
	if err := os.MkdirAll(project, 0o700); err != nil {
		t.Fatal(err)
	}
	f.transcript = filepath.Join(project, fakeClaudeSessionID+".jsonl")
	if err := os.WriteFile(f.transcript, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	f.h = newServerHarnessWithOptions(t, 80, 24, "", false, false, f.env...)
	if resumeAgents != "" {
		configDir := filepath.Join(f.h.home, ".config", "amux")
		if err := os.MkdirAll(configDir, 0o700); err != nil {
			t.Fatal(err)
		}
		config := "[restore]\nresume_agents = " + resumeAgents + "\n"
		if err := os.WriteFile(filepath.Join(configDir, "config.toml"), []byte(config), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return f
}

func (f *agentResumeFixture) launches(t *testing.T) []fakeClaudeLaunch {
	t.Helper()
	data, err := os.ReadFile(f.log)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	var out []fakeClaudeLaunch
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		kind, rest, _ := strings.Cut(line, " ")
		switch {
		case kind == "launch":
			out = append(out, fakeClaudeLaunch{})
		case len(out) == 0:
		case kind == "arg":
			out[len(out)-1].args = append(out[len(out)-1].args, rest)
		case kind == "cwd":
			out[len(out)-1].cwd = rest
		case kind == "ready":
			out[len(out)-1].ready = true
		case kind == "input":
			out[len(out)-1].input = append(out[len(out)-1].input, rest)
		}
	}
	return out
}

// waitLaunches waits until the fake claude has started n times and the
// last launch has registered its session.
func (f *agentResumeFixture) waitLaunches(t *testing.T, n int) []fakeClaudeLaunch {
	t.Helper()
	got, ok := pollFor(15*time.Second, 20*time.Millisecond, func() ([]fakeClaudeLaunch, bool) {
		l := f.launches(t)
		return l, len(l) >= n && l[n-1].ready
	})
	if !ok {
		data, _ := os.ReadFile(f.log)
		t.Fatalf("fake claude did not start %d time(s); log:\n%s", n, data)
	}
	return got
}

// startAgentAndCrash runs the fake claude in pane-1 with a prompt and
// flags, waits for a crash checkpoint that records it, SIGKILLs the server
// and restarts it from that checkpoint. It returns the recovered server.
func (f *agentResumeFixture) startAgentAndCrash(t *testing.T, beforeRestart func()) *ServerHarness {
	t.Helper()
	h := f.h
	h.sendKeys("pane-1", "cd "+f.workdir+" && claude --dangerously-skip-permissions --model opus 'fix the bug'", "Enter")
	f.waitLaunches(t, 1)

	// The checkpoint written when the pane went busy can predate the fake's
	// session file. A layout change now writes one that must record it;
	// the wait below only sees writes that bump the layout generation.
	gen := h.generation()
	h.runCmd("rename-window", "agent")
	h.waitLayout(gen)

	waitForCrashCheckpointMatch(t, h, 0, crashCheckpointTestTimeout, "checkpoint recording the claude session", func(cp checkpoint.CrashCheckpoint) bool {
		for _, ps := range cp.PaneStates {
			if ps.Meta.Name == "pane-1" && ps.Agent != nil && ps.Agent.SessionID == fakeClaudeSessionID {
				return true
			}
		}
		return false
	})

	if h.client != nil {
		h.client.close()
		h.client = nil
	}
	if err := h.signalServer(syscall.SIGKILL); err != nil {
		t.Fatalf("SIGKILL server: %v", err)
	}
	if !h.waitForSignaledServerExit(5 * time.Second) {
		t.Fatal("server did not exit after SIGKILL")
	}
	if beforeRestart != nil {
		beforeRestart()
	}
	return startServerForSession(t, h.session, h.home, f.env...)
}

func (f *agentResumeFixture) serverLog() string {
	return filepath.Join(testLogDir(f.h.home), f.h.session+".log")
}

func realPath(t *testing.T, p string) string {
	t.Helper()
	r, err := filepath.EvalSymlinks(p)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// After a crash, a pane that was running Claude Code starts it again with
// its launch flags and --resume <session>, in the same directory, and
// sends it no input. A pane with no agent restores as before.
func TestCrashRecoveryResumesClaudeSession(t *testing.T) {
	t.Parallel()

	f := newAgentResumeFixture(t, "true")
	f.h.splitV() // pane-2 runs no agent

	h2 := f.startAgentAndCrash(t, nil)

	launches := f.waitLaunches(t, 2)
	resumed := launches[1]
	wantArgs := []string{"--dangerously-skip-permissions", "--model", "opus", "--resume", fakeClaudeSessionID}
	if !slices.Equal(resumed.args, wantArgs) {
		t.Errorf("resumed claude args = %q, want %q", resumed.args, wantArgs)
	}
	if got, want := realPath(t, resumed.cwd), realPath(t, f.workdir); got != want {
		t.Errorf("resumed claude cwd = %q, want %q", got, want)
	}

	waitForServerLog(t, f.serverLog(), `"outcome":"started"`, 5*time.Second)
	if got := f.launches(t)[1].input; len(got) != 0 {
		t.Errorf("resumed claude got input %q, want none", got)
	}
	if n := strings.Count(readFile(t, f.serverLog()), `"event":"agent_resume"`); n != 1 {
		t.Errorf("server logged %d agent_resume records, want 1 (pane-2 runs no agent)", n)
	}

	h2.sendKeys("pane-2", "echo PANE2_ALIVE", "Enter")
	h2.waitFor("pane-2", "PANE2_ALIVE")
}

// With [restore] resume_agents = false, recovery leaves a plain shell.
func TestCrashRecoveryLeavesAgentStoppedWhenResumeIsOff(t *testing.T) {
	t.Parallel()

	f := newAgentResumeFixture(t, "false")
	h2 := f.startAgentAndCrash(t, nil)

	waitForServerLog(t, f.serverLog(), `"reason":"disabled by [restore] resume_agents"`, 5*time.Second)
	if n := len(f.launches(t)); n != 1 {
		t.Errorf("fake claude launched %d times, want 1 (no resume)", n)
	}
	h2.sendKeys("pane-1", "echo SHELL_ALIVE", "Enter")
	h2.waitFor("pane-1", "SHELL_ALIVE")
}

// A session whose transcript is gone is not resumed; the reason is logged.
func TestCrashRecoverySkipsAgentWithoutTranscript(t *testing.T) {
	t.Parallel()

	f := newAgentResumeFixture(t, "true")
	h2 := f.startAgentAndCrash(t, func() {
		if err := os.Remove(f.transcript); err != nil {
			t.Fatal(err)
		}
	})

	waitForServerLog(t, f.serverLog(), `"reason":"transcript no longer exists"`, 5*time.Second)
	if n := len(f.launches(t)); n != 1 {
		t.Errorf("fake claude launched %d times, want 1 (no resume)", n)
	}
	h2.sendKeys("pane-1", "echo SHELL_ALIVE", "Enter")
	h2.waitFor("pane-1", "SHELL_ALIVE")
}
