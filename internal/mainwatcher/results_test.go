package mainwatcher

import (
	"errors"
	"reflect"
	"strings"
	"testing"
)

// jsonEvents renders `go test -json` lines, one per "Action Test" pair.
// A bare action (no test) is a package-level event.
func jsonEvents(events ...string) []byte {
	var b strings.Builder
	for _, ev := range events {
		action, test, _ := strings.Cut(ev, " ")
		if test == "" {
			b.WriteString(`{"Action":"` + action + `","Package":"p"}` + "\n")
			continue
		}
		b.WriteString(`{"Action":"` + action + `","Package":"p","Test":"` + test + `"}` + "\n")
	}
	return []byte(b.String())
}

func outputEvent(line string) string {
	return `{"Action":"output","Package":"p","Output":"` + line + `\n"}` + "\n"
}

func TestParseTestJSON(t *testing.T) {
	t.Parallel()

	timeout := string(jsonEvents("pass TestDone")) +
		outputEvent(`panic: test timed out after 5m0s`) +
		outputEvent(`\trunning tests:`) +
		outputEvent(`\t\tTestSlow (27s)`) +
		outputEvent(`\t\tTestSlowToo/sub (3s)`) +
		outputEvent(`goroutine 1 [running]:`) +
		outputEvent(`\t\tTestNotInList (1s)`) +
		string(jsonEvents("fail"))

	tests := []struct {
		name string
		out  string
		want SuiteResult
	}{
		{
			name: "all pass",
			out:  string(jsonEvents("pass TestA", "pass TestB", "pass")),
			want: SuiteResult{Passed: 2},
		},
		{
			name: "failing subtest rolls up into its parent",
			out:  string(jsonEvents("fail TestA/sub", "fail TestA", "pass TestB", "fail")),
			want: SuiteResult{Failed: []string{"TestA"}, PackageFailed: true, Passed: 1},
		},
		{
			name: "timeout panic lists running tests",
			out:  timeout,
			want: SuiteResult{Running: []string{"TestSlow", "TestSlowToo"}, PackageFailed: true, Passed: 1},
		},
		{
			name: "build failure is plain text and a package failure",
			out:  "# github.com/x/test\n./a_test.go:1: syntax error\n" + string(jsonEvents("fail")),
			want: SuiteResult{PackageFailed: true},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			if got := ParseTestJSON([]byte(tt.out)); !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("ParseTestJSON = %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestSuiteResultSuspectsAndOK(t *testing.T) {
	t.Parallel()

	r := SuiteResult{Failed: []string{"TestB", "TestA"}, Running: []string{"TestA", "TestC"}, PackageFailed: true}
	if got, want := r.Suspects(), []string{"TestA", "TestB", "TestC"}; !reflect.DeepEqual(got, want) {
		t.Errorf("Suspects = %v, want %v", got, want)
	}
	if r.OK() {
		t.Error("OK = true for a failed suite")
	}
	if !(SuiteResult{Passed: 3}).OK() {
		t.Error("OK = false for a passing suite")
	}
}

func TestClassify(t *testing.T) {
	t.Parallel()

	tests := []struct {
		passes, fails int
		want          Verdict
	}{
		{passes: 0, fails: 3, want: VerdictBreak},
		{passes: 3, fails: 0, want: VerdictFlake},
		{passes: 1, fails: 2, want: VerdictFlaky},
	}
	for _, tt := range tests {
		if got := Classify(tt.passes, tt.fails); got != tt.want {
			t.Errorf("Classify(%d, %d) = %s, want %s", tt.passes, tt.fails, got, tt.want)
		}
	}
}

func TestBreaksAndRunPattern(t *testing.T) {
	t.Parallel()

	verdicts := []TestVerdict{
		{Test: "TestA", Verdict: VerdictBreak},
		{Test: "TestB", Verdict: VerdictFlake},
		{Test: "TestC", Verdict: VerdictBreak},
	}
	if got, want := Breaks(verdicts), []string{"TestA", "TestC"}; !reflect.DeepEqual(got, want) {
		t.Errorf("Breaks = %v, want %v", got, want)
	}
	if got, want := RunPattern([]string{"TestA", "TestC"}), "^(TestA|TestC)$"; got != want {
		t.Errorf("RunPattern = %q, want %q", got, want)
	}
	if got, want := verdicts[1].String(), "TestB flake (0/0 reruns failed)"; got != want {
		t.Errorf("String = %q, want %q", got, want)
	}
}

func TestBisect(t *testing.T) {
	t.Parallel()

	commits := []string{"c1", "c2", "c3", "c4", "c5"}
	for i, firstBad := range commits {
		t.Run(firstBad, func(t *testing.T) {
			t.Parallel()

			var tested []string
			got, err := Bisect(commits, func(sha string) (bool, error) {
				tested = append(tested, sha)
				for j, c := range commits {
					if c == sha {
						return j >= i, nil
					}
				}
				return false, nil
			})
			if err != nil {
				t.Fatalf("Bisect: %v", err)
			}
			if got != firstBad {
				t.Fatalf("Bisect = %s, want %s (tested %v)", got, firstBad, tested)
			}
			if len(tested) > 3 {
				t.Fatalf("Bisect tested %d commits, want at most 3: %v", len(tested), tested)
			}
		})
	}
}

func TestBisectErrors(t *testing.T) {
	t.Parallel()

	if _, err := Bisect(nil, nil); err == nil {
		t.Error("Bisect(nil) succeeded, want an error")
	}
	boom := errors.New("boom")
	_, err := Bisect([]string{"c1", "c2", "c3"}, func(string) (bool, error) { return false, boom })
	if !errors.Is(err, boom) {
		t.Errorf("Bisect error = %v, want it to wrap %v", err, boom)
	}
}
