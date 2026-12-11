package mainwatcher

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// RunFunc runs a command in dir and returns its combined output. A non-zero
// exit is reported as an error alongside the output.
type RunFunc func(ctx context.Context, dir, name string, args ...string) ([]byte, error)

// Config says where the watcher works and how it tests.
type Config struct {
	// RepoDir is any checkout of the repository; the watcher only fetches
	// and reads refs there.
	RepoDir string
	// WorktreeDir is the watcher's own detached worktree. Tests run there.
	WorktreeDir string
	// LockPath is the shared integration-test lock.
	LockPath string
	// LockHeld skips taking LockPath (the caller already holds it).
	LockHeld bool
	// StatePath records the last commit tested, so restarts resume.
	StatePath string
	// OutputDir keeps each suite run's `go test -json` output.
	OutputDir string
	// Pane is the amux pane whose metadata shows the status ("" for none).
	Pane string
	// SuiteArgs are extra `go test` flags for the full suite run.
	SuiteArgs []string
	// Reruns is how many times each failing test reruns alone.
	Reruns int
	// Coverage turns on diff coverage: the suite runs with GOCOVERDIR, the
	// unit tests run with -coverprofile, and the report gives the merged
	// coverage of the changed lines. It only reports; it never fails a run.
	Coverage bool
	// CoverageTarget is the diff coverage percentage reports flag commits
	// under (default DefaultCoverageTarget).
	CoverageTarget float64
	// GoPath, when set, is PATH for the unit coverage run and coverage
	// tools. Packages without test files fail to build under -coverprofile
	// when the go on PATH is older than the toolchain go.mod selects, so
	// the caller puts that toolchain's bin first.
	GoPath string
}

// Watcher tests new origin/main commits. Its fields are its dependencies.
type Watcher struct {
	Config
	Run RunFunc
	Now func() time.Time
	Log io.Writer
}

// Report is the outcome of testing one commit.
type Report struct {
	Commit   string
	Subject  string
	Suite    SuiteResult
	Verdicts []TestVerdict
	// FirstBad is the first commit that breaks the Breaks tests, when
	// several commits landed together; "" when not bisected.
	FirstBad        string
	FirstBadSubject string
	Duration        time.Duration
	// Coverage is the diff coverage, nil when coverage is off.
	Coverage *CoverageResult
	// CoverageTarget is the percentage Coverage is checked against.
	CoverageTarget float64
}

// Status is the one-word state shown in amux: green, flaky or red.
func (r Report) Status() string {
	switch {
	case r.Suite.OK():
		return "green"
	case r.buildFailed() || len(Breaks(r.Verdicts)) > 0:
		return "red"
	default:
		return "flaky"
	}
}

func (r Report) buildFailed() bool {
	return r.Suite.PackageFailed && len(r.Suite.Suspects()) == 0
}

// Task is the short line shown as the pane's task in `amux list`.
func (r Report) Task() string {
	task := r.suiteTask()
	if r.Coverage != nil {
		task += r.Coverage.taskSuffix(r.CoverageTarget)
	}
	return task
}

func (r Report) suiteTask() string {
	short := shortSHA(r.Commit)
	switch r.Status() {
	case "green":
		return fmt.Sprintf("main-watcher: green at %s", short)
	case "red":
		if r.buildFailed() {
			return fmt.Sprintf("main-watcher: RED at %s: build or crash", short)
		}
		bad := short
		if r.FirstBad != "" {
			bad = shortSHA(r.FirstBad)
		}
		return fmt.Sprintf("main-watcher: RED at %s: %s broke %s", short, bad, strings.Join(Breaks(r.Verdicts), ","))
	default:
		return fmt.Sprintf("main-watcher: flaky at %s: %d flaky tests", short, len(r.Verdicts))
	}
}

// Lines is the log entry for the report.
func (r Report) Lines() []string {
	lines := []string{fmt.Sprintf("%s %s %s (%d passed, %s) %s",
		strings.ToUpper(r.Status()), shortSHA(r.Commit), r.Commit, r.Suite.Passed, r.Duration.Round(time.Second), r.Subject)}
	if r.buildFailed() {
		lines = append(lines, "  package failed with no failing test: build failure or crash; see the saved output")
	}
	for _, v := range r.Verdicts {
		lines = append(lines, "  "+v.String())
	}
	if r.FirstBad != "" {
		lines = append(lines, fmt.Sprintf("  first bad commit: %s %s", r.FirstBad, r.FirstBadSubject))
	}
	if r.Coverage != nil {
		lines = append(lines, r.Coverage.lines(r.CoverageTarget)...)
	}
	return lines
}

func shortSHA(sha string) string {
	if len(sha) > 9 {
		return sha[:9]
	}
	return sha
}

