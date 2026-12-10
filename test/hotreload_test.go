package test

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/weill-labs/amux/internal/proto"
	"github.com/weill-labs/amux/internal/testutil"
)

func captureHistoryPaneFromAmux(tb testing.TB, h *AmuxHarness, pane string) proto.CapturePane {
	tb.Helper()

	out := h.runCmd("capture", "--history", "--format", "json", pane)
	var capture proto.CapturePane
	testutil.MustUnmarshalJSON(tb, []byte(out), &capture)
	return capture
}

func waitForHistoryPaneCapture(tb testing.TB, h *AmuxHarness, pane string, timeout time.Duration, match func(proto.CapturePane) bool) proto.CapturePane {
	tb.Helper()

	raw := waitForOutput(tb, timeout, func() string {
		return h.runCmd("capture", "--history", "--format", "json", pane)
	}, func(out string) bool {
		var capture proto.CapturePane
		if err := json.Unmarshal([]byte(out), &capture); err != nil {
			return false
		}
		return match(capture)
	})

	var capture proto.CapturePane
	testutil.MustUnmarshalJSON(tb, []byte(raw), &capture)
	return capture
}

func linesWithPrefix(lines []string, prefix string) []string {
	var out []string
	for _, line := range lines {
		if strings.Contains(line, prefix) {
			out = append(out, line)
		}
	}
	return out
}

// Build markers reported by `amux status` ("build: oldbuild") for the two
// binaries markedAmuxBinaries shares.
const (
	oldBuildMarker = "oldbuild"
	newBuildMarker = "newbuild"
)

var markedBins struct {
	once     sync.Once
	old, new string
	err      error
}

// markedAmuxBinaries returns two builds of amux that report the build markers
// oldBuildMarker and newBuildMarker, for reload tests that tell the binaries
// apart through status. They are built once per test run, concurrently, and
// launched once so they have paid macOS's first-launch scan. Like the shared
// amux binary they are read-only: link them into place (privateMarkedAmuxBin,
// linkBinaryAtomic) rather than writing into them.
func markedAmuxBinaries(tb testing.TB) (oldBin, newBin string) {
	tb.Helper()
	markedBins.once.Do(func() {
		dir := filepath.Dir(amuxBin)
		markedBins.old = filepath.Join(dir, "amux-"+oldBuildMarker)
		markedBins.new = filepath.Join(dir, "amux-"+newBuildMarker)
		errs := make(chan error, 2)
		for path, marker := range map[string]string{markedBins.old: oldBuildMarker, markedBins.new: newBuildMarker} {
			go func() { errs <- buildWarmReadOnlyAmux(path, marker) }()
		}
		markedBins.err = errors.Join(<-errs, <-errs)
	})
	if markedBins.err != nil {
		tb.Fatalf("building marked amux binaries: %v", markedBins.err)
	}
	return markedBins.old, markedBins.new
}

func buildWarmReadOnlyAmux(path, marker string) error {
	if err := buildAmuxWithCommit(path, marker); err != nil {
		return err
	}
	if out, err := exec.Command(path, "version").CombinedOutput(); err != nil {
		return fmt.Errorf("first launch of %s: %w\n%s", path, err, out)
	}
	if err := os.Chmod(path, 0o555); err != nil {
		return fmt.Errorf("making %s read-only: %w", path, err)
	}
	return nil
}

// privateMarkedAmuxBin hard-links src, one of the markedAmuxBinaries, to name
// in a test-owned directory.
func privateMarkedAmuxBin(tb testing.TB, src, name string) string {
	tb.Helper()
	dst := filepath.Join(tb.TempDir(), name)
	if err := os.Link(src, dst); err != nil {
		tb.Fatalf("linking %s: %v", src, err)
	}
	return dst
}

// rewriteBinaryAtomic simulates an install over binPath: it renames a link
// to the warmed replacement binary over it, so the reload watcher sees a new
// file without the new file paying macOS's first-launch scan.
func rewriteBinaryAtomic(binPath string) error {
	return linkBinaryAtomic(amuxReplacementBin, binPath)
}

