package mainwatcher

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

// fakeRepo scripts the commands the watcher runs.
type fakeRepo struct {
	t        *testing.T
	newest   string
	landed   map[string][]string // "last..newest" -> commits
	fetchErr bool
	// fails reports whether test fails at commit on the given run (0-based,
	// counted per test across the whole watcher run).
	fails    func(commit, test string, run int) bool
	suite    []string // top-level tests in the suite
	buildErr bool     // the suite fails to build at newest

	// Coverage: the unit run's profile (unitErr fails it and writes none),
	// the integration profile covdata writes (also makes the suite run
	// leave coverage data in GOCOVERDIR), and the diff the watcher analyzes.
	unitProfile  string
	unitErr      bool
	unitFailKeep bool   // unit run fails but still writes its profile
	unitOutput   string // the unit run's output when it fails
	integProfile string
	covdataErr   bool
	diff         string
	diffErr      bool
	noGoMod      bool

	worktree string
	current  string
	runs     map[string]int
	calls    []string
}

// goArgs strips a leading `env VAR=... go` or `lockf -k LOCK env VAR=... go`
// and returns the go arguments and the env assignments.
func goArgs(name string, args []string) (goArgs, env []string) {
	if name == "go" {
		return args, nil
	}
	for i, a := range args {
		if a == "go" {
			return args[i+1:], env
		}
		if strings.Contains(a, "=") {
			env = append(env, a)
		}
	}
	return nil, env
}

func flagValue(args []string, prefix string) string {
	for _, a := range args {
		if v, ok := strings.CutPrefix(a, prefix); ok {
			return v
		}
	}
	return ""
}

func (f *fakeRepo) goCommand(name string, args []string) ([]byte, error) {
	goargs, env := goArgs(name, args)
	switch {
	case len(goargs) > 1 && goargs[0] == "test" && flagValue(goargs, "-coverprofile=") != "":
		if f.unitErr {
			return []byte("FAIL\nbuild failed"), errors.New("exit status 1")
		}
		if err := os.WriteFile(flagValue(goargs, "-coverprofile="), []byte(f.unitProfile), 0o644); err != nil {
			f.t.Fatal(err)
		}
		if f.unitFailKeep {
			return []byte(f.unitOutput), errors.New("exit status 1")
		}
		return nil, nil
	case len(goargs) > 1 && goargs[0] == "tool" && goargs[1] == "covdata":
		if f.covdataErr {
			return []byte("covdata: bad file"), errors.New("exit status 1")
		}
		return nil, os.WriteFile(flagValue(goargs, "-o="), []byte(f.integProfile), 0o644)
	}
	if dir := flagValue(env, "GOCOVERDIR="); dir != "" && f.integProfile != "" {
		perTest := filepath.Join(dir, "TestA")
		if err := os.MkdirAll(perTest, 0o755); err != nil {
			f.t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(perTest, "covcounters.1"), []byte("x"), 0o644); err != nil {
			f.t.Fatal(err)
		}
	}
	return f.goTest(goargs), nil
}

func (f *fakeRepo) run(_ context.Context, dir, name string, args ...string) ([]byte, error) {
	call := name + " " + strings.Join(args, " ")
	f.calls = append(f.calls, call)
	switch {
	case name == "git" && args[0] == "fetch":
		if f.fetchErr {
			return []byte("ssh: connect to host github.com: timed out"), errors.New("exit status 128")
		}
		return nil, nil
	case name == "git" && args[0] == "rev-parse":
		return []byte(f.newest + "\n"), nil
	case name == "git" && args[0] == "rev-list":
		if commits, ok := f.landed[args[2]]; ok {
			return []byte(strings.Join(commits, "\n") + "\n"), nil
		}
		return nil, errors.New("unknown revision")
	case name == "git" && args[0] == "log":
		return []byte("subject of " + args[len(args)-1] + "\n"), nil
	case name == "git" && args[0] == "worktree":
		if err := os.MkdirAll(f.worktree, 0o755); err != nil {
			f.t.Fatal(err)
		}
		if !f.noGoMod {
			if err := os.WriteFile(filepath.Join(f.worktree, "go.mod"), []byte("module example.com/m\n\ngo 1.26\n"), 0o644); err != nil {
				f.t.Fatal(err)
			}
		}
		return nil, os.WriteFile(filepath.Join(f.worktree, ".git"), []byte("gitdir: x\n"), 0o644)
	case name == "git" && args[0] == "checkout":
		if dir != f.worktree {
			f.t.Fatalf("checkout in %s, want only the watcher worktree %s", dir, f.worktree)
		}
		f.current = args[len(args)-1]
		return nil, nil
	case name == "git" && args[0] == "clean":
		return nil, nil
	case name == "git" && args[0] == "diff":
		if f.diffErr {
			return []byte("fatal: bad revision"), errors.New("exit status 128")
		}
		return []byte(f.diff), nil
	case name == "lockf" || name == "go" || name == "env":
		return f.goCommand(name, args)
	case name == "amux":
		return nil, nil
	}
	f.t.Fatalf("unexpected command: %s", call)
	return nil, nil
}

