//go:build darwin

package mux

import (
	"os/exec"
	"path/filepath"
	"testing"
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
