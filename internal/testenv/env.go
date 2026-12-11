package testenv

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/weill-labs/amux/internal/proto"
)

var blockedEnvKeys = []string{
	"AMUX_CLIENT_CAPABILITIES",
	"AMUX_COLOR_PROFILE",
	"AMUX_LOG_DIR",
	"AMUX_MAIN_HELPER",
	"AMUX_PANE",
	"AMUX_SESSION",
	"AMUX_SOCKET_DIR",
	"CLICOLOR",
	"CLICOLOR_FORCE",
	"COLORTERM",
	"NO_COLOR",
	"SSH_CLIENT",
	"SSH_CONNECTION",
	"SSH_TTY",
	"TERM",
	"TERM_PROGRAM",
	"TMUX",
}

func HermeticAmuxEnv() []string {
	env := append([]string{}, os.Environ()...)
	for _, key := range blockedEnvKeys {
		env = RemoveEnvKey(env, key)
	}
	return append(env, "TERM=xterm-256color")
}

func HermeticMainEnv() []string {
	return append(HermeticAmuxEnv(), "AMUX_MAIN_HELPER=1")
}

func NewCommand(name string, args ...string) *exec.Cmd {
	return NewCommandContext(context.Background(), name, args...)
}

func NewCommandContext(ctx context.Context, name string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = HermeticAmuxEnv()
	return cmd
}

func IsolateSocketDirForTestProcess(prefix string) (func(), error) {
	socketDir, err := os.MkdirTemp(shortSocketTempRoot(), sanitizeSocketDirPrefix(prefix)+"-")
	if err != nil {
		return nil, fmt.Errorf("creating isolated socket dir: %w", err)
	}
	if err := os.Setenv(proto.SocketDirEnv, socketDir); err != nil {
		_ = os.RemoveAll(socketDir)
		return nil, fmt.Errorf("setting %s: %w", proto.SocketDirEnv, err)
	}

	return func() { _ = os.RemoveAll(socketDir) }, nil
}

// StateHomeEnv is the variable amux reads for its state dir, where servers
// write crash checkpoints (see checkpoint.CrashCheckpointDir).
const StateHomeEnv = "XDG_STATE_HOME"

// IsolateStateDirForTestProcess points XDG_STATE_HOME at a fresh temp dir for
// the rest of the test process, so servers that tests run in-process write
// their crash checkpoints there instead of into the user's ~/.local/state.
func IsolateStateDirForTestProcess(prefix string) (func(), error) {
	stateDir, err := os.MkdirTemp("", sanitizeSocketDirPrefix(prefix)+"-state-")
	if err != nil {
		return nil, fmt.Errorf("creating isolated state dir: %w", err)
	}
	if err := os.Setenv(StateHomeEnv, stateDir); err != nil {
		_ = os.RemoveAll(stateDir)
		return nil, fmt.Errorf("setting %s: %w", StateHomeEnv, err)
	}
	return func() { _ = os.RemoveAll(stateDir) }, nil
}

// ShortTempDir returns a fresh directory, removed at test cleanup, whose path
// is short enough to hold Unix sockets. t.TempDir() lives under $TMPDIR, which
// on macOS is a /var/folders/... path long enough that a socket inside it can
// exceed the 104-byte sun_path limit and fail to bind with EINVAL.
func ShortTempDir(tb testing.TB) string {
	tb.Helper()
	dir, err := os.MkdirTemp(shortSocketTempRoot(), "amux-")
	if err != nil {
		tb.Fatalf("creating short temp dir: %v", err)
	}
	tb.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

func shortSocketTempRoot() string {
	if info, err := os.Stat("/tmp"); err == nil && info.IsDir() {
		return "/tmp"
	}
	return os.TempDir()
}

// LookupEnv returns the value of key in env, a list of KEY=VALUE entries, and
// whether key is present. The first entry for key wins.
func LookupEnv(env []string, key string) (string, bool) {
	prefix := key + "="
	for _, entry := range env {
		if strings.HasPrefix(entry, prefix) {
			return strings.TrimPrefix(entry, prefix), true
		}
	}
	return "", false
}

// EnvValue returns the value of key in env, or "" when key is absent.
func EnvValue(env []string, key string) string {
	value, _ := LookupEnv(env, key)
	return value
}

// UpsertEnv sets key to value in env: it overwrites the first entry for key
// in place, or appends one when key is absent, and returns env.
func UpsertEnv(env []string, key, value string) []string {
	prefix := key + "="
	for i, entry := range env {
		if strings.HasPrefix(entry, prefix) {
			env[i] = prefix + value
			return env
		}
	}
	return append(env, prefix+value)
}

// RemoveEnvKey returns a copy of env without any entry for key.
func RemoveEnvKey(env []string, key string) []string {
	prefix := key + "="
	filtered := make([]string, 0, len(env))
	for _, entry := range env {
		if strings.HasPrefix(entry, prefix) {
			continue
		}
		filtered = append(filtered, entry)
	}
	return filtered
}

func sanitizeSocketDirPrefix(prefix string) string {
	prefix = strings.NewReplacer("/", "-", "\\", "-").Replace(prefix)
	prefix = strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z':
			return r
		case r >= 'A' && r <= 'Z':
			return r
		case r >= '0' && r <= '9':
			return r
		default:
			return '-'
		}
	}, prefix)
	prefix = strings.Trim(prefix, "-")
	if prefix == "" || prefix == "." {
		return "amux-test"
	}
	if len(prefix) > 6 {
		return prefix[:6]
	}
	return prefix
}
