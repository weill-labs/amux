package server

import (
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/weill-labs/amux/internal/config"
)

func TestReadServerEnvScrubsLogDirAndExportsForReload(t *testing.T) {
	t.Setenv("AMUX_EXIT_UNATTACHED", "1")
	t.Setenv("AMUX_NO_WATCH", "1")
	t.Setenv("AMUX_LOG_DIR", "/tmp/amux-test-logs")
	t.Setenv("AMUX_IDLE_SETTLE", "500ms")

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

	for _, key := range []string{"AMUX_EXIT_UNATTACHED", "AMUX_NO_WATCH", "AMUX_LOG_DIR", "AMUX_IDLE_SETTLE"} {
		if got := os.Getenv(key); got != "" {
			t.Fatalf("%s still exported as %q", key, got)
		}
	}

	exported := env.Export()
	for _, want := range []string{"AMUX_EXIT_UNATTACHED=1", "AMUX_NO_WATCH=1", "AMUX_LOG_DIR=/tmp/amux-test-logs", "AMUX_IDLE_SETTLE=500ms"} {
		if !slices.Contains(exported, want) {
			t.Fatalf("Export() = %v, want %q", exported, want)
		}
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
			env := ReadServerEnv()
			if env.IdleSettle != 0 {
				t.Fatalf("IdleSettle = %v, want 0 (keep the default)", env.IdleSettle)
			}
			if slices.ContainsFunc(env.Export(), func(kv string) bool { return strings.HasPrefix(kv, "AMUX_IDLE_SETTLE=") }) {
				t.Fatalf("Export() = %v, want no AMUX_IDLE_SETTLE", env.Export())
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