// linkBinaryAtomic renames a fresh hard link to src over binPath. Renaming a
// link to the file binPath already names is a silent no-op that the reload
// watcher never sees, so that case is an error.
func linkBinaryAtomic(src, binPath string) error {
	srcInfo, err := os.Stat(src)
	if err != nil {
		return fmt.Errorf("stat replacement binary: %w", err)
	}
	if dstInfo, err := os.Stat(binPath); err == nil && os.SameFile(srcInfo, dstInfo) {
		return fmt.Errorf("%s already is %s; linking it again would not change the file", binPath, src)
	}

	tmpPath := filepath.Join(filepath.Dir(binPath), fmt.Sprintf(".amux-rewrite-%d", time.Now().UnixNano()))
	if err := os.Link(src, tmpPath); err != nil {
		return fmt.Errorf("linking replacement binary: %w", err)
	}
	if err := os.Rename(tmpPath, binPath); err != nil {
		os.Remove(tmpPath)
		return fmt.Errorf("renaming replacement binary into place: %w", err)
	}
	return nil
}

func waitForOutput(tb testing.TB, timeout time.Duration, fn func() string, match func(string) bool) string {
	tb.Helper()

	// The timeout starts after the first check, as it always has: callers
	// such as the reload tests pass a fetch that can block while the server
	// restarts, and that first wait is not counted against timeout.
	if out := fn(); match(out) {
		return out
	}
	out, _ := pollFor(timeout, 100*time.Millisecond, func() (string, bool) {
		out := fn()
		return out, match(out)
	})
	return out
}

func newPersistentReloadHarness(tb testing.TB, binPath string) *AmuxHarness {
	tb.Helper()
	return newAmuxHarnessWithBin(tb, binPath, "AMUX_EXIT_UNATTACHED=0", "AMUX_NO_WATCH=0")
}

func newPersistentReloadHarnessInDir(tb testing.TB, binPath, launchDir string) *AmuxHarness {
	tb.Helper()
	return newAmuxHarnessWithBinInDir(tb, binPath, launchDir, "AMUX_EXIT_UNATTACHED=0", "AMUX_NO_WATCH=0")
}

func TestHotReloadKeybinding(t *testing.T) {
	t.Parallel()
	h := newAmuxHarness(t)

	h.sendKeys("echo RELOADME", "Enter")
	if !h.waitFor("RELOADME", 3*time.Second) {
		t.Fatalf("RELOADME not visible\nScreen:\n%s", h.captureOuter())
	}

	reloadGen := h.generation()
	h.sendKeys("C-a", "r")
	h.waitForReloadedClient(reloadGen, 8*time.Second)

	// Send a marker command to confirm the shell is ready after reload.
	h.sendKeys("echo POSTRELOAD", "Enter")
	if !h.waitFor("POSTRELOAD", 8*time.Second) {
		t.Fatalf("shell not ready after reload\nScreen:\n%s", h.captureOuter())
	}

	screen := h.captureOuter()
	if strings.Contains(screen, "not found") {
		t.Errorf("Ctrl-a r should be consumed, not forwarded (no 'not found' error)\nScreen:\n%s", screen)
	}

	history := h.captureOuterHistory()
	if !strings.Contains(history, "RELOADME") {
		t.Errorf("RELOADME should be preserved in outer history after hot reload\nHistory:\n%s", history)
	}
}

func TestHotReloadAutoDetect(t *testing.T) {
	t.Parallel()

	privateBin := privateAmuxBin(t)
	h := newPersistentReloadHarness(t, privateBin)

	h.sendKeys("echo AUTORLD", "Enter")
	if !h.waitFor("AUTORLD", 3*time.Second) {
		t.Fatalf("AUTORLD not visible\nScreen:\n%s", h.captureOuter())
	}

	if err := rewriteBinaryAtomic(privateBin); err != nil {
		t.Fatalf("rewriting amux binary: %v", err)
	}

	if !h.waitFor("[pane-", 10*time.Second) {
		screen := h.captureOuter()
		t.Fatalf("session did not recover after binary rebuild\nScreen:\n%s", screen)
	}

	screen := h.captureOuter()
	if !strings.Contains(screen, "AUTORLD") || !strings.Contains(screen, "[pane-") {
		t.Errorf("AUTORLD should be visible after auto-reload\nScreen:\n%s", screen)
	}
}

