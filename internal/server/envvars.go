package server

import (
	"os"
	"time"

	"github.com/weill-labs/amux/internal/reload"
)

// ServerEnv holds server-only environment variables that are read once at
// startup and unset so child processes (pane shells, inner amux) don't
// inherit them. The values are re-exported before syscall.Exec in Reload()
// so they survive hot-reload.
type ServerEnv struct {
	ExitUnattached bool // AMUX_EXIT_UNATTACHED=1
	NoWatch        bool // AMUX_NO_WATCH=1
	LogDir         string
	IdleSettle     time.Duration // AMUX_IDLE_SETTLE (test-only); zero keeps the default
	// CheckpointDebounce is AMUX_CHECKPOINT_DEBOUNCE (test-only); zero keeps
	// the crash checkpoint coordinator's default debounce.
	CheckpointDebounce time.Duration

	// ReloadBinaryIdentity is the identity of the binary the previous
	// server exec'd into this one (reload.ExecIdentityEnv), or "" on a fresh
	// start. Unlike the fields above it is not re-exported: each exec sets
	// its own.
	ReloadBinaryIdentity string
}

// ReadServerEnv reads all server-only env vars and unsets them from the
// process environment. Call once at startup in runServer().
func ReadServerEnv() ServerEnv {
	env := ServerEnv{
		ExitUnattached: os.Getenv("AMUX_EXIT_UNATTACHED") == "1",
		NoWatch:        os.Getenv("AMUX_NO_WATCH") == "1",
		LogDir:         os.Getenv("AMUX_LOG_DIR"),

		ReloadBinaryIdentity: os.Getenv(reload.ExecIdentityEnv),
	}
	if d, err := time.ParseDuration(os.Getenv("AMUX_IDLE_SETTLE")); err == nil && d > 0 {
		env.IdleSettle = d
	}
	if d, err := time.ParseDuration(os.Getenv("AMUX_CHECKPOINT_DEBOUNCE")); err == nil && d > 0 {
		env.CheckpointDebounce = d
	}
	os.Unsetenv("AMUX_EXIT_UNATTACHED")
	os.Unsetenv("AMUX_NO_WATCH")
	os.Unsetenv("AMUX_LOG_DIR")
	os.Unsetenv("AMUX_IDLE_SETTLE")
	os.Unsetenv("AMUX_CHECKPOINT_DEBOUNCE")
	os.Unsetenv(reload.ExecIdentityEnv)
	return env
}

// Export returns the env vars as key=value strings for syscall.Exec.
// Only exports vars that are set (non-zero).
func (e ServerEnv) Export() []string {
	var out []string
	if e.ExitUnattached {
		out = append(out, "AMUX_EXIT_UNATTACHED=1")
	}
	if e.NoWatch {
		out = append(out, "AMUX_NO_WATCH=1")
	}
	if e.LogDir != "" {
		out = append(out, "AMUX_LOG_DIR="+e.LogDir)
	}
	if e.IdleSettle > 0 {
		out = append(out, "AMUX_IDLE_SETTLE="+e.IdleSettle.String())
	}
	if e.CheckpointDebounce > 0 {
		out = append(out, "AMUX_CHECKPOINT_DEBOUNCE="+e.CheckpointDebounce.String())
	}
	return out
}
