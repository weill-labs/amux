package mainwatcher

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/weill-labs/amux/internal/diffcoverage"
)

// DefaultCoverageTarget is the diff coverage the watcher flags commits under.
const DefaultCoverageTarget = 70.0

// maxUncoveredLogged bounds how many uncovered lines one report logs.
const maxUncoveredLogged = 10

// CoverageResult is the diff coverage of the commits tested in one run,
// measured from unit and integration tests together.
type CoverageResult struct {
	// Base is the commit the diff starts from: the last commit tested, or
	// the tested commit's parent.
	Base       string
	Covered    int
	Executable int
	Uncovered  []diffcoverage.ChangedLine
	// UnitFailures lists the unit tests (or packages, for build failures)
	// that failed in the coverage run. That run has no -race, so it is the
	// only automatic run of the full randomized tests that scale down under
	// the race detector in the pre-push hook.
	UnitFailures []string
	// Err says why coverage could not be measured; the other fields are
	// then empty.
	Err string
	// Duration is the time spent on coverage beyond the suite run itself:
	// the unit test run, the merge and the analysis.
	Duration time.Duration
}

// Percent is the share of executable changed lines covered.
func (c CoverageResult) Percent() float64 {
	return diffcoverage.Result{CoveredLines: c.Covered, ExecutableLines: c.Executable}.Percent()
}

// Below reports whether measured coverage is under target. Failed
// measurements and diffs without executable lines are never below.
func (c CoverageResult) Below(target float64) bool {
	return c.Err == "" && c.Executable > 0 && c.Percent() < target
}

// metaValue is the watcher_diff_coverage pane meta value.
func (c CoverageResult) metaValue() string {
	switch {
	case c.Err != "":
		return "error"
	case c.Executable == 0:
		return "none"
	default:
		return fmt.Sprintf("%.1f", c.Percent())
	}
}

// taskSuffix is appended to the pane task.
func (c CoverageResult) taskSuffix(target float64) string {
	unit := ""
	if len(c.UnitFailures) > 0 {
		unit = fmt.Sprintf("; UNIT TESTS FAILED: %d", len(c.UnitFailures))
	}
	return unit + c.coverageSuffix(target)
}

func (c CoverageResult) coverageSuffix(target float64) string {
	switch {
	case c.Err != "":
		return "; diff cov: error"
	case c.Executable == 0:
		return ""
	case c.Below(target):
		return fmt.Sprintf("; diff cov %.0f%% LOW", c.Percent())
	default:
		return fmt.Sprintf("; diff cov %.0f%%", c.Percent())
	}
}

func (c CoverageResult) lines(target float64) []string {
	var unit []string
	if len(c.UnitFailures) > 0 {
		unit = append(unit, fmt.Sprintf("  unit tests failed in the non-race coverage run: %s", strings.Join(c.UnitFailures, ", ")))
	}
	return append(unit, c.coverageLines(target)...)
}

func (c CoverageResult) coverageLines(target float64) []string {
	base := shortSHA(c.Base)
	switch {
	case c.Err != "":
		return []string{fmt.Sprintf("  diff coverage vs %s: not measured: %s", base, c.Err)}
	case c.Executable == 0:
		return []string{fmt.Sprintf("  diff coverage vs %s: no executable changed Go lines (%s)", base, c.Duration.Round(time.Second))}
	}
	verdict := ""
	if c.Below(target) {
		verdict = fmt.Sprintf(" BELOW the %.0f%% target", target)
	}
	lines := []string{fmt.Sprintf("  diff coverage vs %s: %.1f%% (%d/%d changed lines, unit + integration, %s)%s",
		base, c.Percent(), c.Covered, c.Executable, c.Duration.Round(time.Second), verdict)}
	for i, u := range c.Uncovered {
		if i == maxUncoveredLogged {
			lines = append(lines, fmt.Sprintf("    ... %d more uncovered lines", len(c.Uncovered)-i))
			break
		}
		lines = append(lines, fmt.Sprintf("    uncovered %s:%d: %s", u.File, u.Line, strings.TrimSpace(u.Text)))
	}
	return lines
}

// coverDir is where the suite run's binaries write coverage for sha.
func (w *Watcher) coverDir(sha string) string {
	return filepath.Join(w.OutputDir, sha+"-gocoverdir")
}

