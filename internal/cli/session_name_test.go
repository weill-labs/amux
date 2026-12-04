package cli

import (
	"strings"
	"testing"
)

func TestValidateSessionName(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		session string
		wantErr string
	}{
		{name: "default", session: DefaultSessionName},
		{name: "hyphens and digits", session: "lab-1610-wide"},
		{name: "underscore", session: "my_session"},
		{name: "inner dot", session: "v1.2"},
		{name: "empty", session: "", wantErr: "must not be empty"},
		{name: "parent traversal", session: "../x/y", wantErr: "must not start with"},
		{name: "embedded traversal", session: "a..b", wantErr: `must not contain ".."`},
		{name: "path separator", session: "a/b", wantErr: "path separators"},
		{name: "backslash", session: `a\b`, wantErr: "path separators"},
		{name: "absolute path", session: "/tmp/x", wantErr: "path separators"},
		{name: "leading dot", session: ".hidden", wantErr: "must not start with"},
		{name: "leading dash", session: "-h", wantErr: "must not start with"},
		{name: "control character", session: "a\nb", wantErr: "control characters"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			err := ValidateSessionName(tt.session)
			if tt.wantErr == "" {
				if err != nil {
					t.Fatalf("ValidateSessionName(%q) = %v, want nil", tt.session, err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("ValidateSessionName(%q) = %v, want error containing %q", tt.session, err, tt.wantErr)
			}
		})
	}
}

func TestRunCLIRejectsInvalidSessionNames(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		args []string
	}{
		{name: "session flag", args: []string{"-s", "../x/y", "list"}},
		{name: "session flag default attach", args: []string{"-s", "../x/y"}},
		{name: "new positional name", args: []string{"-s", "ok", "new", "../x/y"}},
		{name: "server positional name", args: []string{"-s", "ok", "_server", "../x/y"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			h := newCLIRuntimeHarness()
			if exitCode := RunWithRuntime(tt.args, h.runtime()); exitCode != 1 {
				t.Fatalf("RunWithRuntime(%v) exit = %d, want 1", tt.args, exitCode)
			}
			if len(h.calls) != 0 {
				t.Fatalf("calls = %#v, want none", h.calls)
			}
			if got, want := h.stderr.String(), "amux: invalid session name \"../x/y\": must not start with \".\"\n"; got != want {
				t.Fatalf("stderr = %q, want %q", got, want)
			}
		})
	}
}
