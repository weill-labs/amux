package test

import (
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// fakeVerifyAmux is a stand-in release binary for scripts/verify-release.sh:
// `version` prints the given version line, `_server` creates its socket file
// and records its pid, and `doctor` exits with the given code.
func fakeVerifyAmux(versionLine string, doctorExit int) string {
	return fmt.Sprintf(`#!/bin/sh
case "$1" in
version) echo %q ;;
_server)
	echo $$ >"$FAKE_SERVER_PID_FILE"
	: >"$AMUX_SOCKET_DIR/$2"
	exec sleep 30 ;;
-s) [ "$3" = doctor ] && exit %d ;;
esac
`, versionLine, doctorExit)
}

func TestVerifyReleaseScript(t *testing.T) {
	t.Parallel()

	const version = "9.8.7"
	tests := []struct {
		name       string
		binary     string
		wantErr    bool
		wantOutput string
	}{
		{
			name:       "matching version and passing doctor",
			binary:     fakeVerifyAmux("amux 9.8.7 build: abc1234 (checkpoint v2)", 1),
			wantOutput: "verify-release: v9.8.7 OK",
		},
		{
			name:       "wrong version",
			binary:     fakeVerifyAmux("amux build: abc1234 (checkpoint v2)", 0),
			wantErr:    true,
			wantOutput: "want it to start with 'amux 9.8.7 build:'",
		},
		{
			name:       "doctor failure",
			binary:     fakeVerifyAmux("amux 9.8.7 build: abc1234 (checkpoint v2)", 2),
			wantErr:    true,
			wantOutput: "amux doctor reported failures (exit 2)",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			archive := fakeReleaseInstallArchive(t, tt.binary)
			checksums := fmt.Sprintf("%x  %s\n", sha256.Sum256(archive), releaseArchiveName(version))
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case releaseArchivePath(version):
					_, _ = w.Write(archive)
				case releaseChecksumsPath(version):
					_, _ = w.Write([]byte(checksums))
				default:
					http.NotFound(w, r)
				}
			}))
			defer ts.Close()

			pidFile := filepath.Join(t.TempDir(), "server.pid")
			cmd := exec.Command("bash", repoPath(t, "scripts/verify-release.sh"), "v"+version)
			cmd.Dir = repoRoot(t)
			cmd.Env = append(envWithHome(t.TempDir()),
				"AMUX_INSTALL_BASE_URL="+ts.URL,
				"AMUX_INSTALL_SKIP_TERMINFO=1",
				"FAKE_SERVER_PID_FILE="+pidFile,
			)
			out, err := cmd.CombinedOutput()
			if (err != nil) != tt.wantErr {
				t.Fatalf("verify-release error = %v, want error %v\n%s", err, tt.wantErr, out)
			}
			if !strings.Contains(string(out), tt.wantOutput) {
				t.Fatalf("verify-release output missing %q:\n%s", tt.wantOutput, out)
			}
			if pid, err := os.ReadFile(pidFile); err == nil {
				// The script must stop the server it started, not leave it behind.
				if exec.Command("kill", "-0", strings.TrimSpace(string(pid))).Run() == nil {
					t.Fatalf("server pid %s still running after verify-release exited", strings.TrimSpace(string(pid)))
				}
			}
		})
	}
}

func TestVerifyReleaseScriptRequiresVersion(t *testing.T) {
	t.Parallel()

	cmd := exec.Command("bash", repoPath(t, "scripts/verify-release.sh"))
	cmd.Env = envWithHome(t.TempDir())
	out, err := cmd.CombinedOutput()
	if err == nil || !strings.Contains(string(out), "usage: verify-release.sh VERSION") {
		t.Fatalf("verify-release without a version = %v, want usage error\n%s", err, out)
	}
}