// measureCoverage runs the unit tests with coverage, merges their profile
// with the integration coverage the suite run left in coverDir, and
// analyzes the diff base...sha. It never fails the run: problems are
// reported in the result.
func (w *Watcher) measureCoverage(ctx context.Context, sha, base, coverDir string) *CoverageResult {
	start := w.Now()
	result := &CoverageResult{Base: base}
	defer func() { result.Duration = w.Now().Sub(start) }()
	fail := func(format string, args ...any) *CoverageResult {
		result.Err = fmt.Sprintf(format, args...)
		return result
	}

	unitProfile := filepath.Join(w.OutputDir, sha+"-unit.cover")
	integProfile := filepath.Join(w.OutputDir, sha+"-integration.cover")
	mergedProfile := filepath.Join(w.OutputDir, sha+".cover")
	defer os.Remove(unitProfile)
	defer os.Remove(integProfile)

	// Unit test failures are the pre-push hook's job; the profile still
	// covers every package that built.
	unitArgs := []string{"test", "-covermode=set", "-coverprofile=" + unitProfile, "./internal/...", "./cmd/..."}
	if out, err := w.goCommand(ctx, unitArgs...); err != nil {
		result.UnitFailures = unitFailures(out)
		if len(result.UnitFailures) == 0 {
			result.UnitFailures = []string{fmt.Sprintf("go test: %v", err)}
		}
		if _, statErr := os.Stat(unitProfile); statErr != nil {
			return fail("unit coverage run failed: %v: %s", err, lastLine(out))
		}
	}

	profiles := []string{unitProfile}
	dirs, err := coverDataDirs(coverDir)
	if err != nil {
		return fail("reading integration coverage: %v", err)
	}
	if len(dirs) > 0 {
		args := []string{"tool", "covdata", "textfmt", "-i=" + strings.Join(dirs, ","), "-o=" + integProfile}
		if out, err := w.goCommand(ctx, args...); err != nil {
			return fail("converting integration coverage: %v: %s", err, lastLine(out))
		}
		profiles = append(profiles, integProfile)
	}

	merged, err := mergeProfiles(profiles...)
	if err != nil {
		return fail("merging coverage: %v", err)
	}
	if err := os.WriteFile(mergedProfile, merged, 0o644); err != nil {
		return fail("saving merged coverage: %v", err)
	}

	diff, err := w.git(ctx, w.WorktreeDir, "diff", "--unified=0", base+"..."+sha, "--")
	if err != nil {
		return fail("git diff %s...%s: %v: %s", shortSHA(base), shortSHA(sha), err, lastLine(diff))
	}
	module, err := modulePath(filepath.Join(w.WorktreeDir, "go.mod"))
	if err != nil {
		return fail("%v", err)
	}
	analysis, err := diffcoverage.AnalyzeContents(diff, merged, module)
	if err != nil {
		return fail("analyzing diff coverage: %v", err)
	}
	result.Covered = analysis.CoveredLines
	result.Executable = analysis.ExecutableLines
	result.Uncovered = analysis.Uncovered
	return result
}

// goCommand runs go in the worktree without the integration-test lock,
// with GoPath as PATH when set.
func (w *Watcher) goCommand(ctx context.Context, args ...string) ([]byte, error) {
	if w.GoPath == "" {
		return w.Run(ctx, w.WorktreeDir, "go", args...)
	}
	return w.Run(ctx, w.WorktreeDir, "env", append([]string{"PATH=" + w.GoPath, "go"}, args...)...)
}

// coverDataDirs lists dir and its subdirectories that hold coverage data.
// The integration harness gives each test its own subdirectory, and
// `go tool covdata` does not recurse.
func coverDataDirs(dir string) ([]string, error) {
	seen := map[string]bool{}
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if os.IsNotExist(err) && path == dir {
				return filepath.SkipDir
			}
			return err
		}
		if !d.IsDir() && strings.HasPrefix(d.Name(), "cov") {
			seen[filepath.Dir(path)] = true
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	dirs := make([]string, 0, len(seen))
	for d := range seen {
		dirs = append(dirs, d)
	}
	sort.Strings(dirs)
	return dirs, nil
}

// mergeProfiles merges text coverage profiles, keeping the highest count
// for each block, like scripts/coverage.sh.
func mergeProfiles(paths ...string) ([]byte, error) {
	counts := map[string]string{}
	maxCount := map[string]int{}
	for _, path := range paths {
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		scanner := bufio.NewScanner(bytes.NewReader(data))
		for scanner.Scan() {
			line := scanner.Text()
			if line == "" || strings.HasPrefix(line, "mode:") {
				continue
			}
			fields := strings.Fields(line)
			if len(fields) != 3 {
				return nil, fmt.Errorf("%s: malformed profile line %q", path, line)
			}
			var n int
			if _, err := fmt.Sscan(fields[2], &n); err != nil {
				return nil, fmt.Errorf("%s: malformed count in %q", path, line)
			}
			key := fields[0] + " " + fields[1]
			if prev, ok := maxCount[key]; !ok || n > prev {
				maxCount[key] = n
				counts[key] = fields[2]
			}
		}
		if err := scanner.Err(); err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
	}
	keys := make([]string, 0, len(counts))
	for k := range counts {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var out bytes.Buffer
	out.WriteString("mode: set\n")
	for _, k := range keys {
		fmt.Fprintf(&out, "%s %s\n", k, counts[k])
	}
	return out.Bytes(), nil
}

// modulePath reads the module path from a go.mod file.
func modulePath(goMod string) (string, error) {
	data, err := os.ReadFile(goMod)
	if err != nil {
		return "", fmt.Errorf("reading module path: %w", err)
	}
	for _, line := range strings.Split(string(data), "\n") {
		if rest, ok := strings.CutPrefix(strings.TrimSpace(line), "module "); ok {
			return strings.TrimSpace(rest), nil
		}
	}
	return "", fmt.Errorf("no module line in %s", goMod)
}

// unitFailures lists the failed tests in `go test` output ("pkg TestName"),
// and failed packages with no failed test (build or setup failures,
// crashes).
func unitFailures(out []byte) []string {
	var failures []string
	failedTests := map[string]bool{}
	var pending []string // failed tests whose package line has not come yet
	for _, line := range strings.Split(string(out), "\n") {
		trimmed := strings.TrimSpace(line)
		if name, ok := strings.CutPrefix(trimmed, "--- FAIL: "); ok {
			name, _, _ = strings.Cut(name, " ")
			if !strings.Contains(name, "/") {
				pending = append(pending, name)
			}
			continue
		}
		fields := strings.Fields(line)
		if len(fields) >= 2 && fields[0] == "FAIL" {
			pkg := fields[1]
			if len(pending) == 0 {
				failures = append(failures, pkg)
			}
			for _, test := range pending {
				if key := pkg + " " + test; !failedTests[key] {
					failedTests[key] = true
					failures = append(failures, key)
				}
			}
			pending = nil
		}
	}
	return failures
}

func lastLine(out []byte) string {
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	return lines[len(lines)-1]
}