func TestHotReloadRebuildConvergesFromOutsideRepoWithMismatchedInstallMetadata(t *testing.T) {
	t.Parallel()

	oldBin, newBin := markedAmuxBinaries(t)
	privateBin := privateMarkedAmuxBin(t, oldBin, "amux")

	otherRepo := filepath.Join(t.TempDir(), "amux-other")
	if err := os.MkdirAll(filepath.Join(otherRepo, ".git"), 0755); err != nil {
		t.Fatalf("creating fake repo root: %v", err)
	}
	meta := []byte("source_repo=" + otherRepo + "\n")
	if err := os.WriteFile(privateBin+".install-meta", meta, 0644); err != nil {
		t.Fatalf("writing install metadata: %v", err)
	}

	plainDir := filepath.Join(t.TempDir(), "plain-dir")
	if err := os.MkdirAll(plainDir, 0755); err != nil {
		t.Fatalf("creating plain launch dir: %v", err)
	}

	h := newPersistentReloadHarnessInDir(t, privateBin, plainDir)

	before := waitForOutput(t, 10*time.Second, func() string {
		return h.runCmd("status")
	}, func(out string) bool {
		return strings.Contains(out, "build: "+oldBuildMarker)
	})
	if !strings.Contains(before, "build: "+oldBuildMarker) {
		t.Fatalf("status before binary rewrite = %q, want before build marker", before)
	}
	reloadGen := h.generation()
	if err := linkBinaryAtomic(newBin, privateBin); err != nil {
		t.Fatalf("rewriting private amux binary atomically: %v", err)
	}

	after := waitForOutput(t, 10*time.Second, func() string {
		return h.runCmd("status")
	}, func(out string) bool {
		return strings.Contains(out, "build: "+newBuildMarker)
	})
	if !strings.Contains(after, "build: "+newBuildMarker) {
		t.Fatalf("status after binary rewrite = %q, want new build marker", after)
	}
	h.waitForReloadedClient(reloadGen, 15*time.Second)

	h.sendKeys("echo ONE_RELOAD_ONLY", "Enter")
	if !h.waitFor("ONE_RELOAD_ONLY", 5*time.Second) {
		t.Fatalf("inner client did not recover after binary rewrite\nScreen:\n%s", h.captureOuter())
	}
}

func TestServerHotReload(t *testing.T) {
	t.Parallel()
	h := newAmuxHarness(t)

	h.sendKeys("echo BEFORERLD", "Enter")
	h.waitFor("BEFORERLD", 3*time.Second)

	h.splitV()
	reloadGen := h.generation()

	h.runCmd("reload-server")
	h.waitForReloadedClient(reloadGen, 5*time.Second)

	if !h.waitForFunc(func(s string) bool {
		return strings.Contains(s, "[pane-1]") && strings.Contains(s, "[pane-2]")
	}, 5*time.Second) {
		screen := h.captureOuter()
		t.Fatalf("both panes should be visible after reload\nScreen:\n%s", screen)
	}

	h.sendKeys("echo AFTERRLD", "Enter")
	if !h.waitFor("AFTERRLD", 5*time.Second) {
		screen := h.captureOuter()
		t.Fatalf("PTY should work after reload\nScreen:\n%s", screen)
	}

	listOut := h.runCmd("list")
	if !strings.Contains(listOut, "pane-1") || !strings.Contains(listOut, "pane-2") {
		t.Errorf("list should show both panes after reload, got:\n%s", listOut)
	}
}

