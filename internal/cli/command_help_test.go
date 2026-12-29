package cli

import (
	"reflect"
	"regexp"
	"strings"
	"testing"
)

// TestEveryCommandPrintsHelpWithoutRunning covers the whole command registry,
// so a command added without usage text fails here.
func TestEveryCommandPrintsHelpWithoutRunning(t *testing.T) {
	t.Parallel()

	for name := range commands {
		if strings.HasPrefix(name, "_") {
			continue // internal
		}
		for _, flag := range []string{"--help", "-h"} {
			t.Run(name+" "+flag, func(t *testing.T) {
				t.Parallel()
				h := newCLIRuntimeHarness()
				if exit := RunWithRuntime([]string{name, flag}, h.runtime()); exit != 0 {
					t.Errorf("exit = %d, want 0 (stderr %q)", exit, h.stderr.String())
				}
				if len(h.calls) != 0 {
					t.Errorf("ran the command: %#v", h.calls)
				}
				usageLine := regexp.MustCompile(`^usage: amux (\[-s session\] )?` + regexp.QuoteMeta(name) + `( |\n)`)
				if got := h.stdout.String(); !usageLine.MatchString(got) {
					t.Errorf("stdout = %q, want a usage line for %s", got, name)
				}
			})
		}
	}
}

func TestHelpFlagAfterOtherArguments(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		args       []string
		wantExit   int
		wantStdout string
		wantStderr string
		wantCalls  []cliCall
	}{
		{name: "reload-server takes no arguments", args: []string{"reload-server", "now", "--help"}, wantStdout: "usage: amux reload-server\n"},
		{name: "install-terminfo takes no arguments", args: []string{"install-terminfo", "x", "-h"}, wantStdout: "usage: amux install-terminfo\n"},
		{name: "undo takes no arguments", args: []string{"undo", "x", "--help"}, wantStdout: "usage: amux undo\n"},
		{
			name:      "send-keys sends a literal -h",
			args:      []string{"-s", "work", "send-keys", "pane-1", "ls", "-h"},
			wantCalls: []cliCall{{kind: "server-command", session: "work", cmd: "send-keys", args: []string{"pane-1", "ls", "-h"}}},
		},
		{
			name:      "broadcast sends a literal --help",
			args:      []string{"-s", "work", "broadcast", "--panes", "1,2", "ls", "--help"},
			wantCalls: []cliCall{{kind: "server-command", session: "work", cmd: "broadcast", args: []string{"--panes", "1,2", "ls", "--help"}}},
		},
		{name: "unknown command", args: []string{"no-such-command", "--help"}, wantExit: 1, wantStderr: "amux: unknown command \"no-such-command\"\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			h := newCLIRuntimeHarness()
			if exit := RunWithRuntime(tt.args, h.runtime()); exit != tt.wantExit {
				t.Errorf("exit = %d, want %d", exit, tt.wantExit)
			}
			if got := h.stdout.String(); got != tt.wantStdout {
				t.Errorf("stdout = %q, want %q", got, tt.wantStdout)
			}
			if got := h.stderr.String(); got != tt.wantStderr {
				t.Errorf("stderr = %q, want %q", got, tt.wantStderr)
			}
			if !reflect.DeepEqual(h.calls, tt.wantCalls) {
				t.Errorf("calls = %#v, want %#v", h.calls, tt.wantCalls)
			}
		})
	}
}

func TestHelpNeverRunsACommandWithoutUsage(t *testing.T) {
	t.Parallel()

	h := newCLIRuntimeHarness()
	inv := invocation{runtime: h.runtime(), sessionName: "s"}
	ran := false
	handler := func(invocation, []string) int {
		ran = true
		return 0
	}
	if exit := inv.runHandler(handler, []string{"undocumented", "--help"}); exit != 1 || ran {
		t.Fatalf("exit = %d, ran = %t; want exit 1 without running the command", exit, ran)
	}
	if got, want := h.stderr.String(), "amux undocumented: no help available\n"; got != want {
		t.Fatalf("stderr = %q, want %q", got, want)
	}
}
