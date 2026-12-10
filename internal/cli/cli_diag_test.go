package cli

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/weill-labs/amux/internal/config"
)

func TestRunDebugGoroutinesSummaryReportsStateHistogram(t *testing.T) {
	t.Parallel()

	dump := `goroutine 1 [running]:
main.main()

goroutine 7 [IO wait, 2 minutes]:
net.(*pollDesc).wait()

goroutine 8 [chan receive]:
main.worker()
`

	var out bytes.Buffer
	err := runDebugCommandWithFullDeps(context.Background(), &out, "diag-session", []string{"goroutines", "--summary"}, debugDeps{
		loadConfig: func() (*config.Config, error) {
			return &config.Config{Debug: config.DebugConfig{Pprof: true}}, nil
		},
		discoverSocket: func(context.Context, string, *config.Config) (string, error) {
			return "/tmp/live.pprof", nil
		},
		fetch: func(req debugEndpointRequest) ([]byte, error) {
			if req.path != "/debug/pprof/goroutine?debug=2" {
				t.Fatalf("path = %q, want goroutine dump path", req.path)
			}
			return []byte(dump), nil
		},
	})
	if err != nil {
		t.Fatalf("debug goroutines --summary: %v", err)
	}

	want := "goroutines: 3\nstates:\n  IO wait: 1\n  chan receive: 1\n  running: 1\n"
	if got := out.String(); got != want {
		t.Fatalf("stdout = %q, want %q", got, want)
	}
}

func TestRunDebugInfoFormatsEndpointAndWatchdogLines(t *testing.T) {
	t.Parallel()

	logPath := filepath.Join(t.TempDir(), "diag-session.log")
	logData := strings.Join([]string{
		`{"event":"startup"}`,
		`{"event":"event_loop_watchdog","elapsed":"31s","command_type":"server.sessionEventCommand"}`,
		`plain event_loop_watchdog fallback line`,
		`{"event":"shutdown"}`,
	}, "\n")

	var out bytes.Buffer
	err := runDebugCommandWithFullDeps(context.Background(), &out, "diag-session", []string{"info"}, debugDeps{
		loadConfig: func() (*config.Config, error) {
			return &config.Config{Debug: config.DebugConfig{Pprof: true}}, nil
		},
		discoverSocket: func(context.Context, string, *config.Config) (string, error) {
			return "/tmp/live.pprof", nil
		},
		fetch: func(req debugEndpointRequest) ([]byte, error) {
			if req.path != "/debug/amux/info" {
				t.Fatalf("path = %q, want /debug/amux/info", req.path)
			}
			return []byte(`{"pid":123,"uptime":"2s","binary":"/bin/amux","build":"abc123","go_version":"go1.25.0","goroutines":17}`), nil
		},
		readFile: func(path string) ([]byte, error) {
			if path != logPath {
				t.Fatalf("log path = %q, want %q", path, logPath)
			}
			return []byte(logData), nil
		},
		logPath: func(session string) string {
			if session != "diag-session" {
				t.Fatalf("session = %q, want diag-session", session)
			}
			return logPath
		},
	})
	if err != nil {
		t.Fatalf("debug info: %v", err)
	}

	got := out.String()
	for _, want := range []string{
		"pid: 123\n",
		"uptime: 2s\n",
		"binary: /bin/amux\n",
		"build: abc123\n",
		"go: go1.25.0\n",
		"goroutines: 17\n",
		"recent event_loop_watchdog log lines:\n",
		`{"event":"event_loop_watchdog","elapsed":"31s","command_type":"server.sessionEventCommand"}`,
		"plain event_loop_watchdog fallback line",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("info output missing %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, `"event":"startup"`) {
		t.Fatalf("info output included unrelated log line:\n%s", got)
	}
}

func TestRunDebugMissingPprofSocketErrorNamesConfigAndRestart(t *testing.T) {
	t.Parallel()

	var out bytes.Buffer
	err := runDebugCommandWithFullDeps(context.Background(), &out, "diag-session", []string{"goroutines"}, debugDeps{
		loadConfig: func() (*config.Config, error) {
			return &config.Config{Debug: config.DebugConfig{Pprof: true}}, nil
		},
		discoverSocket: func(context.Context, string, *config.Config) (string, error) {
			return "", os.ErrNotExist
		},
	})
	if err == nil {
		t.Fatal("debug goroutines error = nil, want missing pprof error")
	}
	for _, want := range []string{"[debug] pprof = true", "~/.config/amux/config.toml", "restart"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("error = %q, want substring %q", err.Error(), want)
		}
	}
	if out.Len() != 0 {
		t.Fatalf("stdout = %q, want empty", out.String())
	}
}

