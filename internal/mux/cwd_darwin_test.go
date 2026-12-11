//go:build darwin

package mux

import (
	"errors"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestPaneCwdReportsChildWorkingDirectory(t *testing.T) {
	t.Parallel()

	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatalf("resolving temp dir: %v", err)
	}
	cmd := exec.Command("sleep", "30")
	cmd.Dir = dir
	if err := cmd.Start(); err != nil {
		t.Fatalf("starting child: %v", err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})

	if got := PaneCwd(cmd.Process.Pid); got != dir {
		t.Fatalf("PaneCwd(child) = %q, want %q", got, dir)
	}
}

func TestPaneCwdReturnsEmptyWhenKernelRefuses(t *testing.T) {
	t.Parallel()

	exited := exec.Command("true")
	if err := exited.Run(); err != nil {
		t.Fatalf("running true: %v", err)
	}

	tests := []struct {
		name string
		pid  int
	}{
		{name: "zero pid", pid: 0},
		{name: "negative pid", pid: -1},
		{name: "exited process", pid: exited.Process.Pid},
		{name: "process owned by root", pid: 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := PaneCwd(tt.pid); got != "" {
				t.Fatalf("PaneCwd(%d) = %q, want empty", tt.pid, got)
			}
		})
	}
}

func TestCwdFromVnodePathInfo(t *testing.T) {
	t.Parallel()

	withPath := func(path string) []byte {
		info := make([]byte, procVnodePathInfoSize)
		copy(info[vnodeInfoSize:], path)
		return info
	}
	full := make([]byte, procVnodePathInfoSize)
	for i := vnodeInfoSize; i < vnodeInfoSize+maxPathLen; i++ {
		full[i] = 'a'
	}

	tests := []struct {
		name string
		info []byte
		want string
	}{
		{name: "nul terminated path", info: withPath("/Users/me/src"), want: "/Users/me/src"},
		{name: "empty path", info: withPath(""), want: ""},
		{name: "path fills MAXPATHLEN", info: full, want: string(full[vnodeInfoSize : vnodeInfoSize+maxPathLen])},
		{name: "short buffer", info: make([]byte, vnodeInfoSize), want: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := cwdFromVnodePathInfo(tt.info); got != tt.want {
				t.Fatalf("cwdFromVnodePathInfo() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestPaneCwdViaFallsBackOnlyWhenTheKernelCallMisbehaves(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		primaryErr error
		want       string
	}{
		{name: "kernel answers", primaryErr: nil, want: "/from/kernel"},
		{name: "process gone", primaryErr: unix.ESRCH, want: ""},
		{name: "process not ours", primaryErr: unix.EPERM, want: ""},
		{name: "unexpected errno", primaryErr: unix.EINVAL, want: "/from/lsof"},
		{name: "short reply", primaryErr: errShortProcInfo, want: "/from/lsof"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			primary := func(int) (string, error) {
				if tt.primaryErr != nil {
					return "", tt.primaryErr
				}
				return "/from/kernel", nil
			}
			fallback := func(int) string { return "/from/lsof" }
			if got := paneCwdVia(42, primary, fallback); got != tt.want {
				t.Fatalf("paneCwdVia() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestLsofCwdMatchesKernelCwd(t *testing.T) {
	t.Parallel()

	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatalf("resolving temp dir: %v", err)
	}
	cmd := exec.Command("sleep", "30")
	cmd.Dir = dir
	if err := cmd.Start(); err != nil {
		t.Fatalf("starting child: %v", err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})

	kernel, err := procInfoCwd(cmd.Process.Pid)
	if err != nil {
		t.Fatalf("procInfoCwd: %v", err)
	}
	if got := lsofCwd(cmd.Process.Pid, 30*time.Second); got != kernel {
		t.Fatalf("lsofCwd(child) = %q, procInfoCwd = %q; want equal", got, kernel)
	}
	if got := lsofCwd(1<<30, 30*time.Second); got != "" {
		t.Fatalf("lsofCwd(nonexistent pid) = %q, want empty", got)
	}
	if _, err := procInfoCwd(1 << 30); !errors.Is(err, unix.ESRCH) {
		t.Fatalf("procInfoCwd(nonexistent pid) error = %v, want ESRCH", err)
	}
}

func TestLsofCwdGivesUpAtItsTimeout(t *testing.T) {
	t.Parallel()

	if got := lsofCwd(1, time.Nanosecond); got != "" {
		t.Fatalf("lsofCwd with an expired timeout = %q, want empty", got)
	}
}
