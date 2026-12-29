package server

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	commandpkg "github.com/weill-labs/amux/internal/server/commands"
)

func TestPprofInfoEndpointReportsRuntimeInfo(t *testing.T) {
	t.Parallel()

	session := fmt.Sprintf("pprof-info-%d", time.Now().UnixNano())
	srv, err := NewServer(session)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	defer srv.Shutdown()
	if err := srv.EnablePprof(); err != nil {
		t.Fatalf("EnablePprof: %v", err)
	}

	body := fetchServerUnixHTTP(t, PprofSocketPath(session), "/debug/amux/info", time.Second)
	var info struct {
		PID        int    `json:"pid"`
		Uptime     string `json:"uptime"`
		Binary     string `json:"binary"`
		Build      string `json:"build"`
		GoVersion  string `json:"go_version"`
		Goroutines int    `json:"goroutines"`
	}
	if err := json.Unmarshal([]byte(body), &info); err != nil {
		t.Fatalf("Unmarshal info: %v\n%s", err, body)
	}
	if info.PID != os.Getpid() {
		t.Fatalf("pid = %d, want %d", info.PID, os.Getpid())
	}
	if info.Uptime == "" {
		t.Fatal("uptime is empty")
	}
	if info.Binary == "" {
		t.Fatal("binary is empty")
	}
	if info.Build == "" {
		t.Fatal("build is empty")
	}
	if !strings.HasPrefix(info.GoVersion, "go") {
		t.Fatalf("go_version = %q, want go*", info.GoVersion)
	}
	if info.Goroutines < 1 {
		t.Fatalf("goroutines = %d, want > 0", info.Goroutines)
	}
}

// pprofHangTimeout bounds a pprof fetch that must not hang behind a wedged
// session.
const pprofHangTimeout = 15 * time.Second

func TestPprofEndpointRespondsWhileSessionMutationPathWedged(t *testing.T) {
	t.Parallel()

	session := fmt.Sprintf("pprof-wedge-%d", time.Now().UnixNano())
	srv, err := NewServer(session)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	// A cleanup, not a defer: cleanups run last-in first-out after defers,
	// so the release registered below unblocks the wedged mutation before
	// Shutdown waits on the session's event loop. With a defer, a failed
	// assertion left Shutdown waiting on the wedge for 30s.
	t.Cleanup(srv.Shutdown)
	if err := srv.EnablePprof(); err != nil {
		t.Fatalf("EnablePprof: %v", err)
	}
	sess := srv.firstSession()
	if sess == nil {
		t.Fatal("server has no session")
	}

	wedgeStarted := make(chan struct{})
	releaseWedge := make(chan struct{})
	var releaseOnce sync.Once
	release := func() {
		releaseOnce.Do(func() {
			close(releaseWedge)
		})
	}
	t.Cleanup(release)
	wedgedDone := make(chan commandpkg.Result, 1)
	go func() {
		wedgedDone <- sess.enqueueCommandMutation(func(*MutationContext) commandpkg.Result {
			close(wedgeStarted)
			<-releaseWedge
			return commandpkg.Result{Output: "released\n"}
		})
	}()

	select {
	case <-wedgeStarted:
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for wedged mutation to start")
	}

	normalDone := make(chan commandpkg.Result, 1)
	go func() {
		normalDone <- sess.enqueueCommandMutation(func(*MutationContext) commandpkg.Result {
			return commandpkg.Result{Output: "normal\n"}
		})
	}()

	select {
	case res := <-normalDone:
		t.Fatalf("normal mutation completed while wedge was active: %+v", res)
	case <-time.After(100 * time.Millisecond):
	}

	// The deadline only has to catch a hang: an endpoint blocked behind the
	// wedge would never answer. It must not bound profiling speed: the
	// profile covers every goroutine in this shared test binary (hundreds,
	// depending on which parallel tests are running), and under -race on a
	// loaded machine it took over a second, failing the old 1s deadline.
	body := fetchServerUnixHTTP(t, PprofSocketPath(session), "/debug/pprof/goroutine?debug=1", pprofHangTimeout)
	if !strings.Contains(body, "goroutine profile:") {
		t.Fatalf("goroutine profile missing header:\n%s", body)
	}

	release()
	select {
	case res := <-wedgedDone:
		if res.Err != nil {
			t.Fatalf("wedged mutation error after release: %v", res.Err)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for wedged mutation to release")
	}
	select {
	case res := <-normalDone:
		if res.Err != nil {
			t.Fatalf("normal mutation error after release: %v", res.Err)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for normal mutation after release")
	}
}

func fetchServerUnixHTTP(t *testing.T, sockPath, path string, timeout time.Duration) string {
	t.Helper()

	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	transport := &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", sockPath)
		},
	}
	t.Cleanup(transport.CloseIdleConnections)

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://amux"+path, nil)
	if err != nil {
		t.Fatalf("NewRequest(%q): %v", path, err)
	}
	resp, err := (&http.Client{Transport: transport}).Do(req)
	if err != nil {
		t.Fatalf("GET %s over %s: %v", path, sockPath, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("ReadAll(%s): %v", path, err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET %s status = %s, want 200 OK\nbody:\n%s", path, resp.Status, body)
	}
	return string(body)
}
