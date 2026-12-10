package test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/weill-labs/amux/internal/testenv"
)

func TestPrePushHookWarnsWhenOriginMainDiffersFromGitHubMain(t *testing.T) {
	t.Parallel()

	tempDir := t.TempDir()
	copyIssueMetaFixture(t, tempDir, ".githooks/pre-push")
	checksPath := filepath.Join(tempDir, "scripts/pre-push-checks.sh")
	ghPath := filepath.Join(tempDir, "gh")

	if err := os.MkdirAll(filepath.Dir(checksPath), 0755); err != nil {
		t.Fatalf("mkdir scripts dir: %v", err)
	}
	if err := os.WriteFile(checksPath, []byte("#!/bin/sh\nexit 0\n"), 0755); err != nil {
		t.Fatalf("write fake pre-push checks script: %v", err)
	}
	if err := os.WriteFile(ghPath, []byte(`#!/bin/sh
printf '%s\n' "$FAKE_GITHUB_MAIN_SHA"
`), 0755); err != nil {
		t.Fatalf("write fake gh: %v", err)
	}

	initRepo := exec.Command("git", "init", "-q")
	initRepo.Dir = tempDir
	if out, err := initRepo.CombinedOutput(); err != nil {
		t.Fatalf("git init temp repo: %v\n%s", err, out)
	}

	writeTrackedFile(t, tempDir, "README.md", "one\n")
	firstSHA := commitAll(t, tempDir, "first")
	writeTrackedFile(t, tempDir, "README.md", "two\n")
	secondSHA := commitAll(t, tempDir, "second")

	updateRef := exec.Command("git", "update-ref", "refs/remotes/origin/main", firstSHA)
	updateRef.Dir = tempDir
	if out, err := updateRef.CombinedOutput(); err != nil {
		t.Fatalf("git update-ref origin/main: %v\n%s", err, out)
	}

	cmd := exec.Command("bash", filepath.Join(tempDir, ".githooks/pre-push"), "origin", "git@github.com:weill-labs/amux.git")
	cmd.Dir = tempDir
	cmd.Env = issueMetaScriptEnv(
		tempDir,
		"FAKE_GITHUB_MAIN_SHA="+secondSHA,
	)
	cmd.Stdin = strings.NewReader("refs/heads/pr-537 1111111111111111111111111111111111111111 refs/heads/pr-537 2222222222222222222222222222222222222222\n")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("expected success: %v\n%s", err, out)
	}

	if !strings.Contains(string(out), "WARNING: local origin/main") {
		t.Fatalf("expected drift warning in output:\n%s", out)
	}
	if !strings.Contains(string(out), firstSHA[:12]) || !strings.Contains(string(out), secondSHA[:12]) {
		t.Fatalf("warning missing short SHAs:\n%s", out)
	}
	if !strings.Contains(string(out), "git fetch git@github.com:weill-labs/amux.git main:refs/remotes/origin/main") {
		t.Fatalf("warning missing GitHub fetch guidance:\n%s", out)
	}
}

func issueMetaScriptEnv(tempDir string, extra ...string) []string {
	env := append([]string{}, hermeticMainEnv()...)
	env = testenv.UpsertEnv(env, "PATH", tempDir+string(os.PathListSeparator)+testenv.EnvValue(env, "PATH"))
	env = testenv.UpsertEnv(env, "GOCACHE", childGoCachePath(tempDir))
	env = testenv.UpsertEnv(env, "AMUX_PANE", "7")
	env = testenv.UpsertEnv(env, "AMUX_SESSION", "test-session")
	return append(env, extra...)
}

func writeTrackedFile(t *testing.T, repoDir, relPath, contents string) {
	t.Helper()

	path := filepath.Join(repoDir, relPath)
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatalf("mkdir %s: %v", relPath, err)
	}
	if err := os.WriteFile(path, []byte(contents), 0644); err != nil {
		t.Fatalf("write %s: %v", relPath, err)
	}
}

