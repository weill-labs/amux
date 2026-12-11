package main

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

func envFunc(env map[string]string) func(string) string {
	return func(k string) string { return env[k] }
}

func TestParseOptionsDefaults(t *testing.T) {
	t.Parallel()

	o, err := parseOptions(nil, &bytes.Buffer{},
		envFunc(map[string]string{"TMPDIR": "/tmp/x", "AMUX_PANE": "9"}),
		func() (string, error) { return "/repo", nil })
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct{ name, got, want string }{
		{"repo", o.cfg.RepoDir, "/repo"},
		{"worktree", o.cfg.WorktreeDir, "/repo/.claude/worktrees/main-watcher"},
		{"lock", o.cfg.LockPath, "/tmp/x/amux-itest.lock"},
		{"state", o.cfg.StatePath, "/tmp/x/amux-main-watcher.state"},
		{"output", o.cfg.OutputDir, "/tmp/x/amux-main-watcher"},
		{"log", o.logPath, "/tmp/x/amux-main-watcher.log"},
		{"pane", o.cfg.Pane, "9"},
	}
	for _, tt := range tests {
		if tt.got != tt.want {
			t.Errorf("%s = %q, want %q", tt.name, tt.got, tt.want)
		}
	}
	if want := []string{"-parallel", "8", "-timeout", "20m"}; !reflect.DeepEqual(o.cfg.SuiteArgs, want) {
		t.Errorf("SuiteArgs = %v, want %v", o.cfg.SuiteArgs, want)
	}
	if o.cfg.Reruns != 3 || o.interval != time.Minute || o.once || o.cfg.LockHeld {
		t.Errorf("options = %+v, want reruns 3, 1m interval, not once, lock not held", o)
	}
	if !o.cfg.Coverage || o.cfg.CoverageTarget != 70 {
		t.Errorf("coverage = %v target %v, want on at 70", o.cfg.Coverage, o.cfg.CoverageTarget)
	}
}

func TestParseOptionsCoverageFlags(t *testing.T) {
	t.Parallel()

	o, err := parseOptions([]string{"-repo", "/r", "-coverage=false", "-coverage-target", "85"},
		&bytes.Buffer{}, envFunc(nil), func() (string, error) { return "/r", nil })
	if err != nil {
		t.Fatal(err)
	}
	if o.cfg.Coverage || o.cfg.CoverageTarget != 85 {
		t.Fatalf("coverage = %v target %v, want off at 85", o.cfg.Coverage, o.cfg.CoverageTarget)
	}
}

func TestToolchainPath(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		out  string
		err  error
		want string
	}{
		{name: "toolchain bin first", out: "/sdk/go1.26.0\n", want: "/sdk/go1.26.0/bin:/usr/bin"},
		{name: "go env fails", err: errors.New("exit status 1"), want: "/usr/bin"},
		{name: "empty GOROOT", out: "\n", want: "/usr/bin"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			var call string
			got := toolchainPath(context.Background(), func(_ context.Context, dir, name string, args ...string) ([]byte, error) {
				call = dir + ": " + name + " " + strings.Join(args, " ")
				return []byte(tt.out), tt.err
			}, "/repo", "/usr/bin")
			if got != tt.want {
				t.Fatalf("toolchainPath = %q, want %q", got, tt.want)
			}
			if call != "/repo: go env GOROOT" {
				t.Fatalf("ran %q, want go env GOROOT in /repo", call)
			}
		})
	}
}

func TestParseOptionsOverrides(t *testing.T) {
	t.Parallel()

	o, err := parseOptions(
		[]string{"-repo", "/r", "-worktree", "/w", "-once", "-reruns", "5", "-interval", "5s", "-suite-args", "-parallel 4", "-pane", ""},
		&bytes.Buffer{},
		envFunc(map[string]string{"AMUX_ITEST_LOCK_HELD": "1"}),
		func() (string, error) { t.Fatal("repoTop called despite -repo"); return "", nil })
	if err != nil {
		t.Fatal(err)
	}
	if o.cfg.RepoDir != "/r" || o.cfg.WorktreeDir != "/w" || !o.once || o.cfg.Reruns != 5 ||
		o.interval != 5*time.Second || !o.cfg.LockHeld || o.cfg.Pane != "" || o.cfg.LockPath != "/tmp/amux-itest.lock" {
		t.Fatalf("options = %+v", o)
	}
}

