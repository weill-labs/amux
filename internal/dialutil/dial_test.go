package dialutil

import (
	"errors"
	"fmt"
	"net"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestDialTimeoutDefaults(t *testing.T) {
	t.Parallel()

	if DefaultDialTimeout != 2*time.Second {
		t.Fatalf("DefaultDialTimeout = %v, want 2s", DefaultDialTimeout)
	}
	if StaleProbeDialTimeout != 500*time.Millisecond {
		t.Fatalf("StaleProbeDialTimeout = %v, want 500ms", StaleProbeDialTimeout)
	}
}

func TestDialUnixMissingSocketReturnsBeforeTimeout(t *testing.T) {
	t.Parallel()

	missingPath := filepath.Join(t.TempDir(), "missing.sock")
	timeout := 80 * time.Millisecond

	start := time.Now()
	conn, err := DialUnixWithDefault(missingPath, timeout)
	elapsed := time.Since(start)
	if conn != nil {
		conn.Close()
	}
	if err == nil {
		t.Fatal("DialUnixWithDefault() error = nil, want missing-socket error")
	}
	if isTimeoutError(err) {
		t.Fatalf("DialUnixWithDefault() error = %v, want non-timeout missing-socket error", err)
	}
	if elapsed > timeout {
		t.Fatalf("DialUnixWithDefault() returned in %v, want before timeout %v", elapsed, timeout)
	}
}

func TestDialTimeoutFromEnvWarnsAndUsesDefaultOnParseError(t *testing.T) {
	t.Setenv(EnvDialTimeout, "garbage")
	var warnings []string

	got := TimeoutFromEnvWithLogger(75*time.Millisecond, func(format string, args ...any) {
		warnings = append(warnings, fmt.Sprintf(format, args...))
	})

	if got != 75*time.Millisecond {
		t.Fatalf("TimeoutFromEnvWithLogger() = %v, want default", got)
	}
	if len(warnings) != 1 {
		t.Fatalf("warnings = %d, want 1", len(warnings))
	}
	if !strings.Contains(warnings[0], EnvDialTimeout) || !strings.Contains(warnings[0], "garbage") {
		t.Fatalf("warning = %q, want env var name and invalid value", warnings[0])
	}
}

func isTimeoutError(err error) bool {
	var netErr net.Error
	return errors.As(err, &netErr) && netErr.Timeout()
}
