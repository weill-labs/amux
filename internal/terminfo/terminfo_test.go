package terminfo

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

// testInstallDeps returns the production deps with the home directory pinned
// to home, so tests never read or write the real ~/.terminfo.
func testInstallDeps(home string) installDeps {
	deps := defaultInstallDeps()
	deps.userHomeDir = func() (string, error) { return home, nil }
	return deps
}

// stubCompile replaces tic lookup and execution with a canned result.
func stubCompile(deps *installDeps, out string, err error) {
	deps.lookPath = func(string) (string, error) { return "tic", nil }
	deps.compile = func(string, string, string) ([]byte, error) { return []byte(out), err }
}

func TestInstallWritesEntry(t *testing.T) {
	t.Parallel()

	home := t.TempDir()
	deps := testInstallDeps(home)

	if err := install(deps); err != nil {
		t.Fatalf("install() error = %v", err)
	}
	if err := install(deps); err != nil {
		t.Fatalf("install() second run error = %v", err)
	}

	cmd := exec.Command("infocmp", "-A", filepath.Join(home, ".terminfo"), Name)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("infocmp %s: %v\n%s", Name, err, out)
	}
	if !strings.Contains(string(out), Name) {
		t.Fatalf("infocmp output missing %q:\n%s", Name, out)
	}
}

func TestInstallFailures(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		setup   func(t *testing.T, deps *installDeps, home string)
		home    func(t *testing.T) string
		wantErr string
	}{
		{
			name: "home lookup error",
			setup: func(_ *testing.T, deps *installDeps, _ string) {
				deps.userHomeDir = func() (string, error) { return "", errors.New("no home") }
			},
			wantErr: "finding home directory for amux terminfo install: no home",
		},
		{
			name: "empty home",
			setup: func(_ *testing.T, deps *installDeps, _ string) {
				deps.userHomeDir = func() (string, error) { return "", nil }
			},
			wantErr: "HOME is empty",
		},
		{
			name: "install dir creation failure",
			home: func(t *testing.T) string {
				homeFile := filepath.Join(t.TempDir(), "home-file")
				if err := os.WriteFile(homeFile, []byte("x"), 0o644); err != nil {
					t.Fatalf("writing fake HOME file: %v", err)
				}
				return homeFile
			},
			wantErr: "creating amux terminfo dir",
		},
		{
			name: "lock failure",
			setup: func(_ *testing.T, deps *installDeps, _ string) {
				deps.flockFile = func(_ *os.File, how int) error {
					if how == syscall.LOCK_EX {
						return errors.New("lock failed")
					}
					return nil
				}
			},
			wantErr: "locking amux terminfo install",
		},
		{
			name: "unlock failure",
			setup: func(_ *testing.T, deps *installDeps, _ string) {
				stubCompile(deps, "", nil)
				deps.flockFile = func(_ *os.File, how int) error {
					if how == syscall.LOCK_UN {
						return errors.New("unlock failed")
					}
					return nil
				}
			},
			wantErr: "unlocking amux terminfo install",
		},
		{
			name: "missing tic",
			setup: func(_ *testing.T, deps *installDeps, _ string) {
				deps.lookPath = func(string) (string, error) { return "", exec.ErrNotFound }
			},
			wantErr: "`tic`",
		},
		{
			name: "temp file creation failure",
			setup: func(t *testing.T, deps *installDeps, _ string) {
				deps.tempDir = filepath.Join(t.TempDir(), "missing")
			},
			wantErr: "creating temp terminfo source",
		},
		{
			name: "write source failure",
			setup: func(_ *testing.T, deps *installDeps, _ string) {
				deps.writeTempSource = func(*os.File, string) error { return errors.New("write failed") }
			},
			wantErr: "writing temp terminfo source: write failed",
		},
		{
			name: "write and close source failure",
			setup: func(_ *testing.T, deps *installDeps, _ string) {
				deps.writeTempSource = func(*os.File, string) error { return errors.New("write failed") }
				deps.closeTempSource = func(f *os.File) error {
					_ = f.Close()
					return errors.New("close failed")
				}
			},
			wantErr: "closing temp terminfo source: close failed",
		},
		{
			name: "close source failure",
			setup: func(_ *testing.T, deps *installDeps, _ string) {
				deps.closeTempSource = func(f *os.File) error {
					_ = f.Close()
					return errors.New("close failed")
				}
			},
			wantErr: "closing temp terminfo source",
		},
		{
			name: "compile failure with message",
			setup: func(_ *testing.T, deps *installDeps, _ string) {
				stubCompile(deps, "compile failed\n", errors.New("exit status 1"))
			},
			wantErr: "compiling amux terminfo: exit status 1: compile failed",
		},
		{
			name: "compile failure without message",
			setup: func(_ *testing.T, deps *installDeps, _ string) {
				stubCompile(deps, "", errors.New("exit status 1"))
			},
			wantErr: "compiling amux terminfo: exit status 1",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			home := ""
			if tt.home != nil {
				home = tt.home(t)
			} else {
				home = t.TempDir()
			}
			deps := testInstallDeps(home)
			if tt.setup != nil {
				tt.setup(t, &deps, home)
			}

			err := install(deps)
			if err == nil {
				t.Fatalf("install() error = nil, want error containing %q", tt.wantErr)
			}
			if !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("install() error = %q, want it to contain %q", err, tt.wantErr)
			}
		})
	}
}

func TestInstallLockFileFailure(t *testing.T) {
	t.Parallel()

	home := t.TempDir()
	installDir := filepath.Join(home, ".terminfo")
	if err := os.MkdirAll(installDir, 0o555); err != nil {
		t.Fatalf("creating read-only install dir: %v", err)
	}

	err := install(testInstallDeps(home))
	if err == nil {
		t.Fatal("install() error = nil, want lock-file failure")
	}
	if !strings.Contains(err.Error(), "opening amux terminfo lock") {
		t.Fatalf("install() error = %q, want lock-file failure", err)
	}
}
