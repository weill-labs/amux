package agentsession

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestClaudeLaunchFlags(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		argv      []string
		wantFlags []string
		wantOK    bool
	}{
		{
			name:      "native binary with resume",
			argv:      []string{"claude", "--dangerously-skip-permissions", "--resume", "d3d9ce27-8150-4994-af0e-5dff1d2e150d"},
			wantFlags: []string{"--dangerously-skip-permissions"},
			wantOK:    true,
		},
		{
			name:      "continue and model",
			argv:      []string{"/Users/me/.local/bin/claude", "--model", "opus", "--continue"},
			wantFlags: []string{"--model", "opus"},
			wantOK:    true,
		},
		{
			name:      "prompt arguments are dropped",
			argv:      []string{"claude", "--model=sonnet", "fix the flaky test", "--verbose", "now"},
			wantFlags: []string{"--model=sonnet", "--verbose"},
			wantOK:    true,
		},
		{
			name:      "everything after -- is the prompt",
			argv:      []string{"claude", "--verbose", "--", "--model", "x"},
			wantFlags: []string{"--verbose"},
			wantOK:    true,
		},
		{
			name:      "variadic flag keeps its values",
			argv:      []string{"claude", "--add-dir", "/a", "/b", "--permission-mode", "plan"},
			wantFlags: []string{"--add-dir", "/a", "/b", "--permission-mode", "plan"},
			wantOK:    true,
		},
		{
			name:      "short resume with an id and session flags",
			argv:      []string{"claude", "-r", "abc", "--session-id", "123", "--fork-session", "--worktree", "feature", "--ide"},
			wantFlags: []string{"--ide"},
			wantOK:    true,
		},
		{
			name:      "resume without a value",
			argv:      []string{"claude", "--resume", "--verbose"},
			wantFlags: []string{"--verbose"},
			wantOK:    true,
		},
		{
			name:      "unknown flags are dropped",
			argv:      []string{"claude", "--future-flag", "--verbose"},
			wantFlags: []string{"--verbose"},
			wantOK:    true,
		},
		{
			name:      "a kept flag missing its value at the end",
			argv:      []string{"claude", "--model"},
			wantFlags: []string{"--model"},
			wantOK:    true,
		},
		{
			name:      "optional value flag without a value",
			argv:      []string{"claude", "--debug", "--verbose"},
			wantFlags: []string{"--debug", "--verbose"},
			wantOK:    true,
		},
		{
			name:      "lone dash is a prompt argument",
			argv:      []string{"claude", "-", "--verbose"},
			wantFlags: []string{"--verbose"},
			wantOK:    true,
		},
		{
			name:      "script run by an interpreter",
			argv:      []string{"/bin/bash", "/tmp/bin/claude", "--dangerously-skip-permissions"},
			wantFlags: []string{"--dangerously-skip-permissions"},
			wantOK:    true,
		},
		{
			name:      "npm install run by node",
			argv:      []string{"node", "/usr/lib/node_modules/@anthropic-ai/claude-code/cli.js", "--model", "opus"},
			wantFlags: []string{"--model", "opus"},
			wantOK:    true,
		},
		{
			name:   "print mode is not resumable",
			argv:   []string{"claude", "-p", "summarize"},
			wantOK: false,
		},
		{
			name:   "unrecognized program",
			argv:   []string{"node", "agent.js", "--model", "opus"},
			wantOK: true,
		},
		{
			name:   "no arguments",
			wantOK: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			flags, ok := ClaudeLaunchFlags(tt.argv)
			if ok != tt.wantOK || !slices.Equal(flags, tt.wantFlags) {
				t.Fatalf("ClaudeLaunchFlags(%q) = %q, %v, want %q, %v", tt.argv, flags, ok, tt.wantFlags, tt.wantOK)
			}
		})
	}
}

func TestValidSessionID(t *testing.T) {
	t.Parallel()

	tests := []struct {
		id   string
		want bool
	}{
		{id: "e30397f9-656d-4f79-b56d-69e92f6672b7", want: true},
		{id: "ABCDEF-0123", want: true},
		{id: "", want: false},
		{id: "../etc", want: false},
		{id: "abc*", want: false},
		{id: "abc; rm -rf ~", want: false},
		{id: "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef0", want: false},
	}
	for _, tt := range tests {
		if got := ValidSessionID(tt.id); got != tt.want {
			t.Errorf("ValidSessionID(%q) = %v, want %v", tt.id, got, tt.want)
		}
	}
}

func TestClaudeTranscriptExists(t *testing.T) {
	t.Parallel()

	const id = "e30397f9-656d-4f79-b56d-69e92f6672b7"
	configDir := t.TempDir()
	project := filepath.Join(configDir, "projects", "-Users-me-repo")
	if err := os.MkdirAll(project, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(project, id+".jsonl"), []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(project, "deadbeef.jsonl"), 0o700); err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name      string
		configDir string
		id        string
		want      bool
	}{
		{name: "transcript present", configDir: configDir, id: id, want: true},
		{name: "transcript gone", configDir: configDir, id: "11111111-2222-3333-4444-555555555555", want: false},
		{name: "a directory is not a transcript", configDir: configDir, id: "deadbeef", want: false},
		{name: "invalid id", configDir: configDir, id: "*", want: false},
		{name: "no config dir", id: id, want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			d := Detector{ClaudeConfigDir: tt.configDir}
			if got := d.ClaudeTranscriptExists(tt.id); got != tt.want {
				t.Fatalf("ClaudeTranscriptExists(%q) = %v, want %v", tt.id, got, tt.want)
			}
		})
	}
}

func TestParseProcArgs2(t *testing.T) {
	t.Parallel()

	buf := func(argc byte, rest string) []byte { return append([]byte{argc, 0, 0, 0}, rest...) }
	tests := []struct {
		name   string
		raw    []byte
		want   []string
		wantOK bool
	}{
		{
			name:   "args after padded exec path",
			raw:    buf(3, "/usr/local/bin/claude\x00\x00\x00\x00claude\x00--model\x00opus\x00HOME=/Users/me\x00"),
			want:   []string{"claude", "--model", "opus"},
			wantOK: true,
		},
		{name: "too short", raw: []byte{1, 0}},
		{name: "zero argc", raw: buf(0, "x\x00")},
		{name: "unterminated exec path", raw: buf(1, "/bin/claude")},
		{name: "fewer args than argc", raw: buf(2, "/bin/claude\x00claude\x00")},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, ok := parseProcArgs2(tt.raw)
			if ok != tt.wantOK || !slices.Equal(got, tt.want) {
				t.Fatalf("parseProcArgs2() = %q, %v, want %q, %v", got, ok, tt.want, tt.wantOK)
			}
		})
	}
}

func TestLookupArgsOfThisProcess(t *testing.T) {
	t.Parallel()

	args, ok := LookupArgs(os.Getpid())
	if !ok || len(args) == 0 || filepath.Base(args[0]) != filepath.Base(os.Args[0]) {
		t.Fatalf("LookupArgs(self) = %q, %v, want argv starting with %q", args, ok, os.Args[0])
	}
	if _, ok := LookupArgs(0); ok {
		t.Fatal("LookupArgs(0) ok, want false")
	}
}