// Tick fetches origin/main and tests its newest commit if it is new. It
// returns the report, or nil when there was nothing new to test. A failed
// fetch is logged and returns nil: the next tick retries.
func (w *Watcher) Tick(ctx context.Context) (*Report, error) {
	if out, err := w.git(ctx, w.RepoDir, "fetch", "-q", "origin", "main"); err != nil {
		w.logf("fetch failed (will retry): %v %s", err, strings.TrimSpace(string(out)))
		return nil, nil
	}
	newest, err := w.revParse(ctx, "origin/main")
	if err != nil {
		return nil, err
	}
	last := w.lastTested()
	if newest == last {
		return nil, nil
	}
	if err := w.ensureWorktree(ctx); err != nil {
		return nil, err
	}

	base := last
	if base == "" {
		base = newest + "^"
	}
	report, err := w.testCommit(ctx, newest, base, w.landedSince(ctx, last, newest))
	if err != nil {
		return nil, err
	}
	for _, line := range report.Lines() {
		w.logf("%s", line)
	}
	w.notify(ctx, report)
	if err := w.saveLastTested(newest); err != nil {
		return &report, err
	}
	return &report, nil
}

// landedSince lists the commits after last up to newest, oldest first. It
// falls back to just newest when last is unknown.
func (w *Watcher) landedSince(ctx context.Context, last, newest string) []string {
	if last == "" {
		return []string{newest}
	}
	out, err := w.git(ctx, w.RepoDir, "rev-list", "--reverse", last+".."+newest)
	if err != nil {
		return []string{newest}
	}
	commits := strings.Fields(string(out))
	if len(commits) == 0 {
		return []string{newest}
	}
	return commits
}

// testCommit tests sha. base is where its diff coverage starts.
func (w *Watcher) testCommit(ctx context.Context, sha, base string, landed []string) (Report, error) {
	start := w.Now()
	report := Report{Commit: sha, Subject: w.subject(ctx, sha), CoverageTarget: w.coverageTarget()}
	if err := w.checkout(ctx, sha); err != nil {
		return report, err
	}
	w.logf("testing %s %s (%d new commits)", shortSHA(sha), report.Subject, len(landed))

	args := append([]string{"test", "-json"}, w.SuiteArgs...)
	var env []string
	if w.Coverage {
		coverDir := w.coverDir(sha)
		defer os.RemoveAll(coverDir)
		if err := os.MkdirAll(coverDir, 0o755); err != nil {
			return report, fmt.Errorf("creating coverage dir: %w", err)
		}
		env = []string{"GOCOVERDIR=" + coverDir}
	}
	out, _ := w.goTestEnv(ctx, env, append(args, "./test")...)
	report.Suite = ParseTestJSON(out)
	w.saveOutput(sha, out)
	if w.Coverage {
		report.Coverage = w.measureCoverage(ctx, sha, base, w.coverDir(sha))
	}

	if !report.Suite.OK() {
		report.Verdicts = w.classify(ctx, report.Suite.Suspects())
		if breaks := Breaks(report.Verdicts); len(breaks) > 0 && len(landed) > 1 {
			first, err := Bisect(landed, func(c string) (bool, error) { return w.breaksAt(ctx, c, breaks) })
			if err != nil {
				w.logf("bisect failed: %v", err)
			} else {
				report.FirstBad = first
				report.FirstBadSubject = w.subject(ctx, first)
			}
		}
	}
	report.Duration = w.Now().Sub(start)
	return report, nil
}

// classify reruns each suspect alone and classifies it.
func (w *Watcher) classify(ctx context.Context, suspects []string) []TestVerdict {
	var verdicts []TestVerdict
	for _, test := range suspects {
		v := TestVerdict{Test: test}
		for range w.Reruns {
			out, _ := w.goTest(ctx, "test", "-json", "-count=1", "-run", RunPattern([]string{test}), "./test")
			if ParseTestJSON(out).OK() {
				v.Passes++
			} else {
				v.Fails++
			}
		}
		v.Verdict = Classify(v.Passes, v.Fails)
		verdicts = append(verdicts, v)
	}
	return verdicts
}

// breaksAt reports whether any of tests fails at commit sha.
func (w *Watcher) breaksAt(ctx context.Context, sha string, tests []string) (bool, error) {
	if err := w.checkout(ctx, sha); err != nil {
		return false, err
	}
	out, _ := w.goTest(ctx, "test", "-json", "-count=1", "-run", RunPattern(tests), "./test")
	return !ParseTestJSON(out).OK(), nil
}

// goTest runs go in the worktree, holding the integration-test lock.
func (w *Watcher) goTest(ctx context.Context, args ...string) ([]byte, error) {
	return w.goTestEnv(ctx, nil, args...)
}

