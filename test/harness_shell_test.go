package test

import (
	"os"
	"os/exec"
	"testing"
)

// The pane shell wrapper is written once per package: every harness must get
// the same file, because each newly written executable costs a 1.5-5s macOS
// first-launch scan.
func TestHarnessShellIsSharedAcrossTests(t *testing.T) {
	t.Parallel()

	paths := make(chan string, 2)
	for _, name := range []string{"first", "second"} {
		t.Run(name, func(t *testing.T) {
			paths <- harnessShellPath(t)
		})
	}
	first, second := <-paths, <-paths
	if first != second {
		t.Fatalf("harnessShellPath = %q then %q, want one shared wrapper", first, second)
	}
	if first != harnessShell {
		t.Fatalf("harnessShellPath = %q, want TestMain's wrapper %q", first, harnessShell)
	}
}

func TestWriteHarnessShellDropsLoginFlagAndSetsPrompt(t *testing.T) {
	t.Parallel()

	wrapper, err := writeHarnessShell(t.TempDir())
	if err != nil {
		t.Fatalf("writeHarnessShell: %v", err)
	}
	cmd := exec.Command(wrapper, "-l", "-c", `printf %s "$PS1"`)
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + t.TempDir()}
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("running harness shell: %v", err)
	}
	if got := string(out); got != "PROMPT$ " {
		t.Fatalf("PS1 inside harness shell = %q, want %q", got, "PROMPT$ ")
	}
}

func TestWriteHarnessShellReportsUnwritableDir(t *testing.T) {
	t.Parallel()

	if _, err := writeHarnessShell("/nonexistent/amux-harness-dir"); err == nil {
		t.Fatal("writeHarnessShell into a missing dir succeeded, want an error")
	}
}
