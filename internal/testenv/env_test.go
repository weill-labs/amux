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
		if value, ok := LookupEnv(env, key); ok {
			t.Fatalf("%s leaked into hermetic env as %q", key, value)
		}
	}
	if value, ok := LookupEnv(env, "PATH"); !ok || value != "/bin" {
		t.Fatalf("PATH = %q, %t; want /bin, true", value, ok)
	}
	if value, ok := LookupEnv(env, "TERM"); !ok || value != "xterm-256color" {
		t.Fatalf("TERM = %q, %t; want xterm-256color, true", value, ok)
	}
}

func TestHermeticMainEnvAddsHelper(t *testing.T) {
	t.Setenv("AMUX_MAIN_HELPER", "leaked")

	env := HermeticMainEnv()

	if value, ok := LookupEnv(env, "AMUX_MAIN_HELPER"); !ok || value != "1" {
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
	if value, ok := LookupEnv(cmd.Env, "AMUX_SESSION"); ok {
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

func TestLookupEnv(t *testing.T) {
	t.Parallel()

	env := []string{"A=1", "AB=2", "EMPTY=", "A=dup"}
	tests := []struct {
		name      string
		key       string
		wantValue string
		wantOK    bool
	}{
		{name: "first entry wins", key: "A", wantValue: "1", wantOK: true},
		{name: "key prefix is not a match", key: "ABC", wantOK: false},
		{name: "empty value is present", key: "EMPTY", wantValue: "", wantOK: true},
		{name: "missing", key: "NOPE", wantOK: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			value, ok := LookupEnv(env, tt.key)
			if value != tt.wantValue || ok != tt.wantOK {
				t.Fatalf("LookupEnv(%q) = %q, %v; want %q, %v", tt.key, value, ok, tt.wantValue, tt.wantOK)
			}
			if got := EnvValue(env, tt.key); got != tt.wantValue {
				t.Fatalf("EnvValue(%q) = %q, want %q", tt.key, got, tt.wantValue)
			}
		})
	}
}

func TestUpsertEnv(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		env  []string
		want []string
	}{
		{name: "overwrites first entry in place", env: []string{"X=0", "K=old", "K=dup"}, want: []string{"X=0", "K=new", "K=dup"}},
		{name: "appends when missing", env: []string{"X=0", "KEY=1"}, want: []string{"X=0", "KEY=1", "K=new"}},
		{name: "appends to empty", env: nil, want: []string{"K=new"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := UpsertEnv(tt.env, "K", "new"); !slices.Equal(got, tt.want) {
				t.Fatalf("UpsertEnv() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestIsolateStateDirForTestProcess(t *testing.T) {
	// Not parallel: the helper sets XDG_STATE_HOME for the whole process;
	// t.Setenv restores the original value afterwards.
	t.Setenv(StateHomeEnv, "/original-state-home")

	cleanup, err := IsolateStateDirForTestProcess("state/test")
	if err != nil {
		t.Fatalf("IsolateStateDirForTestProcess: %v", err)
	}
	dir := os.Getenv(StateHomeEnv)
	if dir == "/original-state-home" || dir == "" {
		t.Fatalf("%s = %q, want a fresh temp dir", StateHomeEnv, dir)
	}
	if info, err := os.Stat(dir); err != nil || !info.IsDir() {
		t.Fatalf("isolated state dir %q not created: %v", dir, err)
	}
	cleanup()
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("cleanup left %q behind (stat err %v)", dir, err)
	}
}
