package testutil

import (
	"errors"
	"fmt"
	"image/color"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/weill-labs/amux/internal/testenv"
)

// fakeTB records the first Fatalf and stops the calling goroutine, the way a
// real test's Fatalf does. Only run's goroutine writes it, and run reads it
// after that goroutine has finished.
type fakeTB struct {
	testing.TB
	failure  string
	cleanups []func()
}

func (f *fakeTB) Helper() {}

func (f *fakeTB) Cleanup(fn func()) {
	f.cleanups = append(f.cleanups, fn)
}

func (f *fakeTB) Fatalf(format string, args ...any) {
	f.failure = fmt.Sprintf(format, args...)
	runtime.Goexit()
}

// run calls fn with a fakeTB on its own goroutine and returns the Fatalf
// message, or "" when fn did not fail.
func run(fn func(tb testing.TB)) string {
	tb := &fakeTB{}
	done := make(chan struct{})
	go func() {
		defer close(done)
		fn(tb)
	}()
	<-done
	for _, cleanup := range tb.cleanups {
		cleanup()
	}
	return tb.failure
}

type deadlineErr struct{ err error }

func (d deadlineErr) SetReadDeadline(time.Time) error { return d.err }

type rgba struct{ r, g, b, a uint32 }

func (c rgba) RGBA() (r, g, b, a uint32) { return c.r, c.g, c.b, c.a }

type timeoutErr struct{ timeout bool }

func (e timeoutErr) Error() string   { return "net" }
func (e timeoutErr) Timeout() bool   { return e.timeout }
func (e timeoutErr) Temporary() bool { return false }

func TestMustHelpersSucceed(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "f")
	var decoded struct{ A int }
	got := run(func(tb testing.TB) {
		MustWriteFile(tb, path, []byte(`{"A":1}`), 0o600)
		data, _ := os.ReadFile(path)
		MustUnmarshalJSON(tb, data, &decoded)
		MustSetReadDeadline(tb, deadlineErr{}, time.Now())
		AssertSameColor(tb, color.RGBA{R: 1, A: 255}, rgba{257, 0, 0, 65535})
	})
	if got != "" || decoded.A != 1 {
		t.Fatalf("failure = %q, decoded = %+v; want no failure and A=1", got, decoded)
	}
}

func TestMustHelpersFailLoudly(t *testing.T) {
	t.Parallel()

	missingDir := filepath.Join(t.TempDir(), "missing", "f")
	tests := []struct {
		name string
		call func(tb testing.TB)
		want string
	}{
		{name: "write file", call: func(tb testing.TB) { MustWriteFile(tb, missingDir, nil, 0o600) }, want: "WriteFile("},
		{name: "unmarshal", call: func(tb testing.TB) { MustUnmarshalJSON(tb, []byte("{"), &struct{}{}) }, want: "Unmarshal() error = unexpected end of JSON input\ndata:\n{"},
		{name: "read deadline", call: func(tb testing.TB) { MustSetReadDeadline(tb, deadlineErr{errors.New("closed")}, time.Now()) }, want: "SetReadDeadline() error = closed"},
		{name: "color", call: func(tb testing.TB) { AssertSameColor(tb, rgba{1, 2, 3, 4}, rgba{1, 2, 3, 5}) }, want: "color = (1,2,3,4), want (1,2,3,5)"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := run(tt.call); !strings.Contains(got, tt.want) {
				t.Fatalf("failure = %q, want it to contain %q", got, tt.want)
			}
		})
	}
}

func TestIsTimeoutNetError(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		err  error
		want bool
	}{
		{name: "nil", err: nil, want: false},
		{name: "plain error", err: errors.New("x"), want: false},
		{name: "net error without timeout", err: timeoutErr{timeout: false}, want: false},
		{name: "wrapped timeout", err: fmt.Errorf("read: %w", timeoutErr{timeout: true}), want: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := IsTimeoutNetError(tt.err); got != tt.want {
				t.Fatalf("IsTimeoutNetError(%v) = %v, want %v", tt.err, got, tt.want)
			}
		})
	}
}

func serveUnixHTTP(t *testing.T, handler http.Handler) string {
	t.Helper()
	sockPath := filepath.Join(testenv.ShortTempDir(t), "h.sock")
	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	srv := &http.Server{Handler: handler}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	return sockPath
}

func TestFetchUnixHTTP(t *testing.T) {
	t.Parallel()

	sockPath := serveUnixHTTP(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/ok" {
			_, _ = w.Write([]byte("hello"))
			return
		}
		http.Error(w, "nope", http.StatusNotFound)
	}))

	var body string
	if got := run(func(tb testing.TB) { body = FetchUnixHTTP(tb, sockPath, "/ok", 5*time.Second) }); got != "" || body != "hello" {
		t.Fatalf("FetchUnixHTTP(/ok) = %q, failure %q; want hello", body, got)
	}

	tests := []struct {
		name     string
		sockPath string
		path     string
		want     string
	}{
		{name: "non-200 status", sockPath: sockPath, path: "/missing", want: "status = 404 Not Found, want 200 OK"},
		{name: "bad request path", sockPath: sockPath, path: " bad", want: "NewRequest("},
		{name: "dial failure", sockPath: filepath.Join(t.TempDir(), "absent.sock"), path: "/ok", want: "GET /ok over "},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := run(func(tb testing.TB) { FetchUnixHTTP(tb, tt.sockPath, tt.path, 5*time.Second) }); !strings.Contains(got, tt.want) {
				t.Fatalf("failure = %q, want it to contain %q", got, tt.want)
			}
		})
	}
}