func TestParseOptionsErrors(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		args    []string
		repoErr error
		wantErr string
	}{
		{name: "unknown flag", args: []string{"-bogus"}, wantErr: "flag provided but not defined"},
		{name: "stray argument", args: []string{"extra"}, wantErr: "unexpected arguments: extra"},
		{name: "zero reruns", args: []string{"-reruns", "0"}, wantErr: "-reruns must be at least 1"},
		{name: "not in a repository", repoErr: errors.New("not a git repo"), wantErr: "not a git repo"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			_, err := parseOptions(tt.args, &bytes.Buffer{}, envFunc(nil),
				func() (string, error) { return "/repo", tt.repoErr })
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("parseOptions error = %v, want %q", err, tt.wantErr)
			}
		})
	}
}

// fakeGit answers the commands one --once tick runs when origin/main has
// already been tested.
func fakeGit(newest string) func(context.Context, string, string, ...string) ([]byte, error) {
	return func(_ context.Context, _, name string, args ...string) ([]byte, error) {
		if name == "git" && len(args) > 0 {
			switch args[0] {
			case "rev-parse":
				if len(args) > 1 && args[1] == "--path-format=absolute" {
					return []byte("/repo/.git\n"), nil
				}
				return []byte(newest + "\n"), nil
			case "fetch":
				return nil, nil
			}
		}
		return nil, errors.New("unexpected command " + name)
	}
}

func TestRunOnceWithNothingNew(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	state := filepath.Join(dir, "state")
	if err := os.WriteFile(state, []byte("c1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	code := run(context.Background(),
		[]string{"-once", "-state", state, "-log", filepath.Join(dir, "log")},
		&stderr, envFunc(map[string]string{"TMPDIR": dir}), fakeGit("c1"))
	if code != 0 {
		t.Fatalf("run = %d, want 0\n%s", code, stderr.String())
	}
}

func TestRunExitCodes(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	tests := []struct {
		name string
		args []string
		run  func(context.Context, string, string, ...string) ([]byte, error)
		want int
	}{
		{name: "bad flag", args: []string{"-bogus"}, run: fakeGit("c1"), want: 2},
		{name: "help", args: []string{"-h"}, run: fakeGit("c1"), want: 2},
		{name: "log unwritable", args: []string{"-log", filepath.Join(dir, "missing", "log")}, run: fakeGit("c1"), want: 1},
		{
			name: "once tick error",
			args: []string{"-once", "-log", filepath.Join(dir, "log2"), "-state", filepath.Join(dir, "state2")},
			run: func(ctx context.Context, d, name string, args ...string) ([]byte, error) {
				if name == "git" && args[0] == "rev-parse" && args[1] == "origin/main" {
					return nil, errors.New("exit status 128")
				}
				return fakeGit("c1")(ctx, d, name, args...)
			},
			want: 1,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			if got := run(context.Background(), tt.args, &bytes.Buffer{}, envFunc(map[string]string{"TMPDIR": dir}), tt.run); got != tt.want {
				t.Fatalf("run = %d, want %d", got, tt.want)
			}
		})
	}
}

func TestRunLoopStopsOnCancel(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	state := filepath.Join(dir, "state")
	if err := os.WriteFile(state, []byte("c1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var stderr bytes.Buffer
	code := run(ctx, []string{"-state", state, "-log", filepath.Join(dir, "log")}, &stderr, envFunc(map[string]string{"TMPDIR": dir}), fakeGit("c1"))
	if code != 0 || !strings.Contains(stderr.String(), "watching origin/main every 1m0s") {
		t.Fatalf("run = %d, stderr = %q", code, stderr.String())
	}
}

func TestMainCheckout(t *testing.T) {
	t.Parallel()

	got, err := mainCheckout(context.Background(), fakeGit("c1"))
	if err != nil || got != "/repo" {
		t.Fatalf("mainCheckout = %q, %v; want /repo", got, err)
	}
	_, err = mainCheckout(context.Background(), func(context.Context, string, string, ...string) ([]byte, error) {
		return []byte("fatal: not a git repository"), errors.New("exit status 128")
	})
	if err == nil || !strings.Contains(err.Error(), "finding the repository") {
		t.Fatalf("mainCheckout error = %v", err)
	}
}

func TestExecRun(t *testing.T) {
	t.Parallel()

	out, err := execRun(context.Background(), t.TempDir(), "sh", "-c", "pwd >/dev/null; echo hi")
	if err != nil || strings.TrimSpace(string(out)) != "hi" {
		t.Fatalf("execRun = %q, %v", out, err)
	}
}
