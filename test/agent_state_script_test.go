package test

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestAgentStateScript(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		args       []string
		unsetPane  bool
		amuxExit   int
		wantExit   int
		wantAmux   string
		wantStderr string
	}{
		{
			name:     "sets agent_state on the current pane",
			args:     []string{"working"},
			wantAmux: "meta set 7 agent_state=working agent_state_at=2026-12-07T08:00:00Z",
		},
		{
			name:     "accepts every documented state",
			args:     []string{"waiting"},
			wantAmux: "meta set 7 agent_state=waiting agent_state_at=2026-12-07T08:00:00Z",
		},
		{
			name:      "is a no-op outside an amux pane",
			args:      []string{"idle"},
			unsetPane: true,
		},
		{
			name:     "never fails the agent hook when amux is unreachable",
			args:     []string{"idle"},
			amuxExit: 1,
			wantAmux: "meta set 7 agent_state=idle agent_state_at=2026-12-07T08:00:00Z",
		},
		{
			name:       "rejects an unknown state",
			args:       []string{"sleeping"},
			wantExit:   1,
			wantStderr: "usage: scripts/amux-agent-state.sh <working|idle|waiting|done>",
		},
		{
			name:       "requires a state argument",
			wantExit:   1,
			wantStderr: "usage: scripts/amux-agent-state.sh <working|idle|waiting|done>",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			tempDir := t.TempDir()
			copyIssueMetaFixture(t, tempDir, "scripts/amux-agent-state.sh")
			logPath := filepath.Join(tempDir, "amux.log")
			writeFakeAmuxLogger(t, tempDir, tt.amuxExit)
			writeFakeAgentStateDate(t, tempDir, "2026-12-07T08:00:00Z")

			args := append([]string{filepath.Join(tempDir, "scripts/amux-agent-state.sh")}, tt.args...)
			cmd := exec.Command("bash", args...)
			cmd.Dir = tempDir
			cmd.Stdin = strings.NewReader(`{"hook_event_name":"Stop"}`)
			env := issueMetaScriptEnv(tempDir, "FAKE_AMUX_LOG="+logPath)
			if tt.unsetPane {
				env = withoutEnv(env, "AMUX_PANE")
			}
			cmd.Env = env

			var stderr strings.Builder
			cmd.Stderr = &stderr
			err := cmd.Run()

			gotExit := 0
			var exitErr *exec.ExitError
			if errors.As(err, &exitErr) {
				gotExit = exitErr.ExitCode()
			} else if err != nil {
				t.Fatalf("run script: %v", err)
			}
			if gotExit != tt.wantExit {
				t.Fatalf("exit = %d, want %d\nstderr: %s", gotExit, tt.wantExit, stderr.String())
			}
			if !strings.Contains(stderr.String(), tt.wantStderr) {
				t.Fatalf("stderr = %q, want it to contain %q", stderr.String(), tt.wantStderr)
			}

			gotAmux := ""
			if data, err := os.ReadFile(logPath); err == nil {
				gotAmux = strings.TrimSpace(string(data))
			}
			if gotAmux != tt.wantAmux {
				t.Fatalf("amux invocation = %q, want %q", gotAmux, tt.wantAmux)
			}
		})
	}
}

func writeFakeAmuxLogger(t *testing.T, dir string, exitCode int) {
	t.Helper()

	script := `#!/bin/sh
printf '%s' "$1" >"$FAKE_AMUX_LOG"
shift
for arg in "$@"; do
    printf ' %s' "$arg" >>"$FAKE_AMUX_LOG"
done
printf '\n' >>"$FAKE_AMUX_LOG"
exit ` + strconv.Itoa(exitCode) + `
`
	if err := os.WriteFile(filepath.Join(dir, "amux"), []byte(script), 0755); err != nil {
		t.Fatalf("write fake amux: %v", err)
	}
}

func writeFakeAgentStateDate(t *testing.T, dir, now string) {
	t.Helper()

	script := "#!/bin/sh\nprintf '%s\\n' '" + now + "'\n"
	if err := os.WriteFile(filepath.Join(dir, "date"), []byte(script), 0755); err != nil {
		t.Fatalf("write fake date: %v", err)
	}
}

func withoutEnv(env []string, key string) []string {
	out := make([]string, 0, len(env))
	for _, kv := range env {
		if !strings.HasPrefix(kv, key+"=") {
			out = append(out, kv)
		}
	}
	return out
}