func TestReloadServerExecsReplacementBinaryAfterAtomicInstall(t *testing.T) {
	t.Parallel()

	oldBin, newBin := markedAmuxBinaries(t)
	privateBin := privateMarkedAmuxBin(t, oldBin, "amux")

	h := newPersistentReloadHarness(t, privateBin)

	before := h.runCmd("status")
	if !strings.Contains(before, "build: "+oldBuildMarker) {
		t.Fatalf("status before reload = %q, want old build marker", before)
	}

	if err := linkBinaryAtomic(newBin, privateBin); err != nil {
		t.Fatalf("atomically installing new amux binary: %v", err)
	}

	h.runCmd("reload-server")

	after := waitForOutput(t, 10*time.Second, func() string {
		return h.runCmd("status")
	}, func(out string) bool {
		return strings.Contains(out, "build: "+newBuildMarker)
	})
	if !strings.Contains(after, "build: "+newBuildMarker) {
		t.Fatalf("status after reload = %q, want new build marker", after)
	}
	if strings.Contains(after, "build: "+oldBuildMarker) {
		t.Fatalf("status after reload should not report old build, got %q", after)
	}
}

func TestServerAutoReload(t *testing.T) {
	t.Parallel()

	privateBin := privateAmuxBin(t)
	h := newPersistentReloadHarness(t, privateBin)

	h.sendKeys("echo SRVAUTO", "Enter")
	if !h.waitFor("SRVAUTO", 3*time.Second) {
		t.Fatalf("SRVAUTO not visible\nScreen:\n%s", h.captureOuter())
	}
	reloadGen := h.generation()

	if err := rewriteBinaryAtomic(privateBin); err != nil {
		t.Fatalf("rewriting amux binary: %v", err)
	}

	status := waitForOutput(t, 30*time.Second, func() string {
		return h.runCmd("status")
	}, func(out string) bool {
		return strings.Contains(out, "panes:") && strings.Contains(out, "build:")
	})
	if !strings.Contains(status, "panes:") || !strings.Contains(status, "build:") {
		t.Fatalf("server did not recover after binary rebuild, status=%q", status)
	}

	h.waitLayoutTimeout(reloadGen, "30s")

	history := waitForOutput(t, 30*time.Second, func() string {
		return h.runCmd("capture", "--history", "pane-1")
	}, func(out string) bool {
		return strings.Contains(out, "SRVAUTO")
	})
	if !strings.Contains(history, "SRVAUTO") {
		t.Fatalf("SRVAUTO should be retained after server auto-reload\nHistory:\n%s", history)
	}
}

func TestServerAutoReloadViaSymlinkedLaunchPath(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "darwin" {
		t.Skip("symlinked launch-path auto-reload reproduces on macOS")
	}

	oldBin, _ := markedAmuxBinaries(t)
	realPath := privateMarkedAmuxBin(t, oldBin, "amux-real")

	linkPath := filepath.Join(filepath.Dir(realPath), "amux")
	if err := os.Symlink(realPath, linkPath); err != nil {
		t.Fatalf("creating symlinked amux path: %v", err)
	}

	h := newPersistentReloadHarness(t, linkPath)

	before := waitForOutput(t, 10*time.Second, func() string {
		return h.runCmd("status")
	}, func(out string) bool {
		return strings.Contains(out, "build: "+oldBuildMarker)
	})
	if !strings.Contains(before, "build: "+oldBuildMarker) {
		t.Fatalf("status before symlinked auto-reload = %q, want old build marker", before)
	}

	cwd, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	repoRoot := filepath.Clean(filepath.Join(cwd, ".."))

	cmd := exec.Command("bash", filepath.Join(repoRoot, "scripts", "install.sh"), linkPath)
	cmd.Dir = repoRoot
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("install script for symlinked amux path: %v\n%s", err, out)
	}

	after := waitForOutput(t, 15*time.Second, func() string {
		return h.runCmd("status")
	}, func(out string) bool {
		return strings.Contains(out, "build:") && !strings.Contains(out, "build: "+oldBuildMarker)
	})
	if strings.Contains(after, "build: "+oldBuildMarker) {
		t.Fatalf("status after symlinked auto-reload should not report old build, got %q", after)
	}
	if !strings.Contains(after, "build:") {
		t.Fatalf("status after symlinked auto-reload = %q, want build marker", after)
	}
}

