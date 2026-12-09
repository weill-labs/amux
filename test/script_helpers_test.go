package test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/weill-labs/amux/internal/testenv"
)

func hermeticMainEnv() []string {
	return testenv.HermeticMainEnv()
}

func newHermeticAmuxCommand(tb testing.TB, args ...string) *exec.Cmd {
	if tb != nil {
		tb.Helper()
	}
	return newHermeticAmuxCommandContext(tb, context.Background(), args...)
}

func newHermeticAmuxCommandContext(tb testing.TB, ctx context.Context, args ...string) *exec.Cmd {
	if tb != nil {
		tb.Helper()
	}
	return newHermeticAmuxCommandWithBinContext(tb, ctx, amuxBin, args...)
}

func newHermeticAmuxCommandWithBinContext(tb testing.TB, ctx context.Context, binPath string, args ...string) *exec.Cmd {
	if tb != nil {
		tb.Helper()
	}
	cmd := testenv.NewCommandContext(ctx, binPath, args...)
	if dir, err := isolatedCoverDir(gocoverDir); err == nil && dir != "" {
		cmd.Env = upsertEnv(cmd.Env, "GOCOVERDIR", dir)
	}
	return cmd
}

// isolatedCoverDir returns a fresh subdirectory of root for one amux process's
// coverage data, or "" when coverage is off. Coverage binaries that share a
// GOCOVERDIR race on covmeta.* renames and print "coverage meta-data emit
// failed" into their output (seen as `amux -V` flaking in make coverage).
// scripts/coverage.sh merges every subdirectory.
func isolatedCoverDir(root string) (string, error) {
	if root == "" {
		return "", nil
	}
	return os.MkdirTemp(root, "cli-")
}

func repoRoot(tb testing.TB) string {
	tb.Helper()

	_, file, _, ok := runtime.Caller(0)
	if !ok {
		tb.Fatal("resolve helper file path")
	}
	return filepath.Clean(filepath.Join(filepath.Dir(file), ".."))
}

func repoPath(tb testing.TB, rel string) string {
	tb.Helper()

	return filepath.Join(repoRoot(tb), filepath.FromSlash(rel))
}

func TestIsolatedCoverDir(t *testing.T) {
	t.Parallel()

	if dir, err := isolatedCoverDir(""); err != nil || dir != "" {
		t.Fatalf("isolatedCoverDir(\"\") = (%q, %v), want coverage off", dir, err)
	}
	root := t.TempDir()
	first, err := isolatedCoverDir(root)
	if err != nil {
		t.Fatalf("isolatedCoverDir(root): %v", err)
	}
	second, err := isolatedCoverDir(root)
	if err != nil {
		t.Fatalf("isolatedCoverDir(root) again: %v", err)
	}
	if first == second || filepath.Dir(first) != root || filepath.Dir(second) != root {
		t.Fatalf("isolatedCoverDir dirs = %q, %q, want two distinct subdirs of %q", first, second, root)
	}
}

func TestSkipAuditDir(t *testing.T) {
	t.Parallel()

	skip := []string{".git", ".claude", ".orca", "_scratch", "vendor", "testdata", "node_modules"}
	for _, name := range skip {
		if !skipAuditDir(name) {
			t.Errorf("skipAuditDir(%q) = false, want true", name)
		}
	}
	for _, name := range []string{"internal", "test", "render", "client"} {
		if skipAuditDir(name) {
			t.Errorf("skipAuditDir(%q) = true, want false", name)
		}
	}
}

// skipAuditDir reports whether a directory (by base name) should be skipped by
// repo-tree audit walks. Like the go tool, it ignores directories starting with
// "." or "_" (VCS metadata, agent worktrees, local tool state such as .orca
// clones), plus vendored deps and test fixtures.
func skipAuditDir(name string) bool {
	if strings.HasPrefix(name, ".") || strings.HasPrefix(name, "_") {
		return true
	}
	switch name {
	case "vendor", "testdata", "node_modules":
		return true
	default:
		return false
	}
}

func testLogDir(home string) string {
	return filepath.Join(home, ".local", "state", "amux", "logs")
}
