package test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// scripts/itest-lock.sh makes the pre-push coverage run take the shared
// integration-test lock, unless its caller already holds it: a nested lockf
// on the same file would wait for its own parent forever.
func TestRunWithItestLock(t *testing.T) {
	t.Parallel()

	bashPath, err := exec.LookPath("bash")
	if err != nil {
		t.Fatalf("bash is required: %v", err)
	}

	tests := []struct {
		name       string
		held       string
		withLockf  bool
		wantLockf  string // args the stub lockf received; "" means not called
		wantOutput string
		wantStderr string
	}{
		{
			name:       "takes the lock and marks it held",
			withLockf:  true,
			wantLockf:  "-k TMP/amux-itest.lock",
			wantOutput: "held=1",
			wantStderr: "Waiting for TMP/amux-itest.lock",
		},
		{
			name:       "skips locking when the caller holds the lock",
			held:       "1",
			withLockf:  true,
			wantOutput: "held=1",
		},
		{
			name:       "runs unlocked with a warning when lockf is missing",
			wantOutput: "held=",
			wantStderr: "warning: lockf not found",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			tmp := t.TempDir()
			binDir := t.TempDir()
			lockfLog := filepath.Join(tmp, "lockf.log")
			if tt.withLockf {
				writeExecutableScript(t, filepath.Join(binDir, "lockf"),
					"#!/bin/sh\necho \"$1 $2\" > \"$LOCKF_LOG\"\nshift 2\nexec \"$@\"\n")
			}

			script := `source "$1"; run_with_itest_lock /bin/sh -c 'echo "held=$AMUX_ITEST_LOCK_HELD"'`
			cmd := exec.Command(bashPath, "-c", script, "bash", repoPath(t, "scripts/itest-lock.sh"))
			// binDir alone on PATH: the real /usr/bin/lockf must not be found.
			cmd.Env = []string{"PATH=" + binDir, "TMPDIR=" + tmp, "LOCKF_LOG=" + lockfLog}
			if tt.held != "" {
				cmd.Env = append(cmd.Env, "AMUX_ITEST_LOCK_HELD="+tt.held)
			}
			var stderr strings.Builder
			cmd.Stderr = &stderr
			out, err := cmd.Output()
			if err != nil {
				t.Fatalf("run_with_itest_lock: %v\nstderr:\n%s", err, stderr.String())
			}

			if got := strings.TrimSpace(string(out)); got != tt.wantOutput {
				t.Errorf("command output = %q, want %q", got, tt.wantOutput)
			}
			gotLockf := ""
			if data, err := os.ReadFile(lockfLog); err == nil {
				gotLockf = strings.ReplaceAll(strings.TrimSpace(string(data)), tmp, "TMP")
			}
			if gotLockf != tt.wantLockf {
				t.Errorf("lockf args = %q, want %q", gotLockf, tt.wantLockf)
			}
			gotStderr := strings.ReplaceAll(stderr.String(), tmp, "TMP")
			if tt.wantStderr == "" && gotStderr != "" {
				t.Errorf("stderr = %q, want none", gotStderr)
			}
			if !strings.Contains(gotStderr, tt.wantStderr) {
				t.Errorf("stderr = %q, want it to contain %q", gotStderr, tt.wantStderr)
			}
		})
	}
}

// scripts/push-main.sh fetches and rebases inside the lock, so a branch that
// fell behind origin/main while waiting for the lock still pushes cleanly.
func TestPushMainRebasesOntoOriginMainInsideLock(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	binDir := t.TempDir()
	lockfLog := filepath.Join(root, "lockf.log")
	writeExecutableScript(t, filepath.Join(binDir, "lockf"),
		"#!/bin/sh\necho \"held=$AMUX_ITEST_LOCK_HELD $*\" > \"$LOCKF_LOG\"\nshift 2\nexec \"$@\"\n")
	env := []string{
		"PATH=" + binDir + ":" + os.Getenv("PATH"),
		"HOME=" + root,
		"TMPDIR=" + root,
		"LOCKF_LOG=" + lockfLog,
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com",
		"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com",
	}
	git := func(dir string, args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		cmd.Env = env
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
		}
		return strings.TrimSpace(string(out))
	}

	origin := filepath.Join(root, "origin.git")
	mine := filepath.Join(root, "mine")
	other := filepath.Join(root, "other")
	git(root, "init", "-q", "--bare", "-b", "main", origin)
	git(root, "clone", "-q", origin, mine)
	git(mine, "commit", "-q", "--allow-empty", "-m", "base")
	git(mine, "push", "-q", "origin", "HEAD:main")
	git(root, "clone", "-q", origin, other)

	// Another agent lands a commit while ours waits for the lock.
	git(mine, "commit", "-q", "--allow-empty", "-m", "mine")
	git(other, "commit", "-q", "--allow-empty", "-m", "other")
	git(other, "push", "-q", "origin", "HEAD:main")

	cmd := exec.Command("bash", repoPath(t, "scripts/push-main.sh"))
	cmd.Dir = mine
	cmd.Env = env
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("push-main.sh: %v\n%s", err, out)
	}

	if got, want := git(origin, "log", "--format=%s", "main"), "mine\nother\nbase"; got != want {
		t.Errorf("origin main log = %q, want %q", got, want)
	}
	data, err := os.ReadFile(lockfLog)
	if err != nil {
		t.Fatalf("lockf was not called: %v", err)
	}
	if got, want := strings.TrimSpace(strings.ReplaceAll(string(data), root, "TMP")), "held=1 -k TMP/amux-itest.lock bash -c"; !strings.HasPrefix(got, want) {
		t.Errorf("lockf call = %q, want prefix %q", got, want)
	}
}