func TestServerReloadPreservesHistoryCapture(t *testing.T) {
	t.Parallel()
	h := newAmuxHarness(t)

	scriptCmd := writeTestScript(t, "amux-reload-history.sh", scrollbackFillScript("RLDHIST-", 45))

	h.sendKeys(scriptCmd, "Enter")
	if !h.waitFor("RLDHIST-45", 5*time.Second) {
		t.Fatalf("expected scrollback source before reload\nScreen:\n%s", h.captureOuter())
	}

	before := h.runCmd("capture", "--history", "pane-1")
	if !strings.Contains(before, "RLDHIST-01") {
		t.Fatalf("history capture before reload should include earliest retained line, got:\n%s", before)
	}

	h.runCmd("reload-server")
	if !h.waitFor("[pane-", 5*time.Second) {
		t.Fatalf("session did not recover after reload\nScreen:\n%s", h.captureOuter())
	}

	after := waitForHistoryPaneCapture(t, h, "pane-1", 10*time.Second, func(capture proto.CapturePane) bool {
		all := strings.Join(append(append([]string(nil), capture.History...), capture.Content...), "\n")
		return strings.Contains(all, "RLDHIST-01") && strings.Contains(all, "RLDHIST-45")
	})
	all := strings.Join(append(append([]string(nil), after.History...), after.Content...), "\n")
	if !strings.Contains(all, "RLDHIST-01") || !strings.Contains(all, "RLDHIST-45") {
		t.Fatalf("history capture should survive reload, got:\n%s", all)
	}
}

func TestServerReloadPreservesConfiguredHistoryLimit(t *testing.T) {
	t.Parallel()

	h := newAmuxHarnessWithConfig(t, `
scrollback_lines = 5
`)

	scriptCmd := writeTestScript(t, "amux-reload-history-limit.sh", scrollbackFillScript("RLDCFG-", 45))

	h.sendKeys(scriptCmd, "Enter")
	if !h.waitFor("RLDCFG-45", 5*time.Second) {
		t.Fatalf("expected scrollback source before reload\nScreen:\n%s", h.captureOuter())
	}

	before := captureHistoryPaneFromAmux(t, h, "pane-1")
	if got := len(linesWithPrefix(before.History, "RLDCFG-")); got != 5 {
		t.Fatalf("history markers before reload = %d, want 5\nhistory=%v", got, before.History)
	}

	h.runCmd("reload-server")
	if !h.waitFor("[pane-", 5*time.Second) {
		t.Fatalf("session did not recover after reload\nScreen:\n%s", h.captureOuter())
	}

	after := waitForHistoryPaneCapture(t, h, "pane-1", 10*time.Second, func(capture proto.CapturePane) bool {
		return len(linesWithPrefix(capture.History, "RLDCFG-")) == 5
	})
	if got := len(linesWithPrefix(after.History, "RLDCFG-")); got != 5 {
		t.Fatalf("history markers after reload = %d, want 5\nhistory=%v", got, after.History)
	}

	all := append(append([]string(nil), after.History...), after.Content...)
	if strings.Contains(strings.Join(all, "\n"), "RLDCFG-01") {
		t.Fatalf("oldest marker should not survive configured history cap, got:\n%v", all)
	}
	if !strings.Contains(strings.Join(all, "\n"), "RLDCFG-45") {
		t.Fatalf("latest marker should survive reload, got:\n%v", all)
	}
}

