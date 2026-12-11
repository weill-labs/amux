package server

import (
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/weill-labs/amux/internal/config"
	"github.com/weill-labs/amux/internal/reload"
)

func TestReadServerEnvScrubsLogDirAndExportsForReload(t *testing.T) {
	t.Setenv("AMUX_EXIT_UNATTACHED", "1")
	t.Setenv("AMUX_NO_WATCH", "1")
	t.Setenv("AMUX_LOG_DIR", "/tmp/amux-test-logs")
	t.Setenv("AMUX_IDLE_SETTLE", "500ms")
	t.Setenv("AMUX_CHECKPOINT_DEBOUNCE", "20ms")

	env := ReadServerEnv()
	if !env.ExitUnattached {
		t.Fatal("ExitUnattached = false, want true")
	}
	if !env.NoWatch {
		t.Fatal("NoWatch = false, want true")
	}
	if env.LogDir != "/tmp/amux-test-logs" {
		t.Fatalf("LogDir = %q, want /tmp/amux-test-logs", env.LogDir)
	}
	if env.IdleSettle != 500*time.Millisecond {
		t.Fatalf("IdleSettle = %v, want 500ms", env.IdleSettle)
	}
	if env.CheckpointDebounce != 20*time.Millisecond {
		t.Fatalf("CheckpointDebounce = %v, want 20ms", env.CheckpointDebounce)
	}

	for _, key := range []string{"AMUX_EXIT_UNATTACHED", "AMUX_NO_WATCH", "AMUX_LOG_DIR", "AMUX_IDLE_SETTLE", "AMUX_CHECKPOINT_DEBOUNCE"} {
		if got := os.Getenv(key); got != "" {
			t.Fatalf("%s still exported as %q", key, got)
		}
	}

	exported := env.Export()
	for _, want := range []string{"AMUX_EXIT_UNATTACHED=1", "AMUX_NO_WATCH=1", "AMUX_LOG_DIR=/tmp/amux-test-logs", "AMUX_IDLE_SETTLE=500ms", "AMUX_CHECKPOINT_DEBOUNCE=20ms"} {
		if !slices.Contains(exported, want) {
			t.Fatalf("Export() = %v, want %q", exported, want)
		}
	}
}

func TestReadServerEnvTakesReloadBinaryIdentityWithoutReexporting(t *testing.T) {
	// Not parallel: t.Setenv and ReadServerEnv mutate the process environment.
	t.Setenv(reload.ExecIdentityEnv, "1:2:3:4")

	env := ReadServerEnv()
	if env.ReloadBinaryIdentity != "1:2:3:4" {
		t.Fatalf("ReloadBinaryIdentity = %q, want 1:2:3:4", env.ReloadBinaryIdentity)
	}
	if got := os.Getenv(reload.ExecIdentityEnv); got != "" {
		t.Fatalf("%s still exported as %q, so pane shells would inherit it", reload.ExecIdentityEnv, got)
	}
	for _, kv := range env.Export() {
		if strings.HasPrefix(kv, reload.ExecIdentityEnv+"=") {
			t.Fatalf("Export() re-exports %q; each exec must set its own identity", kv)
		}
	}
}

func TestWithExecIdentity(t *testing.T) {
	t.Parallel()

	binPath := os.Args[0]
	fresh := reload.ExecIdentityEnvVar(binPath)
	if fresh == "" {
		t.Fatalf("ExecIdentityEnvVar(%q) is empty", binPath)
	}
	stale := reload.ExecIdentityEnv + "=9:9:9:9"

	tests := []struct {
		name     string
		env      []string
		execPath string
		want     []string
	}{
		{name: "adds identity", env: []string{"A=1"}, execPath: binPath, want: []string{"A=1", fresh}},
		{name: "replaces an inherited identity", env: []string{stale, "A=1"}, execPath: binPath, want: []string{"A=1", fresh}},
		{name: "drops an inherited identity when the binary is unreadable", env: []string{stale, "A=1"}, execPath: "/nonexistent/amux", want: []string{"A=1"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := withExecIdentity(tt.env, tt.execPath); !slices.Equal(got, tt.want) {
				t.Fatalf("withExecIdentity = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestReadServerEnvIgnoresInvalidIdleSettle(t *testing.T) {
	// Not parallel: t.Setenv and ReadServerEnv mutate the process environment.
	tests := []struct {
		name  string
		value string
	}{
		{name: "unset", value: ""},
		{name: "not a duration", value: "soon"},
		{name: "zero", value: "0s"},
		{name: "negative", value: "-1s"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("AMUX_IDLE_SETTLE", tt.value)
			t.Setenv("AMUX_CHECKPOINT_DEBOUNCE", tt.value)
			env := ReadServerEnv()
			if env.IdleSettle != 0 {
				t.Fatalf("IdleSettle = %v, want 0 (keep the default)", env.IdleSettle)
			}
			if env.CheckpointDebounce != 0 {
				t.Fatalf("CheckpointDebounce = %v, want 0 (keep the default)", env.CheckpointDebounce)
			}
			for _, key := range []string{"AMUX_IDLE_SETTLE=", "AMUX_CHECKPOINT_DEBOUNCE="} {
				if slices.ContainsFunc(env.Export(), func(kv string) bool { return strings.HasPrefix(kv, key) }) {
					t.Fatalf("Export() = %v, want no %s", env.Export(), key)
				}
			}
		})
	}
}

func TestServerSetIdleSettle(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		settle time.Duration
		want   time.Duration
	}{
		{name: "override", settle: 500 * time.Millisecond, want: 500 * time.Millisecond},
		{name: "zero keeps default", settle: 0, want: config.VTIdleSettle},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			srv, sess, cleanup := newCommandTestSession(t)
			defer cleanup()

			srv.SetIdleSettle(tt.settle)
			got := mustSessionQuery(t, sess, func(sess *Session) time.Duration { return sess.ensureIdleTracker().Settle() })
			if got != tt.want {
				t.Fatalf("Settle() = %v, want %v", got, tt.want)
			}
		})
	}

	var nilServer *Server
	nilServer.SetIdleSettle(time.Second) // must not panic
}
