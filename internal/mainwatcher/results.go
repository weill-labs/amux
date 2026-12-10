// Package mainwatcher runs the integration suite on each new origin/main
// commit, after the push, and reports which commit broke which tests.
package mainwatcher

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

// SuiteResult summarizes one `go test -json` run.
type SuiteResult struct {
	// Failed lists the top-level tests that failed, sorted.
	Failed []string
	// Running lists the tests still running when the binary died (a timeout
	// panic or crash), sorted. They never report a result of their own.
	Running []string
	// PackageFailed is true when the package failed. With no Failed or
	// Running tests, that means a build failure or a crash outside a test.
	PackageFailed bool
	// Passed is the number of top-level tests that passed.
	Passed int
}

// OK reports whether the suite passed.
func (r SuiteResult) OK() bool {
	return !r.PackageFailed && len(r.Failed) == 0 && len(r.Running) == 0
}

// Suspects returns the tests to rerun alone: the failed tests and the tests
// cut off by a timeout or crash.
func (r SuiteResult) Suspects() []string {
	return sortedUnique(append(append([]string{}, r.Failed...), r.Running...))
}

type testEvent struct {
	Action string
	Test   string
	Output string
}

// ParseTestJSON reads `go test -json` output. Lines that are not JSON test
// events (build errors print plain text) are ignored.
func ParseTestJSON(out []byte) SuiteResult {
	var result SuiteResult
	failed := map[string]bool{}
	var running []string
	inRunningList := false

	scanner := bufio.NewScanner(bytes.NewReader(out))
	scanner.Buffer(make([]byte, 0, 64*1024), 16*1024*1024)
	for scanner.Scan() {
		var ev testEvent
		if err := json.Unmarshal(scanner.Bytes(), &ev); err != nil {
			continue
		}
		if ev.Test == "" {
			if ev.Action == "fail" {
				result.PackageFailed = true
			}
			// A timeout panic lists the tests that were running:
			//   panic: test timed out after 5m0s
			//   	running tests:
			//   		TestA (27s)
			if ev.Action == "output" {
				line := strings.TrimRight(ev.Output, "\n")
				switch {
				case strings.TrimSpace(line) == "running tests:":
					inRunningList = true
				case inRunningList && strings.HasPrefix(line, "\t\t"):
					name, _, _ := strings.Cut(strings.TrimSpace(line), " ")
					running = append(running, topLevel(name))
				default:
					inRunningList = false
				}
			}
			continue
		}
		if strings.Contains(ev.Test, "/") {
			continue // subtests roll up into their parent
		}
		switch ev.Action {
		case "fail":
			failed[ev.Test] = true
		case "pass":
			result.Passed++
		}
	}

	for name := range failed {
		result.Failed = append(result.Failed, name)
	}
	sort.Strings(result.Failed)
	result.Running = sortedUnique(running)
	return result
}

func topLevel(name string) string {
	top, _, _ := strings.Cut(name, "/")
	return top
}

func sortedUnique(names []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, n := range names {
		if n != "" && !seen[n] {
			seen[n] = true
			out = append(out, n)
		}
	}
	sort.Strings(out)
	return out
}

// Verdict classifies a failing test by rerunning it alone.
type Verdict string

const (
	// VerdictBreak means the test failed every rerun: main is broken.
	VerdictBreak Verdict = "break"
	// VerdictFlake means the test passed every rerun.
	VerdictFlake Verdict = "flake"
	// VerdictFlaky means the test both passed and failed on rerun.
	VerdictFlaky Verdict = "flaky"
)

// Classify turns rerun counts into a verdict.
func Classify(passes, fails int) Verdict {
	switch {
	case passes == 0:
		return VerdictBreak
	case fails == 0:
		return VerdictFlake
	default:
		return VerdictFlaky
	}
}

// TestVerdict is one failing test's classification.
type TestVerdict struct {
	Test    string
	Verdict Verdict
	Passes  int
	Fails   int
}

func (v TestVerdict) String() string {
	return fmt.Sprintf("%s %s (%d/%d reruns failed)", v.Test, v.Verdict, v.Fails, v.Passes+v.Fails)
}

// Breaks returns the tests classified as breaks.
func Breaks(verdicts []TestVerdict) []string {
	var out []string
	for _, v := range verdicts {
		if v.Verdict == VerdictBreak {
			out = append(out, v.Test)
		}
	}
	return out
}

// RunPattern returns a `go test -run` pattern matching exactly these
// top-level tests.
func RunPattern(tests []string) string {
	return "^(" + strings.Join(tests, "|") + ")$"
}

// Bisect finds the first bad commit. commits are ordered oldest to newest;
// the commit before commits[0] is known good and the last commit is known
// bad. isBad tests one commit.
func Bisect(commits []string, isBad func(sha string) (bool, error)) (string, error) {
	if len(commits) == 0 {
		return "", fmt.Errorf("bisect: no commits")
	}
	lo, hi := 0, len(commits)-1 // commits[hi] is bad
	for lo < hi {
		mid := (lo + hi) / 2
		bad, err := isBad(commits[mid])
		if err != nil {
			return "", fmt.Errorf("bisect %s: %w", commits[mid], err)
		}
		if bad {
			hi = mid
		} else {
			lo = mid + 1
		}
	}
	return commits[hi], nil
}
