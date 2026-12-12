package cli

import (
	"net"
	"path/filepath"
	"testing"
	"time"

	"github.com/weill-labs/amux/internal/testenv"
)

func TestParseServerArgs(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		args     []string
		wantName string
		wantOpts ServerOptions
		wantErr  string
	}{
		{name: "no args uses the fallback", wantName: "main"},
		{name: "name only", args: []string{"work"}, wantName: "work"},
		{
			name:     "flags after the name",
			args:     []string{"work", "--idle-settle", "500ms", "--checkpoint-debounce=50ms", "--no-meta-refresh", "--reload-gate", "/tmp/gate"},
			wantName: "work",
			wantOpts: ServerOptions{IdleSettle: 500 * time.Millisecond, CheckpointDebounce: 50 * time.Millisecond, NoMetaRefresh: true, ReloadGate: "/tmp/gate"},
		},
		{name: "flags without a name", args: []string{"-no-meta-refresh"}, wantName: "main", wantOpts: ServerOptions{NoMetaRefresh: true}},
		{name: "unknown flag", args: []string{"work", "--bogus"}, wantErr: "flag provided but not defined: -bogus"},
		{name: "bad duration", args: []string{"work", "--idle-settle", "soon"}, wantErr: `invalid value "soon" for flag -idle-settle: parse error`},
		{name: "negative idle settle", args: []string{"work", "--idle-settle", "-1s"}, wantErr: "--idle-settle must not be negative, got -1s"},
		{name: "negative debounce", args: []string{"work", "--checkpoint-debounce", "-1s"}, wantErr: "--checkpoint-debounce must not be negative, got -1s"},
		{name: "extra argument", args: []string{"work", "other"}, wantErr: `unexpected argument "other"`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			name, opts, err := parseServerArgs("main", tt.args)
			if tt.wantErr != "" {
				if err == nil || err.Error() != tt.wantErr {
					t.Fatalf("parseServerArgs(%q) error = %v, want %q", tt.args, err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("parseServerArgs(%q) error = %v", tt.args, err)
			}
			if name != tt.wantName || opts != tt.wantOpts {
				t.Fatalf("parseServerArgs(%q) = %q, %+v, want %q, %+v", tt.args, name, opts, tt.wantName, tt.wantOpts)
			}
		})
	}
}

func TestWaitReloadGate(t *testing.T) {
	t.Parallel()

	t.Run("no gate returns at once", func(t *testing.T) {
		t.Parallel()
		waitReloadGate("")
	})

	t.Run("gate nobody listens on returns at once", func(t *testing.T) {
		t.Parallel()
		waitReloadGate(filepath.Join(testenv.ShortTempDir(t), "absent"))
	})

	t.Run("holds until the listener closes the connection", func(t *testing.T) {
		t.Parallel()

		ln, err := net.Listen("unix", filepath.Join(testenv.ShortTempDir(t), "gate"))
		if err != nil {
			t.Fatalf("Listen: %v", err)
		}
		defer ln.Close()

		done := make(chan struct{})
		go func() {
			waitReloadGate(ln.Addr().String())
			close(done)
		}()

		conn, err := ln.Accept()
		if err != nil {
			t.Fatalf("Accept: %v", err)
		}
		select {
		case <-done:
			t.Fatal("gate opened before the connection closed")
		default:
		}
		conn.Close()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatal("gate still held after the connection closed")
		}
	})
}
