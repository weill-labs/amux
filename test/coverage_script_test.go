package test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// coverage.sh runs go from the toolchain go.mod selects (go env GOROOT), not
// whatever go is first on PATH: an older PATH go paired with the newer
// GOROOT fails every compile of a package without test files.
func TestCoverageScriptUsesSelectedToolchain(t *testing.T) {
	t.Parallel()

	tempDir := t.TempDir()
	copyIssueMetaFixture(t, tempDir, "scripts/coverage.sh")
	goroot := filepath.Join(tempDir, "goroot")
	log := filepath.Join(tempDir, "go.log")
	writeExecutableScript(t, filepath.Join(tempDir, "go"),
		"#!/bin/sh\nif [ \"$1 $2\" = \"env GOROOT\" ]; then echo \"$FAKE_GOROOT\"; exit 0; fi\necho \"path-go $1\" >> \"$GO_LOG\"\n")
	writeExecutableScript(t, filepath.Join(goroot, "bin", "go"),
		"#!/bin/sh\necho \"goroot-go $1\" >> \"$GO_LOG\"\n")

	cmd := exec.Command("bash", filepath.Join(tempDir, "scripts/coverage.sh"), "--unit-only")
	cmd.Dir = tempDir
	cmd.Env = issueMetaScriptEnv(tempDir, "FAKE_GOROOT="+goroot, "GO_LOG="+log)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("coverage.sh --unit-only: %v\n%s", err, out)
	}
	data, err := os.ReadFile(log)
	if err != nil {
		t.Fatalf("no go command ran: %v", err)
	}
	if got, want := strings.TrimSpace(string(data)), "goroot-go test"; got != want {
		t.Fatalf("go invocations = %q, want only %q (the selected toolchain, unit tests only)", got, want)
	}
}
