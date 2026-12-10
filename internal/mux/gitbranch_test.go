package mux

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestGitBranch(t *testing.T) {
	t.Parallel()

	t.Run("empty dir", func(t *testing.T) {
		if got := GitBranch(""); got != "" {
			t.Errorf("GitBranch(\"\") = %q, want \"\"", got)
		}
	})

	t.Run("nonexistent dir", func(t *testing.T) {
		if got := GitBranch("/nonexistent-path-xyz"); got != "" {
			t.Errorf("GitBranch(nonexistent) = %q, want \"\"", got)
		}
	})

	t.Run("not a git repo", func(t *testing.T) {
		dir := t.TempDir()
		if got := GitBranch(dir); got != "" {
			t.Errorf("GitBranch(non-repo) = %q, want \"\"", got)
		}
	})

	t.Run("git repo returns branch", func(t *testing.T) {
		dir := t.TempDir()

		// Disable git auto-maintenance so commit does not leave a background
		// helper touching the temp repo while t.TempDir() cleanup runs.
		run := func(args ...string) {
			t.Helper()
			cmd := exec.Command(args[0], args[1:]...)
			cmd.Dir = dir
			cmd.Env = append(os.Environ(),
				"GIT_AUTHOR_NAME=test",
				"GIT_AUTHOR_EMAIL=test@test.com",
				"GIT_COMMITTER_NAME=test",
				"GIT_COMMITTER_EMAIL=test@test.com",
				"GIT_CONFIG_COUNT=2",
				"GIT_CONFIG_KEY_0=maintenance.auto",
				"GIT_CONFIG_VALUE_0=false",
				"GIT_CONFIG_KEY_1=gc.auto",
				"GIT_CONFIG_VALUE_1=0",
			)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("%v failed: %v\n%s", args, err, out)
			}
		}

		run("git", "init", "-b", "test-branch")
		if err := os.WriteFile(filepath.Join(dir, "file.txt"), []byte("hi"), 0644); err != nil {
			t.Fatalf("write file.txt: %v", err)
		}
		run("git", "add", ".")
		run("git", "commit", "-m", "init")

		// The limit is generous: this checks the branch, and a loaded machine
		// can take longer than the production 200ms just to start git.
		got := gitBranchWithin(30*time.Second, dir)
		if got != "test-branch" {
			t.Errorf("gitBranchWithin() = %q, want %q", got, "test-branch")
		}

		// A git that outlives the timeout is killed and reports no branch.
		if got := gitBranchWithin(time.Nanosecond, dir); got != "" {
			t.Errorf("gitBranchWithin(1ns) = %q, want \"\" after the timeout", got)
		}
	})
}
