package test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Private binaries are hard links to the already-launched shared binary, so
// they skip macOS's 1.5-5s first-launch scan of new executables.
func TestPrivateAmuxBinIsHardLinkToSharedBinary(t *testing.T) {
	t.Parallel()

	private := privateAmuxBin(t)
	assertSameFile(t, private, amuxBin)
}

// A private link is a name of the shared binary, which other tests are still
// executing. It must outlive its test: once a deleted name is the one macOS
// scans at exec, the scan fails and the launch is SIGKILLed.
func TestPrivateAmuxBinOutlivesItsTest(t *testing.T) {
	t.Parallel()

	var private string
	t.Run("owner", func(t *testing.T) {
		private = privateAmuxBin(t)
	})
	// The subtest and its cleanups have finished here.
	assertSameFile(t, private, amuxBin)
}

// The shared binary is read-only, so writing into a private link in place
// fails loudly instead of corrupting every other test's binary.
func TestPrivateAmuxBinRejectsInPlaceWrites(t *testing.T) {
	t.Parallel()

	private := privateAmuxBin(t)
	f, err := os.OpenFile(private, os.O_WRONLY, 0)
	if err == nil {
		f.Close()
		t.Fatal("opening the private amux binary for writing succeeded, want a permission error")
	}
}

func TestRewriteBinaryAtomicLinksWarmedReplacement(t *testing.T) {
	t.Parallel()

	private := privateAmuxBin(t)
	if err := rewriteBinaryAtomic(private); err != nil {
		t.Fatalf("rewriteBinaryAtomic: %v", err)
	}
	assertSameFile(t, private, amuxReplacementBin)
}

func TestLinkBinaryAtomicErrors(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		setup   func(t *testing.T, dir string) (src, dst string)
		wantErr string
	}{
		{
			name: "target already is the source",
			setup: func(t *testing.T, dir string) (string, string) {
				src := writeFile(t, filepath.Join(dir, "src"), "bin")
				dst := filepath.Join(dir, "dst")
				if err := os.Link(src, dst); err != nil {
					t.Fatal(err)
				}
				return src, dst
			},
			wantErr: "would not change the file",
		},
		{
			name: "missing source",
			setup: func(t *testing.T, dir string) (string, string) {
				return filepath.Join(dir, "missing"), writeFile(t, filepath.Join(dir, "dst"), "bin")
			},
			wantErr: "stat replacement binary",
		},
		{
			name: "target dir missing",
			setup: func(t *testing.T, dir string) (string, string) {
				return writeFile(t, filepath.Join(dir, "src"), "bin"), filepath.Join(dir, "nodir", "dst")
			},
			wantErr: "linking replacement binary",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			src, dst := tt.setup(t, t.TempDir())
			err := linkBinaryAtomic(src, dst)
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("linkBinaryAtomic error = %v, want it to contain %q", err, tt.wantErr)
			}
		})
	}
}

func TestPrepareSharedBinaries(t *testing.T) {
	t.Parallel()

	bin := filepath.Join(t.TempDir(), "amux")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	replacement, err := prepareSharedBinaries(bin)
	if err != nil {
		t.Fatalf("prepareSharedBinaries: %v", err)
	}
	for _, path := range []string{bin, replacement} {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if got := info.Mode().Perm(); got != 0o555 {
			t.Errorf("%s mode = %v, want 0555", filepath.Base(path), got)
		}
	}
	if got, want := readFile(t, replacement), readFile(t, bin); got != want {
		t.Errorf("replacement content = %q, want a copy of the shared binary %q", got, want)
	}
}

func TestPrepareSharedBinariesErrors(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		body    string // "" means the binary does not exist
		wantErr string
	}{
		{name: "missing binary", wantErr: "making shared amux binary read-only"},
		{name: "binary fails to launch", body: "#!/bin/sh\nexit 1\n", wantErr: "launching"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			bin := filepath.Join(t.TempDir(), "amux")
			if tt.body != "" {
				if err := os.WriteFile(bin, []byte(tt.body), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			_, err := prepareSharedBinaries(bin)
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("prepareSharedBinaries error = %v, want it to contain %q", err, tt.wantErr)
			}
		})
	}
}

func assertSameFile(t *testing.T, got, want string) {
	t.Helper()
	gotInfo, err := os.Stat(got)
	if err != nil {
		t.Fatal(err)
	}
	wantInfo, err := os.Stat(want)
	if err != nil {
		t.Fatal(err)
	}
	if !os.SameFile(gotInfo, wantInfo) {
		t.Fatalf("%s is not a hard link to %s", got, want)
	}
}

func writeFile(t *testing.T, path, body string) string {
	t.Helper()
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}
