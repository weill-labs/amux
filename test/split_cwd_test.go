package test

import (
	"fmt"
	"path/filepath"
	"testing"
)

// printCwdCommand prints the shell's physical cwd as CWD=<path>.
const printCwdCommand = `printf 'CWD=%s\n' "$(pwd -P)"`

func cwdMarker(cwd string) string { return "CWD=" + cwd }

// TestSplitInheritsCwd verifies that splitting a pane inherits the active
// pane's current working directory. The new shell should start in the same
// directory as the parent pane, matching tmux behavior.
func TestSplitInheritsCwd(t *testing.T) {
	t.Parallel()
	h := newServerHarness(t)

	tmpDir := t.TempDir()
	wantCwd := tmpDir
	if resolved, err := filepath.EvalSymlinks(tmpDir); err == nil && resolved != "" {
		wantCwd = resolved
	}

	// printf builds the marker at run time, so it cannot match the echoed
	// command line; once it appears the shell has finished the cd.
	h.sendKeys("pane-1", fmt.Sprintf("cd %q && %s", tmpDir, printCwdCommand), "Enter")
	h.waitFor("pane-1", cwdMarker(wantCwd))

	// Split — the new pane should inherit the source pane's cwd.
	h.splitV()

	h.sendKeys("pane-2", printCwdCommand, "Enter")
	h.waitFor("pane-2", cwdMarker(wantCwd))
}

// TestNewWindowInheritsCwd verifies that creating a new window inherits the
// active pane's current working directory.
func TestNewWindowInheritsCwd(t *testing.T) {
	t.Parallel()
	h := newServerHarness(t)

	tmpDir := t.TempDir()
	wantCwd := tmpDir
	if resolved, err := filepath.EvalSymlinks(tmpDir); err == nil && resolved != "" {
		wantCwd = resolved
	}

	// printf builds the marker at run time, so it cannot match the echoed
	// command line; once it appears the shell has finished the cd.
	h.sendKeys("pane-1", fmt.Sprintf("cd %q && %s", tmpDir, printCwdCommand), "Enter")
	h.waitFor("pane-1", cwdMarker(wantCwd))

	// Create a new window — its pane should inherit the source pane's cwd.
	gen := h.generation()
	h.runCmd("new-window")
	h.waitLayout(gen)

	h.sendKeys("pane-2", printCwdCommand, "Enter")
	h.waitFor("pane-2", cwdMarker(wantCwd))
}
