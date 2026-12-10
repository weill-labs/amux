package test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// scripts/lint-globals.sh rejects new mutable package-level vars. A `var`
// declared inside a function is a local, not a package-level test seam.
func TestLintGlobalsScriptStagedMode(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		source   string
		wantFail bool
	}{
		{
			name:   "function-local var is allowed",
			source: "package p\n\nfunc f() int {\n\tvar n int\n\treturn n\n}\n",
		},
		{
			name:     "package-level var is rejected",
			source:   "package p\n\nvar seam func() int\n",
			wantFail: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			dir := t.TempDir()
			script := copyIssueMetaFixture(t, dir, "scripts/lint-globals.sh")
			env := issueMetaScriptEnv(dir, "STAGED_ONLY=1",
				"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com",
				"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com")
			for _, args := range [][]string{{"init", "-q"}} {
				cmd := exec.Command("git", args...)
				cmd.Dir = dir
				cmd.Env = env
				if out, err := cmd.CombinedOutput(); err != nil {
					t.Fatalf("git %v: %v\n%s", args, err, out)
				}
			}
			if err := os.WriteFile(filepath.Join(dir, "p.go"), []byte(tt.source), 0o644); err != nil {
				t.Fatal(err)
			}
			add := exec.Command("git", "add", "p.go")
			add.Dir = dir
			add.Env = env
			if out, err := add.CombinedOutput(); err != nil {
				t.Fatalf("git add: %v\n%s", err, out)
			}

			cmd := exec.Command("bash", script)
			cmd.Dir = dir
			cmd.Env = env
			out, err := cmd.CombinedOutput()
			if gotFail := err != nil; gotFail != tt.wantFail {
				t.Fatalf("failed = %v, want %v\n%s", gotFail, tt.wantFail, out)
			}
			if tt.wantFail && !strings.Contains(string(out), "var seam") {
				t.Fatalf("output = %q, want the offending declaration", out)
			}
		})
	}
}
