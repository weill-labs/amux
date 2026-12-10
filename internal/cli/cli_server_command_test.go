package cli

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/weill-labs/amux/internal/server"
)

// fakeCommandServer reads one command message from conn, reports it on got,
// then writes replies in order and closes conn.
func fakeCommandServer(conn net.Conn, replies []*server.Message, got chan<- *server.Message) {
	defer conn.Close()
	msg, err := server.NewReader(conn).ReadMsg()
	if err != nil {
		got <- nil
		return
	}
	got <- msg
	w := server.NewWriter(conn)
	for _, reply := range replies {
		if err := w.WriteMsg(reply); err != nil {
			return
		}
	}
}

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, errors.New("write failed") }

func TestExchangeServerCommand(t *testing.T) {
	t.Parallel()

	result := func(out, errText string) *server.Message {
		return &server.Message{Type: server.MsgTypeCmdResult, CmdOutput: out, CmdErr: errText}
	}
	bell := &server.Message{Type: server.MsgTypeBell}
	layout := &server.Message{Type: server.MsgTypeLayout}

	tests := []struct {
		name    string
		opts    serverCommandOptions
		replies []*server.Message
		failOut bool
		wantOut string
		wantErr string
		wantEOF bool
	}{
		{name: "writes result output", replies: []*server.Message{result("ok\n", "")}, wantOut: "ok\n"},
		{name: "returns result error", replies: []*server.Message{result("ignored", "boom")}, wantErr: "boom"},
		{name: "skips non-result messages", replies: []*server.Message{layout, result("ok", "")}, wantOut: "ok"},
		{name: "echoes bells when asked", opts: serverCommandOptions{echoBell: true}, replies: []*server.Message{bell, result("ok", "")}, wantOut: "\aok"},
		{name: "skips bells by default", replies: []*server.Message{bell, result("ok", "")}, wantOut: "ok"},
		{name: "connection closed before result", replies: []*server.Message{layout}, wantEOF: true},
		{name: "bell write error", opts: serverCommandOptions{echoBell: true}, replies: []*server.Message{bell}, failOut: true, wantErr: "write failed"},
		{name: "output write error", replies: []*server.Message{result("ok", "")}, failOut: true, wantErr: "write failed"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			clientConn, serverConn := net.Pipe()
			defer clientConn.Close()
			got := make(chan *server.Message, 1)
			go fakeCommandServer(serverConn, tt.replies, got)

			var out bytes.Buffer
			var w io.Writer = &out
			if tt.failOut {
				w = failingWriter{}
			}
			err := exchangeServerCommand(clientConn, w, "list", []string{"--no-cwd"}, tt.opts)

			msg := <-got
			if msg == nil || msg.Type != server.MsgTypeCommand || msg.CmdName != "list" || len(msg.CmdArgs) != 1 || msg.CmdArgs[0] != "--no-cwd" {
				t.Fatalf("server got %+v, want list command with --no-cwd", msg)
			}
			switch {
			case tt.wantEOF:
				if !errors.Is(err, io.EOF) {
					t.Fatalf("err = %v, want EOF", err)
				}
			case tt.wantErr != "":
				if err == nil || err.Error() != tt.wantErr {
					t.Fatalf("err = %v, want %q", err, tt.wantErr)
				}
			default:
				if err != nil {
					t.Fatalf("err = %v", err)
				}
			}
			if out.String() != tt.wantOut {
				t.Fatalf("output = %q, want %q", out.String(), tt.wantOut)
			}
		})
	}
}

func TestExchangeServerCommandWriteError(t *testing.T) {
	t.Parallel()

	clientConn, serverConn := net.Pipe()
	serverConn.Close()
	defer clientConn.Close()

	err := exchangeServerCommand(clientConn, io.Discard, "list", nil, serverCommandOptions{})
	if !errors.Is(err, io.ErrClosedPipe) {
		t.Fatalf("err = %v, want closed pipe", err)
	}
}

// shortSocketPath returns a unix socket path short enough for macOS.
func shortSocketPath(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "amux-rsc")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	return filepath.Join(dir, "s")
}

func TestRunServerCommandAtPath(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		reply   bool
		listen  bool
		timeout time.Duration
		wantOut string
		wantErr func(error) bool
	}{
		{
			name:    "round trip",
			listen:  true,
			reply:   true,
			wantOut: "ok",
		},
		{
			name: "dial error",
			wantErr: func(err error) bool {
				return err != nil && strings.HasPrefix(err.Error(), "connecting to server: ")
			},
		},
		{
			name:    "context deadline bounds the exchange",
			listen:  true,
			timeout: 50 * time.Millisecond,
			wantErr: func(err error) bool { return errors.Is(err, os.ErrDeadlineExceeded) },
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			sockPath := shortSocketPath(t)
			if tt.listen {
				ln, err := net.Listen("unix", sockPath)
				if err != nil {
					t.Fatal(err)
				}
				defer ln.Close()
				done := make(chan struct{})
				defer func() { <-done }()
				go func() {
					defer close(done)
					conn, err := ln.Accept()
					if err != nil {
						return
					}
					if !tt.reply {
						// Hold the connection open until the client gives up.
						_, _ = io.Copy(io.Discard, conn)
						conn.Close()
						return
					}
					got := make(chan *server.Message, 1)
					fakeCommandServer(conn, []*server.Message{{Type: server.MsgTypeCmdResult, CmdOutput: "ok"}}, got)
				}()
			}

			ctx := context.Background()
			if tt.timeout > 0 {
				var cancel context.CancelFunc
				ctx, cancel = context.WithTimeout(ctx, tt.timeout)
				defer cancel()
			}
			var out bytes.Buffer
			err := runServerCommandAtPath(ctx, &out, sockPath, "list", nil, serverCommandOptions{})
			if tt.wantErr != nil {
				if !tt.wantErr(err) {
					t.Fatalf("unexpected err = %v", err)
				}
			} else if err != nil {
				t.Fatalf("err = %v", err)
			}
			if out.String() != tt.wantOut {
				t.Fatalf("output = %q, want %q", out.String(), tt.wantOut)
			}
		})
	}
}

func TestRunServerCommandWithIOMissingSession(t *testing.T) {
	t.Parallel()

	session := "rsc-missing-" + strings.ReplaceAll(t.Name(), "/", "-")
	err := runServerCommandWithIO(io.Discard, session, "list", nil)
	if err == nil || !strings.HasPrefix(err.Error(), "connecting to server: ") {
		t.Fatalf("err = %v, want connecting to server error", err)
	}
}

func TestRunDoctorServerCommandMissingSession(t *testing.T) {
	t.Parallel()

	session := "rsc-missing-" + strings.ReplaceAll(t.Name(), "/", "-")
	out, err := runDoctorServerCommand(context.Background(), session, "list", nil)
	if out != "" || err == nil || !strings.HasPrefix(err.Error(), "connecting to server: ") {
		t.Fatalf("runDoctorServerCommand() = %q, %v; want empty output and connecting to server error", out, err)
	}
}
