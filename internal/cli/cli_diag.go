package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/weill-labs/amux/internal/config"
	"github.com/weill-labs/amux/internal/server"
)

type diagDeps struct {
	readFile func(string) ([]byte, error)
	logPath  func(string) string
}

func parseDiagOutputFlag(args []string) (string, error) {
	switch len(args) {
	case 0:
		return "", nil
	case 2:
		if args[0] != "--output" || args[1] == "" {
			return "", errors.New(debugUsage)
		}
		return args[1], nil
	default:
		return "", errors.New(debugUsage)
	}
}

func writeGoroutineSummary(w io.Writer, dump []byte) error {
	count, states := summarizeGoroutineStates(dump)
	if _, err := fmt.Fprintf(w, "goroutines: %d\nstates:\n", count); err != nil {
		return err
	}
	names := make([]string, 0, len(states))
	for name := range states {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		if _, err := fmt.Fprintf(w, "  %s: %d\n", name, states[name]); err != nil {
			return err
		}
	}
	return nil
}

func summarizeGoroutineStates(dump []byte) (int, map[string]int) {
	states := make(map[string]int)
	for _, rawLine := range strings.Split(string(dump), "\n") {
		line := strings.TrimSpace(rawLine)
		if !strings.HasPrefix(line, "goroutine ") {
			continue
		}
		start := strings.Index(line, "[")
		end := strings.Index(line, "]")
		if start < 0 || end <= start {
			continue
		}
		state := strings.TrimSpace(line[start+1 : end])
		if comma := strings.Index(state, ","); comma >= 0 {
			state = strings.TrimSpace(state[:comma])
		}
		if state == "" {
			state = "unknown"
		}
		states[state]++
	}
	count := 0
	for _, n := range states {
		count += n
	}
	return count, states
}

func writeDiagInfo(w io.Writer, sessionName string, body []byte, deps diagDeps) error {
	var info server.DiagInfo
	if err := json.Unmarshal(body, &info); err != nil {
		return fmt.Errorf("decoding info: %w", err)
	}
	if _, err := fmt.Fprintf(w, "pid: %d\nuptime: %s\nbinary: %s\nbuild: %s\ngo: %s\ngoroutines: %d\n",
		info.PID, info.Uptime, info.Binary, info.Build, info.GoVersion, info.Goroutines); err != nil {
		return err
	}
	lines, err := recentWatchdogLogLines(deps.readFile, deps.logPath(sessionName), 10)
	if err != nil {
		return err
	}
	if _, err := fmt.Fprintln(w, "recent event_loop_watchdog log lines:"); err != nil {
		return err
	}
	if len(lines) == 0 {
		_, err := fmt.Fprintln(w, "(none)")
		return err
	}
	for _, line := range lines {
		if _, err := fmt.Fprintln(w, line); err != nil {
			return err
		}
	}
	return nil
}

func recentWatchdogLogLines(readFile func(string) ([]byte, error), path string, limit int) ([]string, error) {
	data, err := readFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("reading watchdog log %s: %w", path, err)
	}
	lines := make([]string, 0)
	for _, line := range strings.Split(string(data), "\n") {
		if strings.Contains(line, "event_loop_watchdog") {
			lines = append(lines, line)
		}
	}
	if limit > 0 && len(lines) > limit {
		lines = lines[len(lines)-limit:]
	}
	return lines, nil
}

func diagSessionLogPath(sessionName string) string {
	logDir := os.Getenv("AMUX_LOG_DIR")
	if logDir == "" {
		logDir = server.SocketDir()
	}
	return filepath.Join(logDir, sessionName+".log")
}

type diagUnavailableError struct {
	sessionName string
	cause       error
}

func (e *diagUnavailableError) Error() string {
	msg := fmt.Sprintf("pprof diagnostics socket is not available for session %q; enable [debug] pprof = true in ~/.config/amux/config.toml and restart amux", e.sessionName)
	if e.cause == nil {
		return msg
	}
	return msg + ": " + e.cause.Error()
}