func TestServerReloadPreservesGeneration(t *testing.T) {
	t.Parallel()
	h := newAmuxHarness(t)

	// Do a split to bump the generation counter
	h.splitH()

	genBefore := h.generation()
	if genBefore == 0 {
		t.Fatalf("generation should be > 0 after split, got 0")
	}

	h.runCmd("reload-server")

	if !h.waitFor("[pane-", 5*time.Second) {
		t.Fatalf("session did not recover after reload\nScreen:\n%s", h.captureOuter())
	}

	genAfter := h.generation()
	if genAfter < genBefore {
		t.Errorf("generation should survive reload: before=%d, after=%d", genBefore, genAfter)
	}
}

func TestServerReloadCaptureRetry(t *testing.T) {
	t.Parallel()
	h := newAmuxHarness(t)

	h.runCmd("reload-server")

	// Wait for the client to reattach after reload before issuing capture.
	// On slow CI runners the reattach can take longer than the server-side
	// captureResponseTimeout (3s), causing a spurious "client unresponsive".
	if !h.waitFor("[pane-", 15*time.Second) {
		t.Fatalf("session did not recover after reload\nScreen:\n%s", h.captureOuter())
	}

	// The retry loop should wait for the client to reconnect rather than
	// returning "no client attached".
	out := waitForOutput(t, 10*time.Second, func() string {
		return h.runCmd("capture", "--format", "json")
	}, func(out string) bool {
		return strings.Contains(out, "pane-1")
	})
	if strings.Contains(out, "no client attached") {
		t.Fatalf("capture should retry after reload, got: %s", out)
	}
	if !strings.Contains(out, "pane-1") {
		t.Errorf("capture JSON should contain pane-1 after reload, got: %s", out)
	}
}

func TestServerReloadBorderColors(t *testing.T) {
	t.Parallel()
	h := newAmuxHarness(t)

	h.splitV()

	gen := h.generation()
	h.sendKeys("C-a", "h")
	h.waitLayout(gen)

	ansiBefore := h.captureANSI()
	colorsBefore := extractBorderColors(pickContentLine(ansiBefore))

	reloadGen := h.generation()
	h.runCmd("reload-server")
	h.waitForReloadedClient(reloadGen, 30*time.Second)

	if !h.waitForFunc(func(s string) bool {
		return strings.Contains(s, "[pane-1]") && strings.Contains(s, "[pane-2]")
	}, 10*time.Second) {
		screen := h.captureOuter()
		t.Fatalf("both panes should be visible after reload\nScreen:\n%s", screen)
	}

	ansiAfter := waitForOutput(t, 10*time.Second, h.captureANSI, func(out string) bool {
		return len(extractBorderColors(pickContentLine(out))) > 0
	})
	colorsAfter := extractBorderColors(pickContentLine(ansiAfter))

	if len(colorsBefore) == 0 {
		t.Fatalf("no border colors found before reload\nScreen:\n%s", ansiBefore)
	}
	if len(colorsAfter) == 0 {
		t.Fatalf("no border colors found after reload\nScreen:\n%s", ansiAfter)
	}

	if colorsBefore[0] != colorsAfter[0] {
		t.Errorf("border color changed after reload:\n  before: %s\n  after:  %s", colorsBefore[0], colorsAfter[0])
	}
}

func TestServerReloadTUIRedraw(t *testing.T) {
	t.Parallel()
	h := newAmuxHarness(t)

	scriptCmd := writeTestScript(t, "amux-tui.sh", `#!/bin/bash
printf '\033[?1049h'
draw() { printf '\033[2J\033[H'; echo TUIMARK_OK; }
trap draw WINCH
draw
while true; do sleep 60; done
`)

	h.waitIdle("pane-1")
	h.sendKeys(scriptCmd, "Enter")
	if !h.waitFor("TUIMARK_OK", 5*time.Second) {
		screen := h.captureOuter()
		t.Fatalf("TUI script did not start\nScreen:\n%s", screen)
	}

	h.runCmd("reload-server")

	if !h.waitFor("TUIMARK_OK", 15*time.Second) {
		screen := h.captureOuter()
		t.Fatalf("TUI marker should be visible after reload (SIGWINCH redraw)\nScreen:\n%s", screen)
	}
}
