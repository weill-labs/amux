package testenv

import (
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/weill-labs/amux/internal/proto"
)

func TestHermeticAmuxEnvScrubsAmuxAndTerminalVars(t *testing.T) {
	for _, key := range blockedEnvKeys {
		t.Setenv(key, "leaked")
	}
	t.Setenv("PATH", "/bin")

	env := HermeticAmuxEnv()

	for _, key := range blockedEnvKeys {
		if key == "TERM" {
			continue
		}
		if value, ok := lookupEnvEntry(env, key); ok {
			t.Fatalf("%s leaked into hermetic env as %q", key, value)
		}
	}
	if value, ok := lookupEnvEntry(env, "PATH"); !ok || value != "/bin" {
		t.Fatalf("PATH = %q, %t; want /bin, true", value, ok)
	}
	if value, ok := lookupEnvEntry(env, "TERM"); !ok || value != "xterm-256color" {
		t.Fatalf("TERM = %q, %t; want xterm-256color, true", value, ok)
	}
}

func TestHermeticMainEnvAddsHelper(t *testing.T) {
	t.Setenv("AMUX_MAIN_HELPER", "leaked")

	env := HermeticMainEnv()

	if value, ok := lookupEnvEntry(env, "AMUX_MAIN_HELPER"); !ok || value != "1" {
		t.Fatalf("AMUX_MAIN_HELPER = %q, %t; want 1, true", value, ok)
	}
}

func TestNewCommandUsesHermeticEnv(t *testing.T) {
	t.Setenv("AMUX_SESSION", "main")

	cmd := NewCommand("amux", "list")

	if filepath.Base(cmd.Path) != "amux" {
		t.Fatalf("Path = %q, want basename amux", cmd.Path)
	}
	if !slices.Equal(cmd.Args, []string{"amux", "list"}) {
		t.Fatalf("Args = %v, want [amux list]", cmd.Args)
	}
	if value, ok := lookupEnvEntry(cmd.Env, "AMUX_SESSION"); ok {
		t.Fatalf("AMUX_SESSION leaked into command env as %q", value)
	}
}

func TestRemoveEnvKeyDoesNotMutateInput(t *testing.T) {
	t.Parallel()

	input := []string{"A=1", "DROP=old", "B=2"}

	got := RemoveEnvKey(input, "DROP")

	if !slices.Equal(got, []string{"A=1", "B=2"}) {
		t.Fatalf("RemoveEnvKey() = %v, want [A=1 B=2]", got)
	}
	if !slices.Equal(input, []string{"A=1", "DROP=old", "B=2"}) {
		t.Fatalf("input mutated to %v", input)
	}
}

func TestIsolateSocketDirForTestProcessCreatesPrivateDir(t *testing.T) {
	old, hadOld := os.LookupEnv(proto.SocketDirEnv)
	t.Cleanup(func() {
		if hadOld {
			_ = os.Setenv(proto.SocketDirEnv, old)
			return
		}
		_ = os.Unsetenv(proto.SocketDirEnv)
	})
	if err := os.Setenv(proto.SocketDirEnv, "/tmp/leaked-amux-socket-dir"); err != nil {
		t.Fatalf("Setenv(%s): %v", proto.SocketDirEnv, err)
	}

	cleanup, err := IsolateSocketDirForTestProcess("client/pkg")
	if err != nil {
		t.Fatalf("IsolateSocketDirForTestProcess(): %v", err)
	}
	socketDir := os.Getenv(proto.SocketDirEnv)
	if socketDir == "" || socketDir == "/tmp/leaked-amux-socket-dir" {
		t.Fatalf("%s = %q, want private override", proto.SocketDirEnv, socketDir)
	}
	if !strings.HasPrefix(filepath.Base(socketDir), "client-") {
		t.Fatalf("socket dir base = %q, want shortened sanitized prefix", filepath.Base(socketDir))
	}
	if info, err := os.Stat(socketDir); err != nil || !info.IsDir() {
		t.Fatalf("socket dir stat = (%v, %v), want existing dir", info, err)
	}

	cleanup()
	if _, err := os.Stat(socketDir); !os.IsNotExist(err) {
		t.Fatalf("socket dir after cleanup stat err = %v, want not exist", err)
	}
}

func TestShortTempDirHoldsUnixSocketWithLongName(t *testing.T) {
	t.Parallel()

	var dir string
	t.Run("inner", func(t *testing.T) {
		dir = ShortTempDir(t)
		// A long socket name like the ones the server and doctor tests use.
		sock := filepath.Join(dir, "watchdog-recovery-backoff-session.client.12345.pprof")
		ln, err := net.Listen("unix", sock)
		if err != nil {
			t.Fatalf("Listen(%q): %v", sock, err)
		}
		_ = ln.Close()
	})
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("short temp dir after cleanup stat err = %v, want not exist", err)
	}
}

func lookupEnvEntry(env []string, key string) (string, bool) {
	prefix := key + "="
	for _, entry := range env {
		if strings.HasPrefix(entry, prefix) {
			return strings.TrimPrefix(entry, prefix), true
		}
	}
	return "", false
}