func (f *fakeRepo) goTest(args []string) []byte {
	tests := f.suite
	for i, a := range args {
		if a == "-run" {
			tests = strings.Split(strings.Trim(args[i+1], "^()$"), "|")
		}
	}
	if f.buildErr && f.current == f.newest {
		return []byte("# build failed\n" + string(jsonEvents("fail")))
	}
	var events []string
	failed := false
	for _, test := range tests {
		run := f.runs[test]
		f.runs[test]++
		if f.fails != nil && f.fails(f.current, test, run) {
			events = append(events, "fail "+test)
			failed = true
		} else {
			events = append(events, "pass "+test)
		}
	}
	if failed {
		events = append(events, "fail")
	}
	return jsonEvents(events...)
}

func newTestWatcher(t *testing.T, f *fakeRepo, lastTested string) (*Watcher, *bytes.Buffer) {
	t.Helper()
	dir := t.TempDir()
	f.t = t
	f.worktree = filepath.Join(dir, "wt")
	f.runs = map[string]int{}
	state := filepath.Join(dir, "state")
	if lastTested != "" {
		if err := os.WriteFile(state, []byte(lastTested+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	var log bytes.Buffer
	now := time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)
	return &Watcher{
		Config: Config{
			RepoDir:     filepath.Join(dir, "repo"),
			WorktreeDir: f.worktree,
			LockPath:    "/tmp/amux-itest.lock",
			StatePath:   state,
			OutputDir:   filepath.Join(dir, "out"),
			Pane:        "pane-9",
			SuiteArgs:   []string{"-parallel", "2"},
			Reruns:      3,
		},
		Run: f.run,
		Now: func() time.Time { return now },
		Log: &log,
	}, &log
}

func TestTickSkipsCommitAlreadyTested(t *testing.T) {
	t.Parallel()

	f := &fakeRepo{newest: "c2", suite: []string{"TestA"}}
	w, _ := newTestWatcher(t, f, "c2")
	report, err := w.Tick(context.Background())
	if err != nil || report != nil {
		t.Fatalf("Tick = %v, %v; want nothing new", report, err)
	}
	if got := strings.Join(f.calls, "; "); got != "git fetch -q origin main; git rev-parse origin/main" {
		t.Fatalf("calls = %q, want only fetch and rev-parse", got)
	}
}

func TestTickSurvivesFetchErrors(t *testing.T) {
	t.Parallel()

	f := &fakeRepo{newest: "c2", fetchErr: true}
	w, log := newTestWatcher(t, f, "c1")
	report, err := w.Tick(context.Background())
	if err != nil || report != nil {
		t.Fatalf("Tick = %v, %v; want a logged, retried fetch failure", report, err)
	}
	if !strings.Contains(log.String(), "fetch failed (will retry)") {
		t.Fatalf("log = %q, want the fetch failure", log)
	}
}

func TestTickGreen(t *testing.T) {
	t.Parallel()

	f := &fakeRepo{newest: "c2", suite: []string{"TestA", "TestB"}, landed: map[string][]string{"c1..c2": {"c2"}}}
	w, log := newTestWatcher(t, f, "c1")
	report, err := w.Tick(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if got := report.Status(); got != "green" {
		t.Fatalf("Status = %s, want green", got)
	}
	wantSuite := "lockf -k /tmp/amux-itest.lock env AMUX_ITEST_LOCK_HELD=1 go test -json -parallel 2 ./test"
	assertCalled(t, f.calls, wantSuite)
	assertCalled(t, f.calls, "amux meta set pane-9 task=main-watcher: green at c2 watcher_status=green watcher_commit=c2")
	if got := w.lastTested(); got != "c2" {
		t.Fatalf("state = %q, want c2", got)
	}
	if !strings.Contains(log.String(), "GREEN c2 c2 (2 passed, 0s) subject of c2") {
		t.Fatalf("log = %q, want the green line", log)
	}
	if _, err := os.Stat(filepath.Join(w.OutputDir, "c2.json")); err != nil {
		t.Fatalf("suite output not saved: %v", err)
	}
	// The next tick has nothing new.
	if report, _ := w.Tick(context.Background()); report != nil {
		t.Fatalf("second Tick = %+v, want nothing new", report)
	}
}

func TestTickClassifiesFlakesAndBreaks(t *testing.T) {
	t.Parallel()

	f := &fakeRepo{
		newest: "c2",
		suite:  []string{"TestBroken", "TestFlake", "TestFlaky", "TestOK"},
		landed: map[string][]string{"c1..c2": {"c2"}},
		fails: func(_, test string, run int) bool {
			switch test {
			case "TestBroken":
				return true
			case "TestFlake":
				return run == 0 // fails only in the full suite
			case "TestFlaky":
				return run%2 == 0 // suite fails, then pass/fail/pass
			}
			return false
		},
	}
	w, log := newTestWatcher(t, f, "c1")
	report, err := w.Tick(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want := []TestVerdict{
		{Test: "TestBroken", Verdict: VerdictBreak, Fails: 3},
		{Test: "TestFlake", Verdict: VerdictFlake, Passes: 3},
		{Test: "TestFlaky", Verdict: VerdictFlaky, Passes: 2, Fails: 1},
	}
	if !reflect.DeepEqual(report.Verdicts, want) {
		t.Fatalf("Verdicts = %+v, want %+v", report.Verdicts, want)
	}
	if got := report.Status(); got != "red" {
		t.Fatalf("Status = %s, want red", got)
	}
	if got, want := report.Task(), "main-watcher: RED at c2: c2 broke TestBroken"; got != want {
		t.Fatalf("Task = %q, want %q", got, want)
	}
	if report.FirstBad != "" {
		t.Fatalf("FirstBad = %q, want no bisect for a single commit", report.FirstBad)
	}
	assertCalled(t, f.calls, "lockf -k /tmp/amux-itest.lock env AMUX_ITEST_LOCK_HELD=1 go test -json -count=1 -run ^(TestBroken)$ ./test")
	if !strings.Contains(log.String(), "TestBroken break (3/3 reruns failed)") {
		t.Fatalf("log = %q, want the break verdict", log)
	}
}

func TestTickFlakesOnlyIsFlakyNotRed(t *testing.T) {
	t.Parallel()

	f := &fakeRepo{
		newest: "c2",
		suite:  []string{"TestFlake"},
		landed: map[string][]string{"c1..c2": {"c2"}},
		fails:  func(_, _ string, run int) bool { return run == 0 },
	}
	w, _ := newTestWatcher(t, f, "c1")
	report, err := w.Tick(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if got, want := report.Task(), "main-watcher: flaky at c2: 1 flaky tests"; got != want {
		t.Fatalf("Task = %q, want %q", got, want)
	}
}

func TestTickBisectsBreakAcrossLandedCommits(t *testing.T) {
	t.Parallel()

	order := map[string]int{"c2": 2, "c3": 3, "c4": 4, "c5": 5}
	f := &fakeRepo{
		newest: "c5",
		suite:  []string{"TestBroken", "TestOK"},
		landed: map[string][]string{"c1..c5": {"c2", "c3", "c4", "c5"}},
		fails: func(commit, test string, _ int) bool {
			return test == "TestBroken" && order[commit] >= 4
		},
	}
	w, log := newTestWatcher(t, f, "c1")
	report, err := w.Tick(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if report.FirstBad != "c4" {
		t.Fatalf("FirstBad = %q, want c4", report.FirstBad)
	}
	if got, want := report.Task(), "main-watcher: RED at c5: c4 broke TestBroken"; got != want {
		t.Fatalf("Task = %q, want %q", got, want)
	}
	if !strings.Contains(log.String(), "first bad commit: c4 subject of c4") {
		t.Fatalf("log = %q, want the first bad commit", log)
	}
}

func TestTickReportsBuildFailure(t *testing.T) {
	t.Parallel()

	f := &fakeRepo{newest: "c2", suite: []string{"TestA"}, buildErr: true, landed: map[string][]string{"c1..c2": {"c2"}}}
	w, log := newTestWatcher(t, f, "c1")
	report, err := w.Tick(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if got, want := report.Task(), "main-watcher: RED at c2: build or crash"; got != want {
		t.Fatalf("Task = %q, want %q", got, want)
	}
	if len(report.Verdicts) != 0 {
		t.Fatalf("Verdicts = %+v, want no reruns for a build failure", report.Verdicts)
	}
	if !strings.Contains(log.String(), "build failure or crash") {
		t.Fatalf("log = %q, want the build failure note", log)
	}
}

func TestTickWithLockHeldRunsGoDirectly(t *testing.T) {
	t.Parallel()

	f := &fakeRepo{newest: "c2", suite: []string{"TestA"}}
	w, _ := newTestWatcher(t, f, "")
	w.LockHeld = true
	w.Pane = ""
	if _, err := w.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	assertCalled(t, f.calls, "go test -json -parallel 2 ./test")
	for _, call := range f.calls {
		if strings.HasPrefix(call, "lockf") || strings.HasPrefix(call, "amux") {
			t.Fatalf("unexpected call %q with the lock held and no pane", call)
		}
	}
}

func TestTickUnknownLastTestedFallsBackToNewest(t *testing.T) {
	t.Parallel()

	// rev-list fails for a last-tested commit the repository no longer has.
	f := &fakeRepo{newest: "c2", suite: []string{"TestA"}, landed: map[string][]string{}}
	w, _ := newTestWatcher(t, f, "gone")
	report, err := w.Tick(context.Background())
	if err != nil || report == nil || report.Commit != "c2" {
		t.Fatalf("Tick = %+v, %v; want c2 tested", report, err)
	}
}

func TestLoopStopsWhenCancelled(t *testing.T) {
	t.Parallel()

	f := &fakeRepo{newest: "c2", suite: []string{"TestA"}}
	w, _ := newTestWatcher(t, f, "c2")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := w.Loop(ctx, time.Hour); err != nil {
		t.Fatalf("Loop = %v, want nil after cancel", err)
	}
}

func assertCalled(t *testing.T, calls []string, want string) {
	t.Helper()
	for _, c := range calls {
		if c == want {
			return
		}
	}
	t.Fatalf("missing call %q in:\n%s", want, strings.Join(calls, "\n"))
}

func TestTickErrors(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		failCmd string // command prefix that fails
		setup   func(w *Watcher)
		wantErr string // "" means Tick succeeds
		wantLog string
	}{
		{name: "rev-parse fails", failCmd: "git rev-parse", wantErr: "resolving origin/main"},
		{name: "worktree add fails", failCmd: "git worktree", wantErr: "creating watcher worktree"},
		{name: "checkout fails", failCmd: "git checkout", wantErr: "checking out c2"},
		{name: "clean fails", failCmd: "git clean", wantErr: "cleaning watcher worktree"},
		{name: "amux meta fails", failCmd: "amux", wantLog: "amux meta set failed"},
		{
			name:    "state file unwritable",
			setup:   func(w *Watcher) { w.StatePath = filepath.Join(w.OutputDir, "missing-dir", "state") },
			wantErr: "saving watcher state",
		},
		{
			name: "output dir unwritable",
			setup: func(w *Watcher) {
				w.OutputDir = filepath.Join(w.StatePath+"-file", "out")
				if err := os.WriteFile(w.StatePath+"-file", nil, 0o644); err != nil {
					panic(err)
				}
			},
			wantLog: "saving test output",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			f := &fakeRepo{newest: "c2", suite: []string{"TestA"}}
			w, log := newTestWatcher(t, f, "")
			if tt.setup != nil {
				tt.setup(w)
			}
			if tt.failCmd != "" {
				run := w.Run
				w.Run = func(ctx context.Context, dir, name string, args ...string) ([]byte, error) {
					if strings.HasPrefix(name+" "+strings.Join(args, " "), tt.failCmd) {
						return []byte("boom"), errors.New("exit status 1")
					}
					return run(ctx, dir, name, args...)
				}
			}
			_, err := w.Tick(context.Background())
			if tt.wantErr == "" && err != nil {
				t.Fatalf("Tick error = %v, want success", err)
			}
			if tt.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tt.wantErr)) {
				t.Fatalf("Tick error = %v, want it to contain %q", err, tt.wantErr)
			}
			if !strings.Contains(log.String(), tt.wantLog) {
				t.Fatalf("log = %q, want it to contain %q", log, tt.wantLog)
			}
		})
	}
}

func TestLoopLogsTickErrorsAndKeepsGoing(t *testing.T) {
	t.Parallel()

	f := &fakeRepo{newest: "c2", suite: []string{"TestA"}}
	w, log := newTestWatcher(t, f, "")
	ctx, cancel := context.WithCancel(context.Background())
	ticks := 0
	w.Run = func(ctx context.Context, dir, name string, args ...string) ([]byte, error) {
		if name == "git" && args[0] == "rev-parse" {
			ticks++
			if ticks == 2 {
				cancel()
			}
			return nil, errors.New("exit status 1")
		}
		return f.run(ctx, dir, name, args...)
	}
	if err := w.Loop(ctx, time.Millisecond); err != nil {
		t.Fatalf("Loop = %v", err)
	}
	if ticks < 2 || !strings.Contains(log.String(), "error (will retry)") {
		t.Fatalf("ticks = %d, log = %q; want a logged error and a second tick", ticks, log)
	}
}

func TestShortSHA(t *testing.T) {
	t.Parallel()

	if got := shortSHA("0123456789abcdef"); got != "012345678" {
		t.Errorf("shortSHA = %q", got)
	}
	if got := shortSHA("abc"); got != "abc" {
		t.Errorf("shortSHA(short) = %q", got)
	}
}
