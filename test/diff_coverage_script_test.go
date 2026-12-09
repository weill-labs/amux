package test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestCheckDiffCoverageScriptFailsWhenCoverageRunProducesNoProfile(t *testing.T) {
	t.Parallel()

	tempDir := t.TempDir()
	copyIssueMetaFixture(t, tempDir, "scripts/check-diff-coverage.sh")
	writeExecutableScript(t, filepath.Join(tempDir, "scripts", "coverage.sh"), "#!/bin/sh\nexit 3\n")
	writeExecutableScript(t, filepath.Join(tempDir, "git"), `#!/bin/sh
if [ "$1" = "diff" ]; then
    printf 'changed.go\n'
fi
exit 0
`)

	cmd := exec.Command("bash", filepath.Join(tempDir, "scripts/check-diff-coverage.sh"), "--no-fetch", "--target", "70")
	cmd.Dir = tempDir
	cmd.Env = issueMetaScriptEnv(tempDir)
	out, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatalf("expected failure when coverage generation fails without a profile:\n%s", out)
	}
	if got := mustExitError(t, err, out).ExitCode(); got != 3 {
		t.Fatalf("exit code = %d, want 3 (coverage.sh exit status)\n%s", got, out)
	}
	if !strings.Contains(string(out), "coverage generation failed and did not produce merged-coverage.txt") {
		t.Fatalf("output = %q, want missing-profile error", out)
	}
}

// codecov.yml was removed with the CI tooling; the pre-push hook calls the
// script without --target, so it must still reach the coverage run.
func TestCheckDiffCoverageScriptDefaultsTargetWithoutCodecovConfig(t *testing.T) {
	t.Parallel()

	tempDir := t.TempDir()
	copyIssueMetaFixture(t, tempDir, "scripts/check-diff-coverage.sh")
	writeExecutableScript(t, filepath.Join(tempDir, "scripts", "coverage.sh"), "#!/bin/sh\nexit 3\n")
	writeExecutableScript(t, filepath.Join(tempDir, "git"), `#!/bin/sh
if [ "$1" = "diff" ]; then
    printf 'changed.go\n'
fi
exit 0
`)

	cmd := exec.Command("bash", filepath.Join(tempDir, "scripts/check-diff-coverage.sh"), "--no-fetch")
	cmd.Dir = tempDir
	cmd.Env = issueMetaScriptEnv(tempDir)
	out, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatalf("expected failure from the stubbed coverage run:\n%s", out)
	}
	if !strings.Contains(string(out), "coverage generation failed and did not produce merged-coverage.txt") {
		t.Fatalf("output = %q, want the script to reach the coverage run", out)
	}
}

func writeExecutableScript(t *testing.T, path, contents string) {
	t.Helper()

	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatalf("mkdir %s: %v", filepath.Dir(path), err)
	}
	if err := os.WriteFile(path, []byte(contents), 0755); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}