func (e *diagUnavailableError) Unwrap() error {
	return e.cause
}

func diagPprofUnavailableError(sessionName string, cause error) error {
	return &diagUnavailableError{sessionName: sessionName, cause: cause}
}

type diagDiscoveryDeps struct {
	serverSocketPath func(string) string
	pprofSocketPath  func(string) string
	runSS            func(context.Context) ([]byte, error)
	probe            func(context.Context, string) error
}

func discoverDiagPprofSocket(ctx context.Context, sessionName string, cfg *config.Config) (string, error) {
	return discoverDiagPprofSocketWithDeps(ctx, sessionName, cfg, diagDiscoveryDeps{})
}

func discoverDiagPprofSocketWithDeps(ctx context.Context, sessionName string, cfg *config.Config, deps diagDiscoveryDeps) (string, error) {
	deps = fillDiagDiscoveryDeps(deps)
	mainSocket := deps.serverSocketPath(sessionName)
	directPprofSocket := deps.pprofSocketPath(sessionName)

	if ssOutput, err := deps.runSS(ctx); err == nil {
		if sockPath := pprofSocketFromSS(ssOutput, mainSocket); sockPath != "" {
			if err := deps.probe(ctx, sockPath); err == nil {
				return sockPath, nil
			}
		}
	}

	if directPprofSocket != "" {
		if err := deps.probe(ctx, directPprofSocket); err == nil {
			return directPprofSocket, nil
		}
	}
	return "", diagPprofUnavailableError(sessionName, os.ErrNotExist)
}

func fillDiagDiscoveryDeps(deps diagDiscoveryDeps) diagDiscoveryDeps {
	if deps.serverSocketPath == nil {
		deps.serverSocketPath = server.SocketPath
	}
	if deps.pprofSocketPath == nil {
		deps.pprofSocketPath = server.PprofSocketPath
	}
	if deps.runSS == nil {
		deps.runSS = runSSUnixListeners
	}
	if deps.probe == nil {
		deps.probe = probeDiagPprofSocket
	}
	return deps
}

func runSSUnixListeners(ctx context.Context) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	return exec.CommandContext(ctx, "ss", "-lxp").Output()
}

func pprofSocketFromSS(output []byte, mainSocket string) string {
	lines := bytes.Split(output, []byte{'\n'})
	pid := ""
	for _, lineBytes := range lines {
		line := string(lineBytes)
		if ssLineSocketPath(line) != mainSocket {
			continue
		}
		pid = ssLinePID(line)
		if pid != "" {
			break
		}
	}
	if pid == "" {
		return ""
	}
	for _, lineBytes := range lines {
		line := string(lineBytes)
		if !strings.Contains(line, ".pprof") || !strings.Contains(line, "pid="+pid) {
			continue
		}
		if path := ssLineSocketPath(line); strings.HasSuffix(path, ".pprof") {
			return path
		}
	}
	return ""
}

func ssLinePID(line string) string {
	idx := strings.Index(line, "pid=")
	if idx < 0 {
		return ""
	}
	start := idx + len("pid=")
	end := start
	for end < len(line) && line[end] >= '0' && line[end] <= '9' {
		end++
	}
	return line[start:end]
}

func ssLineSocketPath(line string) string {
	for _, field := range strings.Fields(line) {
		if strings.HasPrefix(field, "/") {
			return field
		}
	}
	return ""
}

func probeDiagPprofSocket(ctx context.Context, sockPath string) error {
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()

	transport := &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", sockPath)
		},
	}
	defer transport.CloseIdleConnections()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://amux/debug/pprof/", nil)
	if err != nil {
		return err
	}
	resp, err := (&http.Client{Transport: transport}).Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("pprof probe returned %s", resp.Status)
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 32*1024))
	return nil
}
