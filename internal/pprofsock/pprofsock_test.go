package pprofsock

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// shortSocketPath returns a socket path short enough for the macOS sun_path
// limit, which t.TempDir() paths exceed.
func shortSocketPath(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "pps")
	if err != nil {
		t.Fatalf("MkdirTemp: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return filepath.Join(dir, "p.sock")
}

func get(t *testing.T, sockPath, path string) (int, string) {
	t.Helper()
	client := &http.Client{
		Timeout: 5 * time.Second,
		Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", sockPath)
		}},
	}
	resp, err := client.Get("http://pprof" + path)
	if err != nil {
		t.Fatalf("GET %s: %v", path, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return resp.StatusCode, string(body)
}

func TestListenServesPprofAndExtraRoutes(t *testing.T) {
	t.Parallel()

	sockPath := shortSocketPath(t)
	endpoint, err := Listen(sockPath, func(mux *http.ServeMux) {
		mux.HandleFunc("/debug/extra", func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.WriteString(w, "extra-route")
		})
	}, nil)
	if err != nil {
		t.Fatalf("Listen: %v", err)
	}
	defer endpoint.Close()

	if code, _ := get(t, sockPath, "/debug/pprof/goroutine?debug=1"); code != http.StatusOK {
		t.Fatalf("GET goroutine profile status = %d, want 200", code)
	}
	if code, body := get(t, sockPath, "/debug/extra"); code != http.StatusOK || body != "extra-route" {
		t.Fatalf("GET extra route = (%d, %q), want (200, extra-route)", code, body)
	}
	info, err := os.Stat(sockPath)
	if err != nil {
		t.Fatalf("stat socket: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("socket mode = %v, want 0600", perm)
	}
}

func TestListenRejectsLiveEndpoint(t *testing.T) {
	t.Parallel()

	sockPath := shortSocketPath(t)
	first, err := Listen(sockPath, nil, nil)
	if err != nil {
		t.Fatalf("Listen(first): %v", err)
	}
	defer first.Close()

	if _, err := Listen(sockPath, nil, nil); err == nil {
		t.Fatal("Listen on a live endpoint succeeded, want already-running error")
	}
}

func TestListenReplacesStaleSocket(t *testing.T) {
	t.Parallel()

	sockPath := shortSocketPath(t)
	if err := os.WriteFile(sockPath, nil, 0o600); err != nil {
		t.Fatalf("write stale socket file: %v", err)
	}

	endpoint, err := Listen(sockPath, nil, nil)
	if err != nil {
		t.Fatalf("Listen over stale socket: %v", err)
	}
	defer endpoint.Close()
	if code, _ := get(t, sockPath, "/debug/pprof/"); code != http.StatusOK {
		t.Fatalf("GET pprof index status = %d, want 200", code)
	}
}

func TestListenFailsWhenSocketDirMissing(t *testing.T) {
	t.Parallel()

	sockPath := filepath.Join(shortSocketPath(t)+".missing", "p.sock")
	if _, err := Listen(sockPath, nil, nil); err == nil {
		t.Fatal("Listen in a missing directory succeeded, want listen error")
	}
}

func TestCloseRemovesSocketWithoutCallingOnStop(t *testing.T) {
	t.Parallel()

	sockPath := shortSocketPath(t)
	stopped := make(chan error, 1)
	endpoint, err := Listen(sockPath, nil, func(err error) { stopped <- err })
	if err != nil {
		t.Fatalf("Listen: %v", err)
	}

	endpoint.Close()

	if _, err := os.Stat(sockPath); !os.IsNotExist(err) {
		t.Fatalf("socket still present after Close, stat err = %v", err)
	}
	select {
	case err := <-stopped:
		t.Fatalf("onStop called on normal Close with %v", err)
	default:
	}
}

func TestCloseNilEndpointIsNoOp(t *testing.T) {
	t.Parallel()

	var endpoint *Endpoint
	endpoint.Close()
}

func TestIsNormalServeExit(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		err  error
		want bool
	}{
		{name: "nil", err: nil, want: true},
		{name: "server closed", err: http.ErrServerClosed, want: true},
		{name: "closed connection", err: errors.New("accept unix p.sock: use of closed network connection"), want: true},
		{name: "other error", err: errors.New("accept: too many open files"), want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := isNormalServeExit(tt.err); got != tt.want {
				t.Fatalf("isNormalServeExit(%v) = %v, want %v", tt.err, got, tt.want)
			}
		})
	}
}
