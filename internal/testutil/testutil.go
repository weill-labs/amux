// Package testutil holds small test helpers shared by more than one package's
// tests.
package testutil

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"testing"
	"time"
)

// MustWriteFile writes data to path or fails the test.
func MustWriteFile(tb testing.TB, path string, data []byte, perm os.FileMode) {
	tb.Helper()
	if err := os.WriteFile(path, data, perm); err != nil {
		tb.Fatalf("WriteFile(%q) error = %v", path, err)
	}
}

// MustUnmarshalJSON decodes data into target or fails the test, showing data.
func MustUnmarshalJSON(tb testing.TB, data []byte, target any) {
	tb.Helper()
	if err := json.Unmarshal(data, target); err != nil {
		tb.Fatalf("Unmarshal() error = %v\ndata:\n%s", err, data)
	}
}

// MustSetReadDeadline sets conn's read deadline or fails the test.
func MustSetReadDeadline(tb testing.TB, conn interface{ SetReadDeadline(time.Time) error }, deadline time.Time) {
	tb.Helper()
	if err := conn.SetReadDeadline(deadline); err != nil {
		tb.Fatalf("SetReadDeadline() error = %v", err)
	}
}

// IsTimeoutNetError reports whether err is a net.Error that timed out.
func IsTimeoutNetError(err error) bool {
	netErr, ok := errors.AsType[net.Error](err)
	return ok && netErr.Timeout()
}

// FetchUnixHTTP GETs path from the HTTP server on the Unix socket sockPath and
// returns the body, failing the test unless the status is 200 OK.
func FetchUnixHTTP(tb testing.TB, sockPath, path string, timeout time.Duration) string {
	tb.Helper()

	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	transport := &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", sockPath)
		},
	}
	tb.Cleanup(transport.CloseIdleConnections)

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://amux"+path, nil)
	if err != nil {
		tb.Fatalf("NewRequest(%q): %v", path, err)
	}

	resp, err := (&http.Client{Transport: transport}).Do(req)
	if err != nil {
		tb.Fatalf("GET %s over %s: %v", path, sockPath, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		tb.Fatalf("GET %s status = %s, want 200 OK\nbody:\n%s", path, resp.Status, body)
	}

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		tb.Fatalf("ReadAll(%s): %v", path, err)
	}
	return string(body)
}

// AssertSameColor fails the test unless got and want have the same RGBA.
func AssertSameColor(tb testing.TB, got, want interface{ RGBA() (r, g, b, a uint32) }) {
	tb.Helper()
	gotR, gotG, gotB, gotA := got.RGBA()
	wantR, wantG, wantB, wantA := want.RGBA()
	if gotR != wantR || gotG != wantG || gotB != wantB || gotA != wantA {
		tb.Fatalf("color = (%d,%d,%d,%d), want (%d,%d,%d,%d)",
			gotR, gotG, gotB, gotA, wantR, wantG, wantB, wantA)
	}
}
