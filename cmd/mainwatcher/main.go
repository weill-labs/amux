// Command mainwatcher runs the integration suite on each new origin/main
// commit and reports breaks. Start it with scripts/main-watcher.sh.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/weill-labs/amux/internal/mainwatcher"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	os.Exit(run(ctx, os.Args[1:], os.Stderr, os.Getenv, execRun))
}

func execRun(ctx context.Context, dir, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	return cmd.CombinedOutput()
}

// options are the parsed flags.
type options struct {
	cfg      mainwatcher.Config
	logPath  string
	interval time.Duration
	once     bool
}

func parseOptions(args []string, stderr io.Writer, getenv func(string) string, repoTop func() (string, error)) (options, error) {
	tmp := getenv("TMPDIR")
	if tmp == "" {
		tmp = "/tmp"
	}
	fs := flag.NewFlagSet("mainwatcher", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var o options
	var suiteArgs string
	fs.StringVar(&o.cfg.RepoDir, "repo", "", "checkout to fetch in (default: the main checkout of the current repository)")
	fs.StringVar(&o.cfg.WorktreeDir, "worktree", "", "the watcher's own worktree (default: <repo>/.claude/worktrees/main-watcher)")
	fs.StringVar(&o.cfg.LockPath, "lock", filepath.Join(tmp, "amux-itest.lock"), "shared integration-test lock")
	fs.StringVar(&o.cfg.StatePath, "state", filepath.Join(tmp, "amux-main-watcher.state"), "file recording the last commit tested")
	fs.StringVar(&o.cfg.OutputDir, "output-dir", filepath.Join(tmp, "amux-main-watcher"), "directory for each run's go test -json output")
	fs.StringVar(&o.logPath, "log", filepath.Join(tmp, "amux-main-watcher.log"), "log file (appended)")
	fs.StringVar(&o.cfg.Pane, "pane", getenv("AMUX_PANE"), "amux pane to show status on (default: $AMUX_PANE)")
	fs.StringVar(&suiteArgs, "suite-args", "-parallel 8 -timeout 20m", "extra go test flags for the full suite run")
	fs.IntVar(&o.cfg.Reruns, "reruns", 3, "times each failing test reruns alone")
	fs.BoolVar(&o.cfg.Coverage, "coverage", true, "report each run's diff coverage from unit + integration tests (report only)")
	fs.Float64Var(&o.cfg.CoverageTarget, "coverage-target", mainwatcher.DefaultCoverageTarget, "diff coverage percentage to flag commits under")
	fs.DurationVar(&o.interval, "interval", time.Minute, "how often to fetch origin/main")
	fs.BoolVar(&o.once, "once", false, "test the newest commit once, if new, and exit")
	if err := fs.Parse(args); err != nil {
		return o, err
	}
	if fs.NArg() > 0 {
		return o, fmt.Errorf("unexpected arguments: %s", strings.Join(fs.Args(), " "))
	}
	if o.cfg.Reruns < 1 {
		return o, fmt.Errorf("-reruns must be at least 1")
	}
	if o.cfg.RepoDir == "" {
		top, err := repoTop()
		if err != nil {
			return o, err
		}
		o.cfg.RepoDir = top
	}
	if o.cfg.WorktreeDir == "" {
		o.cfg.WorktreeDir = filepath.Join(o.cfg.RepoDir, ".claude", "worktrees", "main-watcher")
	}
	o.cfg.SuiteArgs = strings.Fields(suiteArgs)
	o.cfg.LockHeld = getenv("AMUX_ITEST_LOCK_HELD") == "1"
	return o, nil
}

func run(ctx context.Context, args []string, stderr io.Writer, getenv func(string) string, runCmd mainwatcher.RunFunc) int {
	repoTop := func() (string, error) { return mainCheckout(ctx, runCmd) }
	o, err := parseOptions(args, stderr, getenv, repoTop)
	if err != nil {
		if !errors.Is(err, flag.ErrHelp) {
			fmt.Fprintf(stderr, "mainwatcher: %v\n", err)
		}
		return 2
	}

	logFile, err := os.OpenFile(o.logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		fmt.Fprintf(stderr, "mainwatcher: opening log: %v\n", err)
		return 1
	}
	defer logFile.Close()

	if o.cfg.Coverage {
		o.cfg.GoPath = toolchainPath(ctx, runCmd, o.cfg.RepoDir, getenv("PATH"))
	}

	w := &mainwatcher.Watcher{
		Config: o.cfg,
		Run:    runCmd,
		Now:    time.Now,
		Log:    io.MultiWriter(logFile, stderr),
	}
	if o.once {
		if _, err := w.Tick(ctx); err != nil {
			fmt.Fprintf(stderr, "mainwatcher: %v\n", err)
			return 1
		}
		return 0
	}
	fmt.Fprintf(stderr, "mainwatcher: watching origin/main every %s; log %s\n", o.interval, o.logPath)
	if err := w.Loop(ctx, o.interval); err != nil {
		fmt.Fprintf(stderr, "mainwatcher: %v\n", err)
		return 1
	}
	return 0
}

// toolchainPath returns path with the bin directory of the toolchain go.mod
// selects first, so coverage runs never pair an older go on PATH with that
// toolchain (see scripts/coverage.sh). It returns path unchanged when the
// toolchain cannot be found.
func toolchainPath(ctx context.Context, runCmd mainwatcher.RunFunc, repoDir, path string) string {
	out, err := runCmd(ctx, repoDir, "go", "env", "GOROOT")
	goroot := strings.TrimSpace(string(out))
	if err != nil || goroot == "" {
		return path
	}
	return filepath.Join(goroot, "bin") + string(os.PathListSeparator) + path
}

// mainCheckout returns the repository's main checkout (the parent of the
// common git dir), so worktrees all share one watcher worktree path.
func mainCheckout(ctx context.Context, runCmd mainwatcher.RunFunc) (string, error) {
	out, err := runCmd(ctx, "", "git", "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil {
		return "", fmt.Errorf("finding the repository: %w\n%s", err, out)
	}
	return filepath.Dir(strings.TrimSpace(string(out))), nil
}
