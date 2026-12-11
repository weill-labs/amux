package mainwatcher

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/weill-labs/amux/internal/diffcoverage"
)

// threeLineDiff adds lines 3-5 of a.go.
const threeLineDiff = `diff --git a/a.go b/a.go
--- a/a.go
+++ b/a.go
@@ -2,0 +3,3 @@
+	x := 1
+	y := 2
+	z := 3
`

// Unit tests cover line 3 and integration tests line 4; line 5 is in a
// block neither covers.
const (
	unitProfileLine3  = "mode: set\nexample.com/m/a.go:3.2,3.9 1 1\nexample.com/m/a.go:4.2,4.9 1 0\nexample.com/m/a.go:5.2,5.9 1 0\n"
	integProfileLine4 = "mode: atomic\nexample.com/m/a.go:3.2,3.9 1 0\nexample.com/m/a.go:4.2,4.9 1 7\n"
)

func newCoverageWatcher(t *testing.T, f *fakeRepo, lastTested string) *Watcher {
	t.Helper()
	w, _ := newTestWatcher(t, f, lastTested)
	w.Coverage = true
	w.GoPath = "/sdk/go/bin:/usr/bin"
	return w
}

func TestTickReportsMergedDiffCoverage(t *testing.T) {
	t.Parallel()

	f := &fakeRepo{
		newest: "c2", suite: []string{"TestA"},
		landed:      map[string][]string{"c1..c2": {"c2"}},
		unitProfile: unitProfileLine3, integProfile: integProfileLine4, diff: threeLineDiff,
	}
	w := newCoverageWatcher(t, f, "c1")
	report, err := w.Tick(context.Background())
	if err != nil || report == nil {
		t.Fatalf("Tick = %v, %v", report, err)
	}

	cov := report.Coverage
	if cov == nil || cov.Err != "" || cov.Covered != 2 || cov.Executable != 3 || cov.Base != "c1" {
		t.Fatalf("coverage = %+v, want 2/3 lines vs c1", cov)
	}
	if got, want := report.Task(), "main-watcher: green at c2; diff cov 67% LOW"; got != want {
		t.Fatalf("Task = %q, want %q", got, want)
	}
	coverDir := filepath.Join(w.OutputDir, "c2-gocoverdir")
	assertCalled(t, f.calls, "lockf -k /tmp/amux-itest.lock env AMUX_ITEST_LOCK_HELD=1 GOCOVERDIR="+coverDir+" go test -json -parallel 2 ./test")
	assertCalled(t, f.calls, "env PATH=/sdk/go/bin:/usr/bin go test -covermode=set -coverprofile="+filepath.Join(w.OutputDir, "c2-unit.cover")+" ./internal/... ./cmd/...")
	assertCalled(t, f.calls, "env PATH=/sdk/go/bin:/usr/bin go tool covdata textfmt -i="+filepath.Join(coverDir, "TestA")+" -o="+filepath.Join(w.OutputDir, "c2-integration.cover"))
	assertCalled(t, f.calls, "git diff --unified=0 c1...c2 --")
	assertCalled(t, f.calls, "amux meta set pane-9 task=main-watcher: green at c2; diff cov 67% LOW watcher_status=green watcher_commit=c2 watcher_diff_coverage=66.7 watcher_coverage_base=c1 watcher_unit_tests=pass")

	lines := strings.Join(report.Lines(), "\n")
	for _, want := range []string{
		"diff coverage vs c1: 66.7% (2/3 changed lines, unit + integration, 0s) BELOW the 70% target",
		"uncovered a.go:5: z := 3",
	} {
		if !strings.Contains(lines, want) {
			t.Fatalf("report lines missing %q:\n%s", want, lines)
		}
	}

	merged, err := os.ReadFile(filepath.Join(w.OutputDir, "c2.cover"))
	if err != nil {
		t.Fatal(err)
	}
	if want := "mode: set\nexample.com/m/a.go:3.2,3.9 1 1\nexample.com/m/a.go:4.2,4.9 1 7\nexample.com/m/a.go:5.2,5.9 1 0\n"; string(merged) != want {
		t.Fatalf("merged profile =\n%s\nwant\n%s", merged, want)
	}
	for _, gone := range []string{coverDir, filepath.Join(w.OutputDir, "c2-unit.cover"), filepath.Join(w.OutputDir, "c2-integration.cover")} {
		if _, err := os.Stat(gone); !os.IsNotExist(err) {
			t.Fatalf("%s left behind (err %v)", gone, err)
		}
	}
}

