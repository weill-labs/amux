package test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const amuxListJSONForHook = `[{"pane_id":2,"name":"pane-2"},{"pane_id":3,"name":"reviewer"}]`

// The opt-in Claude Code SessionStart hook shipped with the amux guide names
// the session after its pane and tells Claude it is in amux.
func TestClaudeSessionStartHook(t *testing.T) {
	t.Parallel()

	bashPath, err := exec.LookPath("bash")
	if err != nil {
		t.Fatalf("bash is required: %v", err)
	}
	jqPath, err := exec.LookPath("jq")
	if err != nil {
		t.Fatalf("jq is required: %v", err)
	}
	catPath, err := exec.LookPath("cat")
	if err != nil {
		t.Fatalf("cat is required: %v", err)
	}

	const hint = `You are running inside amux session amux-dev, `
	tests := []struct {
		name    string
		session string
		pane    string
		input   string
		listOK  bool
		noJQ    bool
		want    string // hook stdout, trimmed; "" means no output
	}{
		{
			name:  "outside amux",
			input: `{"source":"startup"}`,
			want:  "",
		},
		{
			name:    "session without pane",
			session: "amux-dev",
			input:   `{"source":"startup"}`,
			want:    "",
		},
		{
			name:  "pane without session",
			pane:  "3",
			input: `{"source":"startup"}`,
			want:  "",
		},
		{
			name:    "startup names the session after the pane",
			session: "amux-dev",
			pane:    "3",
			input:   `{"source":"startup"}`,
			listOK:  true,
			want:    `title=amux-dev/reviewer ctx=` + hint + `pane reviewer (pane ID 3).`,
		},
		{
			name:    "resume keeps a user-chosen title",
			session: "amux-dev",
			pane:    "3",
			input:   `{"source":"resume","session_title":"my-refactor"}`,
			listOK:  true,
			want:    `title= ctx=` + hint + `pane reviewer (pane ID 3).`,
		},
		{
			name:    "resume without a title names the session",
			session: "amux-dev",
			pane:    "2",
			input:   `{"source":"resume"}`,
			listOK:  true,
			want:    `title=amux-dev/pane-2 ctx=` + hint + `pane pane-2 (pane ID 2).`,
		},
		{
			name:    "clear adds context but no title",
			session: "amux-dev",
			pane:    "3",
			input:   `{"source":"clear"}`,
			listOK:  true,
			want:    `title= ctx=` + hint + `pane reviewer (pane ID 3).`,
		},
		{
			name:    "pane name lookup failure falls back to the pane ID",
			session: "amux-dev",
			pane:    "3",
			input:   `{"source":"startup"}`,
			listOK:  false,
			want:    `title=amux-dev/3 ctx=` + hint + `pane ID 3.`,
		},
		{
			name:    "pane missing from amux list falls back to the pane ID",
			session: "amux-dev",
			pane:    "9",
			input:   `{"source":"fork"}`,
			listOK:  true,
			want:    `title=amux-dev/9 ctx=` + hint + `pane ID 9.`,
		},
		{
			name:    "without jq it stays silent",
			session: "amux-dev",
			pane:    "3",
			input:   `{"source":"startup"}`,
			listOK:  true,
			noJQ:    true,
			want:    "",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			bin := t.TempDir()
			mustSymlink(t, catPath, filepath.Join(bin, "cat"))
			if !tt.noJQ {
				mustSymlink(t, jqPath, filepath.Join(bin, "jq"))
			}
			amuxStub := "#!/bin/sh\necho 'amux: no server' >&2\nexit 1\n"
			if tt.listOK {
				amuxStub = "#!/bin/sh\n[ \"$1 $2\" = \"list --json\" ] || exit 1\nprintf '%s\\n' '" + amuxListJSONForHook + "'\n"
			}
			if err := os.WriteFile(filepath.Join(bin, "amux"), []byte(amuxStub), 0o755); err != nil {
				t.Fatal(err)
			}

			cmd := exec.Command(bashPath, repoPath(t, ".agents/skills/amux/hooks/claude-session-start.sh"))
			cmd.Env = []string{"PATH=" + bin}
			if tt.session != "" {
				cmd.Env = append(cmd.Env, "AMUX_SESSION="+tt.session)
			}
			if tt.pane != "" {
				cmd.Env = append(cmd.Env, "AMUX_PANE="+tt.pane)
			}
			cmd.Stdin = strings.NewReader(tt.input)
			out, err := cmd.Output()
			if err != nil {
				t.Fatalf("hook failed: %v\n%s", err, out)
			}
			if got := summarizeHookOutput(t, jqPath, out); got != tt.want {
				t.Fatalf("hook output:\n got %s\nwant %s", got, tt.want)
			}
		})
	}
}

func mustSymlink(t *testing.T, oldname, newname string) {
	t.Helper()
	if err := os.Symlink(oldname, newname); err != nil {
		t.Fatal(err)
	}
}

// summarizeHookOutput reduces the hook's JSON to "title=<sessionTitle>
// ctx=<first sentence of additionalContext>", checking the event name.
func summarizeHookOutput(t *testing.T, jqPath string, out []byte) string {
	t.Helper()
	if strings.TrimSpace(string(out)) == "" {
		return ""
	}
	cmd := exec.Command(jqPath, "-r", `.hookSpecificOutput |
		if .hookEventName != "SessionStart" then error("wrong hookEventName") else . end |
		"title=\(.sessionTitle // "") ctx=\(.additionalContext | split(". ")[0]).\n"`)
	cmd.Stdin = strings.NewReader(string(out))
	summary, err := cmd.Output()
	if err != nil {
		t.Fatalf("hook printed invalid output: %v\n%s", err, out)
	}
	return strings.TrimSpace(string(summary))
}