func TestDiscoverDiagPprofSocketUsesLivePIDFromSS(t *testing.T) {
	t.Parallel()

	session := "diag-session"
	mainSocket := "/tmp/amux-1000/diag-session"
	pprofSocket := "/tmp/amux-1000/diag-session.pprof"
	prefixSocket := "/tmp/amux-1000/diag-session-2"
	prefixPprofSocket := "/tmp/amux-1000/diag-session-2.pprof"
	staleSocket := "/tmp/amux-1000/stale.pprof"
	ssOutput := strings.Join([]string{
		`u_str LISTEN 0 4096 ` + prefixSocket + ` 123 * 0 users:(("amux",pid=3131,fd=7))`,
		`u_str LISTEN 0 4096 ` + prefixPprofSocket + ` 123 * 0 users:(("amux",pid=3131,fd=8))`,
		`u_str LISTEN 0 4096 ` + mainSocket + ` 123 * 0 users:(("amux",pid=4242,fd=7))`,
		`u_str LISTEN 0 4096 ` + staleSocket + ` 123 * 0 users:(("amux",pid=9999,fd=7))`,
		`u_str LISTEN 0 4096 ` + pprofSocket + ` 123 * 0 users:(("amux",pid=4242,fd=8))`,
	}, "\n")

	var probed []string
	got, err := discoverDiagPprofSocketWithDeps(context.Background(), session, &config.Config{Debug: config.DebugConfig{Pprof: true}}, diagDiscoveryDeps{
		serverSocketPath: func(string) string { return mainSocket },
		pprofSocketPath:  func(string) string { return "/tmp/amux-1000/diag-session.pprof" },
		runSS: func(context.Context) ([]byte, error) {
			return []byte(ssOutput), nil
		},
		probe: func(ctx context.Context, path string) error {
			probed = append(probed, path)
			if path != pprofSocket {
				t.Fatalf("probed path = %q, want %q", path, pprofSocket)
			}
			return nil
		},
	})
	if err != nil {
		t.Fatalf("discoverDiagPprofSocketWithDeps: %v", err)
	}
	if got != pprofSocket {
		t.Fatalf("socket = %q, want %q", got, pprofSocket)
	}
	if len(probed) != 1 {
		t.Fatalf("probed = %v, want one probe", probed)
	}
}

func TestDiscoverDiagPprofSocketFallsBackToSessionSocket(t *testing.T) {
	t.Parallel()

	session := "diag-session"
	liveSocket := "/tmp/amux-1000/diag-session.pprof"

	var probes []string
	got, err := discoverDiagPprofSocketWithDeps(context.Background(), session, &config.Config{Debug: config.DebugConfig{Pprof: true}}, diagDiscoveryDeps{
		serverSocketPath: func(string) string { return "/tmp/amux-1000/diag-session" },
		pprofSocketPath:  func(string) string { return liveSocket },
		runSS: func(context.Context) ([]byte, error) {
			return nil, errors.New("ss unavailable")
		},
		probe: func(ctx context.Context, path string) error {
			probes = append(probes, path)
			if path == liveSocket {
				return nil
			}
			return errors.New("stale")
		},
	})
	if err != nil {
		t.Fatalf("discoverDiagPprofSocketWithDeps fallback: %v", err)
	}
	if got != liveSocket {
		t.Fatalf("socket = %q, want %q", got, liveSocket)
	}
	if len(probes) != 1 || probes[0] != liveSocket {
		t.Fatalf("probes = %v, want only exact session socket probe", probes)
	}
}