func TestTickCoverageAtTarget(t *testing.T) {
	t.Parallel()

	// Unit tests alone, no integration data: 2 of 3 lines with a 60% target.
	f := &fakeRepo{
		newest: "c2", suite: []string{"TestA"},
		unitProfile: "mode: set\nexample.com/m/a.go:3.2,4.9 2 1\nexample.com/m/a.go:5.2,5.9 1 0\n", diff: threeLineDiff,
	}
	w := newCoverageWatcher(t, f, "")
	w.CoverageTarget = 60
	report, err := w.Tick(context.Background())
	if err != nil || report == nil {
		t.Fatalf("Tick = %v, %v", report, err)
	}
	if got, want := report.Task(), "main-watcher: green at c2; diff cov 67%"; got != want {
		t.Fatalf("Task = %q, want %q", got, want)
	}
	// With no last tested commit, the diff starts at the commit's parent.
	assertCalled(t, f.calls, "git diff --unified=0 c2^...c2 --")
	for _, call := range f.calls {
		if strings.Contains(call, "covdata") {
			t.Fatalf("ran covdata with no integration coverage: %s", call)
		}
	}
	if strings.Contains(strings.Join(report.Lines(), "\n"), "BELOW") {
		t.Fatalf("report flags coverage at target:\n%s", strings.Join(report.Lines(), "\n"))
	}
}

func TestTickCoverageWithNoGoLines(t *testing.T) {
	t.Parallel()

	f := &fakeRepo{
		newest: "c2", suite: []string{"TestA"},
		unitProfile: unitProfileLine3,
		diff:        "diff --git a/README.md b/README.md\n--- a/README.md\n+++ b/README.md\n@@ -1,0 +2 @@\n+docs\n",
	}
	w := newCoverageWatcher(t, f, "c1")
	report, err := w.Tick(context.Background())
	if err != nil || report == nil {
		t.Fatalf("Tick = %v, %v", report, err)
	}
	if got, want := report.Task(), "main-watcher: green at c2"; got != want {
		t.Fatalf("Task = %q, want %q", got, want)
	}
	if lines := strings.Join(report.Lines(), "\n"); !strings.Contains(lines, "diff coverage vs c1: no executable changed Go lines") {
		t.Fatalf("report lines:\n%s", lines)
	}
	assertCalled(t, f.calls, "amux meta set pane-9 task=main-watcher: green at c2 watcher_status=green watcher_commit=c2 watcher_diff_coverage=none watcher_coverage_base=c1 watcher_unit_tests=pass")
}

func TestTickCoverageReportsUnitFailuresAndKeepsTheirProfile(t *testing.T) {
	t.Parallel()

	// The coverage run has no -race, so it runs the full randomized tests
	// that scale down under the race detector; their failures must show.
	f := &fakeRepo{
		newest: "c2", suite: []string{"TestA"},
		unitProfile: unitProfileLine3, unitFailKeep: true, diff: threeLineDiff,
		unitOutput: "--- FAIL: TestScrollbackRoundTripsCells (0.20s)\n    store_test.go:84: seed 17: Len() = 3, want 4\n" +
			"FAIL\nFAIL\texample.com/m/internal/vt\t1.2s\nok  \texample.com/m/internal/mux\t0.4s\n",
	}
	w := newCoverageWatcher(t, f, "c1")
	report, err := w.Tick(context.Background())
	if err != nil || report == nil {
		t.Fatalf("Tick = %v, %v", report, err)
	}
	if cov := report.Coverage; cov.Err != "" || cov.Covered != 1 || cov.Executable != 3 {
		t.Fatalf("coverage = %+v, want 1/3 from the unit profile", cov)
	}
	if got, want := report.Task(), "main-watcher: green at c2; UNIT TESTS FAILED: 1; diff cov 33% LOW"; got != want {
		t.Fatalf("Task = %q, want %q", got, want)
	}
	if lines := strings.Join(report.Lines(), "\n"); !strings.Contains(lines, "unit tests failed in the non-race coverage run: example.com/m/internal/vt TestScrollbackRoundTripsCells") {
		t.Fatalf("report lines:\n%s", lines)
	}
	assertCalled(t, f.calls, "amux meta set pane-9 task=main-watcher: green at c2; UNIT TESTS FAILED: 1; diff cov 33% LOW watcher_status=green watcher_commit=c2 watcher_diff_coverage=33.3 watcher_coverage_base=c1 watcher_unit_tests=fail")
}