// goTestEnv is goTest with extra environment variables.
func (w *Watcher) goTestEnv(ctx context.Context, env []string, args ...string) ([]byte, error) {
	if w.LockHeld {
		if len(env) == 0 {
			return w.Run(ctx, w.WorktreeDir, "go", args...)
		}
		return w.Run(ctx, w.WorktreeDir, "env", append(append(env, "go"), args...)...)
	}
	lockArgs := append([]string{"-k", w.LockPath, "env", "AMUX_ITEST_LOCK_HELD=1"}, env...)
	lockArgs = append(append(lockArgs, "go"), args...)
	return w.Run(ctx, w.WorktreeDir, "lockf", lockArgs...)
}

func (w *Watcher) coverageTarget() float64 {
	if w.CoverageTarget <= 0 {
		return DefaultCoverageTarget
	}
	return w.CoverageTarget
}

func (w *Watcher) ensureWorktree(ctx context.Context) error {
	if _, err := os.Stat(filepath.Join(w.WorktreeDir, ".git")); err == nil {
		return nil
	}
	if out, err := w.git(ctx, w.RepoDir, "worktree", "add", "--detach", w.WorktreeDir, "origin/main"); err != nil {
		return fmt.Errorf("creating watcher worktree %s: %w\n%s", w.WorktreeDir, err, out)
	}
	return nil
}

func (w *Watcher) checkout(ctx context.Context, sha string) error {
	if out, err := w.git(ctx, w.WorktreeDir, "checkout", "-q", "--force", "--detach", sha); err != nil {
		return fmt.Errorf("checking out %s: %w\n%s", sha, err, out)
	}
	if out, err := w.git(ctx, w.WorktreeDir, "clean", "-q", "-fdx"); err != nil {
		return fmt.Errorf("cleaning watcher worktree: %w\n%s", err, out)
	}
	return nil
}

func (w *Watcher) revParse(ctx context.Context, ref string) (string, error) {
	out, err := w.git(ctx, w.RepoDir, "rev-parse", ref)
	if err != nil {
		return "", fmt.Errorf("resolving %s: %w\n%s", ref, err, out)
	}
	return strings.TrimSpace(string(out)), nil
}

func (w *Watcher) subject(ctx context.Context, sha string) string {
	out, err := w.git(ctx, w.RepoDir, "log", "-1", "--format=%s", sha)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

func (w *Watcher) git(ctx context.Context, dir string, args ...string) ([]byte, error) {
	return w.Run(ctx, dir, "git", args...)
}

func (w *Watcher) notify(ctx context.Context, r Report) {
	if w.Pane == "" {
		return
	}
	args := []string{"meta", "set", w.Pane, "task=" + r.Task(), "watcher_status=" + r.Status(), "watcher_commit=" + r.Commit}
	if r.Coverage != nil {
		unit := "pass"
		if len(r.Coverage.UnitFailures) > 0 {
			unit = "fail"
		}
		args = append(args, "watcher_diff_coverage="+r.Coverage.metaValue(), "watcher_coverage_base="+r.Coverage.Base, "watcher_unit_tests="+unit)
	}
	if out, err := w.Run(ctx, w.RepoDir, "amux", args...); err != nil {
		w.logf("amux meta set failed: %v %s", err, strings.TrimSpace(string(out)))
	}
}

func (w *Watcher) lastTested() string {
	data, err := os.ReadFile(w.StatePath)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(data))
}

func (w *Watcher) saveLastTested(sha string) error {
	if err := os.WriteFile(w.StatePath, []byte(sha+"\n"), 0o644); err != nil {
		return fmt.Errorf("saving watcher state: %w", err)
	}
	return nil
}

func (w *Watcher) saveOutput(sha string, out []byte) {
	if w.OutputDir == "" {
		return
	}
	if err := os.MkdirAll(w.OutputDir, 0o755); err != nil {
		w.logf("saving test output: %v", err)
		return
	}
	path := filepath.Join(w.OutputDir, sha+".json")
	if err := os.WriteFile(path, out, 0o644); err != nil {
		w.logf("saving test output: %v", err)
	}
}

func (w *Watcher) logf(format string, args ...any) {
	fmt.Fprintf(w.Log, "%s %s\n", w.Now().Format(time.RFC3339), fmt.Sprintf(format, args...))
}

// Loop ticks every interval until ctx is cancelled.
func (w *Watcher) Loop(ctx context.Context, interval time.Duration) error {
	for {
		if _, err := w.Tick(ctx); err != nil {
			if errors.Is(err, context.Canceled) {
				return nil
			}
			w.logf("error (will retry): %v", err)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(interval):
		}
	}
}
