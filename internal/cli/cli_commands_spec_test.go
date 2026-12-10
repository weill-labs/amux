package cli

import (
	"reflect"
	"testing"
)

func TestSessionCommandSpecHandler(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		spec       sessionCommandSpec
		args       []string
		wantExit   int
		wantStderr string
		wantCalls  []cliCall
	}{
		{
			name:      "forwards all args",
			spec:      sessionCommandSpec{usage: "usage: amux demo"},
			args:      []string{"a", "b"},
			wantCalls: []cliCall{{kind: "server-command", session: "s", cmd: "demo", args: []string{"a", "b"}}},
		},
		{
			name:      "forwards no args",
			spec:      sessionCommandSpec{usage: "usage: amux demo", forward: forwardNoArgs},
			args:      []string{"ignored"},
			wantCalls: []cliCall{{kind: "server-command", session: "s", cmd: "demo"}},
		},
		{
			name:      "forwards only the first arg",
			spec:      sessionCommandSpec{usage: "usage: amux demo <x>", minArgs: 1, forward: forwardFirstArg},
			args:      []string{"one", "two"},
			wantCalls: []cliCall{{kind: "server-command", session: "s", cmd: "demo", args: []string{"one"}}},
		},
		{
			name:       "too few args prints usage",
			spec:       sessionCommandSpec{usage: "usage: amux demo <x> <y>", minArgs: 2},
			args:       []string{"one"},
			wantExit:   1,
			wantStderr: "usage: amux demo <x> <y>\n",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			h := newCLIRuntimeHarness()
			inv := invocation{runtime: h.runtime(), sessionName: "s"}
			if got := tt.spec.handler("demo")(inv, tt.args); got != tt.wantExit {
				t.Fatalf("exit = %d, want %d", got, tt.wantExit)
			}
			if got := h.stderr.String(); got != tt.wantStderr {
				t.Fatalf("stderr = %q, want %q", got, tt.wantStderr)
			}
			if !reflect.DeepEqual(h.calls, tt.wantCalls) {
				t.Fatalf("calls = %#v, want %#v", h.calls, tt.wantCalls)
			}
		})
	}
}

func TestCommandUsage(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		command string
		want    string
		wantOK  bool
	}{
		{name: "from the spec table", command: "reset", want: "usage: amux reset <pane>", wantOK: true},
		{name: "from the help map", command: "swap", want: swapUsage, wantOK: true},
		{name: "unknown command", command: "nope"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got, ok := commandUsage(tt.command)
			if got != tt.want || ok != tt.wantOK {
				t.Fatalf("commandUsage(%q) = (%q, %v), want (%q, %v)", tt.command, got, ok, tt.want, tt.wantOK)
			}
		})
	}
}