func TestUnitFailures(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		out  string
		want []string
	}{
		{
			name: "failed tests attributed to their package, subtests rolled up",
			out: "--- FAIL: TestA (0.1s)\n    --- FAIL: TestA/sub (0.0s)\n--- FAIL: TestB (0.1s)\nFAIL\nFAIL\tm/p\t0.3s\n" +
				"--- FAIL: TestC (0.1s)\nFAIL\nFAIL\tm/q\t0.1s\n",
			want: []string{"m/p TestA", "m/p TestB", "m/q TestC"},
		},
		{name: "build failure has no failed test", out: "# m/r\nr.go:3: undefined: x\nFAIL\tm/r [build failed]\n", want: []string{"m/r"}},
		{name: "setup failure", out: "FAIL\tm/s [setup failed]\n", want: []string{"m/s"}},
		{name: "all passed", out: "ok  \tm/p\t0.1s\n", want: nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := unitFailures([]byte(tt.out)); strings.Join(got, ";") != strings.Join(tt.want, ";") {
				t.Fatalf("unitFailures = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestTickCoverageWithLockHeld(t *testing.T) {
	t.Parallel()

	f := &fakeRepo{newest: "c2", suite: []string{"TestA"}, unitProfile: unitProfileLine3, diff: threeLineDiff}
	w := newCoverageWatcher(t, f, "c1")
	w.LockHeld = true
	w.GoPath = ""
	if _, err := w.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	assertCalled(t, f.calls, "env GOCOVERDIR="+filepath.Join(w.OutputDir, "c2-gocoverdir")+" go test -json -parallel 2 ./test")
	assertCalled(t, f.calls, "go test -covermode=set -coverprofile="+filepath.Join(w.OutputDir, "c2-unit.cover")+" ./internal/... ./cmd/...")
}

func TestTickCoverageErrorsAreReportedNotFatal(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		setup   func(*fakeRepo)
		wantErr string
	}{
		{name: "unit run fails", setup: func(f *fakeRepo) { f.unitErr = true }, wantErr: "unit coverage run failed: exit status 1: build failed"},
		{name: "covdata fails", setup: func(f *fakeRepo) { f.integProfile = "unused"; f.covdataErr = true }, wantErr: "converting integration coverage: exit status 1: covdata: bad file"},
		{name: "malformed profile", setup: func(f *fakeRepo) { f.unitProfile = "mode: set\nnot a profile line\n" }, wantErr: "malformed profile line"},
		{name: "malformed count", setup: func(f *fakeRepo) { f.unitProfile = "mode: set\na.go:1.1,1.2 1 x\n" }, wantErr: "malformed count"},
		{name: "git diff fails", setup: func(f *fakeRepo) { f.diffErr = true }, wantErr: "git diff c1...c2: exit status 128: fatal: bad revision"},
		{name: "no go.mod", setup: func(f *fakeRepo) { f.noGoMod = true }, wantErr: "reading module path"},
		{name: "unparseable diff", setup: func(f *fakeRepo) { f.diff = "+++ b/a.go\n@@ -1 +x @@\n+y\n" }, wantErr: "analyzing diff coverage"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			f := &fakeRepo{newest: "c2", suite: []string{"TestA"}, unitProfile: unitProfileLine3, diff: threeLineDiff}
			tt.setup(f)
			w := newCoverageWatcher(t, f, "c1")
			report, err := w.Tick(context.Background())
			if err != nil || report == nil {
				t.Fatalf("Tick = %v, %v; coverage errors must not fail the tick", report, err)
			}
			if report.Status() != "green" {
				t.Fatalf("status = %s, want green", report.Status())
			}
			if cov := report.Coverage; cov == nil || !strings.Contains(cov.Err, tt.wantErr) {
				t.Fatalf("coverage = %+v, want error containing %q", cov, tt.wantErr)
			}
			unitTask, unitMeta := "", "pass"
			if f.unitErr {
				unitTask, unitMeta = "; UNIT TESTS FAILED: 1", "fail"
			}
			if got, want := report.Task(), "main-watcher: green at c2"+unitTask+"; diff cov: error"; got != want {
				t.Fatalf("Task = %q, want %q", got, want)
			}
			if lines := strings.Join(report.Lines(), "\n"); !strings.Contains(lines, "diff coverage vs c1: not measured: ") {
				t.Fatalf("report lines:\n%s", lines)
			}
			assertCalled(t, f.calls, "amux meta set pane-9 task=main-watcher: green at c2"+unitTask+"; diff cov: error watcher_status=green watcher_commit=c2 watcher_diff_coverage=error watcher_coverage_base=c1 watcher_unit_tests="+unitMeta)
		})
	}
}

func TestTickCoverageDirUnwritable(t *testing.T) {
	t.Parallel()

	f := &fakeRepo{newest: "c2", suite: []string{"TestA"}}
	w := newCoverageWatcher(t, f, "c1")
	// A file where the output directory should be.
	if err := os.WriteFile(w.OutputDir, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := w.Tick(context.Background()); err == nil || !strings.Contains(err.Error(), "creating coverage dir") {
		t.Fatalf("Tick error = %v, want coverage dir error", err)
	}
}

func TestCoverageResultLinesTruncatesUncovered(t *testing.T) {
	t.Parallel()

	c := CoverageResult{Base: "0123456789abc", Executable: 12, Duration: 1500 * time.Millisecond}
	for i := range 12 {
		c.Uncovered = append(c.Uncovered, uncoveredLine(i))
	}
	lines := c.lines(70)
	if got, want := lines[0], "  diff coverage vs 012345678: 0.0% (0/12 changed lines, unit + integration, 2s) BELOW the 70% target"; got != want {
		t.Fatalf("first line = %q, want %q", got, want)
	}
	if len(lines) != 1+maxUncoveredLogged+1 || lines[len(lines)-1] != "    ... 2 more uncovered lines" {
		t.Fatalf("lines =\n%s", strings.Join(lines, "\n"))
	}
}

func TestCoverageResultBelow(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		c    CoverageResult
		want bool
	}{
		{name: "under target", c: CoverageResult{Covered: 1, Executable: 2}, want: true},
		{name: "at target", c: CoverageResult{Covered: 7, Executable: 10}},
		{name: "no executable lines", c: CoverageResult{}},
		{name: "not measured", c: CoverageResult{Err: "boom", Executable: 2}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := tt.c.Below(70); got != tt.want {
				t.Fatalf("Below(70) = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestCoverDataDirs(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	for _, f := range []string{"covmeta.1", "TestA/covcounters.1", "TestA/covmeta.1", "TestB/notes.txt", "TestC/sub/covcounters.2"} {
		path := filepath.Join(dir, f)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	got, err := coverDataDirs(dir)
	want := []string{dir, filepath.Join(dir, "TestA"), filepath.Join(dir, "TestC", "sub")}
	if err != nil || strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("coverDataDirs = %v, %v; want %v", got, err, want)
	}

	if got, err := coverDataDirs(filepath.Join(dir, "missing")); err != nil || len(got) != 0 {
		t.Fatalf("coverDataDirs(missing) = %v, %v; want none", got, err)
	}
}

func TestCoverDataDirsUnreadable(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	sub := filepath.Join(dir, "TestA")
	if err := os.Mkdir(sub, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(sub, 0o755) })
	if _, err := coverDataDirs(dir); err == nil {
		t.Fatal("coverDataDirs on an unreadable subdirectory = nil error")
	}
}

func TestMergeProfilesMissingFile(t *testing.T) {
	t.Parallel()

	if _, err := mergeProfiles(filepath.Join(t.TempDir(), "missing")); err == nil {
		t.Fatal("mergeProfiles(missing) = nil error")
	}
}

func TestModulePath(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	goMod := filepath.Join(dir, "go.mod")
	if err := os.WriteFile(goMod, []byte("// comment\ngo 1.26\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := modulePath(goMod); err == nil || !strings.Contains(err.Error(), "no module line") {
		t.Fatalf("modulePath without module line: err = %v", err)
	}
}

func uncoveredLine(i int) diffcoverage.ChangedLine {
	return diffcoverage.ChangedLine{File: "a.go", Line: i + 1, Text: fmt.Sprintf("x%d()", i)}
}