func commitAll(t *testing.T, repoDir, message string) string {
	t.Helper()

	add := exec.Command("git", "add", ".")
	add.Dir = repoDir
	if out, err := add.CombinedOutput(); err != nil {
		t.Fatalf("git add .: %v\n%s", err, out)
	}

	commit := exec.Command(
		"git",
		"-c", "user.name=amux-tests",
		"-c", "user.email=amux-tests@example.com",
		"commit",
		"-q",
		"-m",
		message,
	)
	commit.Dir = repoDir
	if out, err := commit.CombinedOutput(); err != nil {
		t.Fatalf("git commit %q: %v\n%s", message, err, out)
	}

	revParse := exec.Command("git", "rev-parse", "HEAD")
	revParse.Dir = repoDir
	out, err := revParse.CombinedOutput()
	if err != nil {
		t.Fatalf("git rev-parse HEAD: %v\n%s", err, out)
	}
	return strings.TrimSpace(string(out))
}

func copyIssueMetaFixture(t *testing.T, root, relPath string) string {
	t.Helper()

	src := repoPath(t, relPath)

	data, err := os.ReadFile(src)
	if err != nil {
		t.Fatalf("read fixture %s: %v", relPath, err)
	}
	info, err := os.Stat(src)
	if err != nil {
		t.Fatalf("stat fixture %s: %v", relPath, err)
	}

	dst := filepath.Join(root, relPath)
	if err := os.MkdirAll(filepath.Dir(dst), 0755); err != nil {
		t.Fatalf("mkdir fixture dir for %s: %v", relPath, err)
	}
	if err := os.WriteFile(dst, data, info.Mode()); err != nil {
		t.Fatalf("write fixture %s: %v", relPath, err)
	}
	return dst
}

// Git exports repo-local variables such as GIT_DIR and GIT_INDEX_FILE to
// hooks. The pre-push hook runs the unit tests, and tests that shell out
// to `git -C <tempdir> ...` would otherwise operate on the real repository.
func TestPrePushHookScrubsGitLocalEnvBeforeRunningTests(t *testing.T) {
	t.Parallel()

	tempDir := t.TempDir()
	copyIssueMetaFixture(t, tempDir, ".githooks/pre-push")
	envLogPath := filepath.Join(tempDir, "coverage-env.log")
	checksPath := filepath.Join(tempDir, "scripts/pre-push-checks.sh")

	if err := os.MkdirAll(filepath.Dir(checksPath), 0755); err != nil {
		t.Fatalf("mkdir scripts dir: %v", err)
	}
	if err := os.WriteFile(checksPath, []byte(`#!/bin/sh
env | grep -E '^(GIT_DIR|GIT_INDEX_FILE|GIT_WORK_TREE|GIT_PREFIX)=' >"$FAKE_ENV_LOG" || true
`), 0755); err != nil {
		t.Fatalf("write fake pre-push checks script: %v", err)
	}

	initRepo := exec.Command("git", "init", "-q")
	initRepo.Dir = tempDir
	initRepo.Env = issueMetaScriptEnv(tempDir)
	if out, err := initRepo.CombinedOutput(); err != nil {
		t.Fatalf("git init temp repo: %v\n%s", err, out)
	}

	gitDir := filepath.Join(tempDir, ".git")
	cmd := exec.Command("bash", filepath.Join(tempDir, ".githooks/pre-push"), "origin", "git@github.com:weill-labs/amux.git")
	cmd.Dir = tempDir
	cmd.Env = issueMetaScriptEnv(tempDir,
		"FAKE_ENV_LOG="+envLogPath,
		"GIT_DIR="+gitDir,
		"GIT_INDEX_FILE="+filepath.Join(gitDir, "index"),
		"GIT_WORK_TREE="+tempDir,
		"GIT_PREFIX=",
	)
	cmd.Stdin = strings.NewReader("refs/heads/pr-1 1111111111111111111111111111111111111111 refs/heads/pr-1 2222222222222222222222222222222222222222\n")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("expected success: %v\n%s", err, out)
	}

	if got := readTrimmedFile(t, envLogPath); got != "" {
		t.Fatalf("pre-push-checks.sh inherited git repo env:\n%s", got)
	}
}
func readTrimmedFile(t *testing.T, path string) string {
	t.Helper()

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return strings.TrimSpace(string(data))
}

