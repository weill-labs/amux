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

// The pre-push hook runs check-diff-coverage.sh --unit-only --warn-only:
// unit tests only, failing tests block, low diff coverage only warns.
func TestCheckDiffCoverageScriptModes(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name         string
		args         []string
		coverageRC   string
		diffRC       string
		wantExit     int
		wantCoverage string // args coverage.sh received
		wantOutput   string
	}{
		{
			name:         "default runs merged coverage",
			coverageRC:   "0",
			diffRC:       "0",
			wantCoverage: "--keep-files",
			wantOutput:   "Running merged coverage",
		},
		{
			name:         "unit-only skips integration tests",
			args:         []string{"--unit-only"},
			coverageRC:   "0",
			diffRC:       "0",
			wantCoverage: "--keep-files --unit-only",
			wantOutput:   "Running unit-test coverage",
		},
		{
			name:         "low diff coverage fails by default",
			coverageRC:   "0",
			diffRC:       "1",
			wantExit:     1,
			wantCoverage: "--keep-files",
		},
		{
			name:         "warn-only reports low diff coverage without failing",
			args:         []string{"--unit-only", "--warn-only"},
			coverageRC:   "0",
			diffRC:       "1",
			wantCoverage: "--keep-files --unit-only",
			wantOutput:   "count as uncovered",
		},
		{
			name:         "failing tests block even with warn-only",
			args:         []string{"--unit-only", "--warn-only"},
			coverageRC:   "2",
			diffRC:       "0",
			wantExit:     2,
			wantCoverage: "--keep-files --unit-only",
			wantOutput:   "test suites failed",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			tempDir := t.TempDir()
			copyIssueMetaFixture(t, tempDir, "scripts/check-diff-coverage.sh")
			coverageLog := filepath.Join(tempDir, "coverage-args.log")
			writeExecutableScript(t, filepath.Join(tempDir, "scripts", "coverage.sh"),
				"#!/bin/sh\necho \"$*\" > \"$COVERAGE_LOG\"\necho 'mode: atomic' > merged-coverage.txt\nexit \"$COVERAGE_RC\"\n")
			writeExecutableScript(t, filepath.Join(tempDir, "git"),
				"#!/bin/sh\nif [ \"$1\" = \"diff\" ]; then\n    printf 'changed.go\\n'\nfi\nexit 0\n")
			writeExecutableScript(t, filepath.Join(tempDir, "go"),
				"#!/bin/sh\nif [ \"$1\" = \"list\" ]; then\n    echo example.com/m\n    exit 0\nfi\nexit \"$DIFF_RC\"\n")

			args := append([]string{filepath.Join(tempDir, "scripts/check-diff-coverage.sh"), "--no-fetch", "--target", "70"}, tt.args...)
			cmd := exec.Command("bash", args...)
			cmd.Dir = tempDir
			cmd.Env = issueMetaScriptEnv(tempDir,
				"COVERAGE_LOG="+coverageLog, "COVERAGE_RC="+tt.coverageRC, "DIFF_RC="+tt.diffRC)
			out, err := cmd.CombinedOutput()

			gotExit := 0
			if err != nil {
				gotExit = mustExitError(t, err, out).ExitCode()
			}
			if gotExit != tt.wantExit {
				t.Fatalf("exit code = %d, want %d\n%s", gotExit, tt.wantExit, out)
			}
			if got := readTrimmedFile(t, coverageLog); got != tt.wantCoverage {
				t.Errorf("coverage.sh args = %q, want %q", got, tt.wantCoverage)
			}
			if !strings.Contains(string(out), tt.wantOutput) {
				t.Errorf("output = %q, want it to contain %q", out, tt.wantOutput)
			}
		})
	}
}