// scripts/pre-push-checks.sh is the fast gate: build, vet, then unit tests
// with a warn-only diff-coverage report. Any failing step stops the push.
func TestPrePushChecksScript(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		failStep  string // "build", "vet" or "diff"; "" means all pass
		wantSteps string
		wantFail  bool
	}{
		{name: "all checks pass", wantSteps: "build vet diff:--unit-only --warn-only"},
		{name: "build failure stops before vet", failStep: "build", wantSteps: "build", wantFail: true},
		{name: "vet failure stops before tests", failStep: "vet", wantSteps: "build vet", wantFail: true},
		{name: "failing unit tests block", failStep: "diff", wantSteps: "build vet diff:--unit-only --warn-only", wantFail: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			tempDir := t.TempDir()
			copyIssueMetaFixture(t, tempDir, "scripts/pre-push-checks.sh")
			stepsLog := filepath.Join(tempDir, "steps.log")
			writeExecutableScript(t, filepath.Join(tempDir, "go"),
				"#!/bin/sh\nprintf '%s ' \"$1\" >> \"$STEPS_LOG\"\n[ \"$1\" = \"$FAIL_STEP\" ] && exit 1\nexit 0\n")
			writeExecutableScript(t, filepath.Join(tempDir, "scripts", "check-diff-coverage.sh"),
				"#!/bin/sh\nprintf 'diff:%s' \"$*\" >> \"$STEPS_LOG\"\n[ \"$FAIL_STEP\" = diff ] && exit 1\nexit 0\n")

			cmd := exec.Command("bash", filepath.Join(tempDir, "scripts/pre-push-checks.sh"))
			cmd.Dir = tempDir
			cmd.Env = issueMetaScriptEnv(tempDir, "STEPS_LOG="+stepsLog, "FAIL_STEP="+tt.failStep)
			out, err := cmd.CombinedOutput()
			if gotFail := err != nil; gotFail != tt.wantFail {
				t.Fatalf("failed = %v, want %v\n%s", gotFail, tt.wantFail, out)
			}
			if got := readTrimmedFile(t, stepsLog); got != tt.wantSteps {
				t.Errorf("steps = %q, want %q", got, tt.wantSteps)
			}
		})
	}
}

func TestPrePushHookFailsWhenChecksFail(t *testing.T) {
	t.Parallel()

	tempDir := t.TempDir()
	copyIssueMetaFixture(t, tempDir, ".githooks/pre-push")
	writeExecutableScript(t, filepath.Join(tempDir, "scripts", "pre-push-checks.sh"), "#!/bin/sh\nexit 1\n")
	initRepo := exec.Command("git", "init", "-q")
	initRepo.Dir = tempDir
	initRepo.Env = issueMetaScriptEnv(tempDir)
	if out, err := initRepo.CombinedOutput(); err != nil {
		t.Fatalf("git init temp repo: %v\n%s", err, out)
	}

	cmd := exec.Command("bash", filepath.Join(tempDir, ".githooks/pre-push"), "origin", "git@github.com:weill-labs/amux.git")
	cmd.Dir = tempDir
	cmd.Env = issueMetaScriptEnv(tempDir)
	cmd.Stdin = strings.NewReader("refs/heads/main 1111111111111111111111111111111111111111 refs/heads/main 2222222222222222222222222222222222222222\n")
	out, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatalf("expected the hook to fail when pre-push checks fail:\n%s", out)
	}
	if !strings.Contains(string(out), "ERROR: pre-push checks failed") {
		t.Fatalf("output = %q, want the pre-push checks error", out)
	}
}
