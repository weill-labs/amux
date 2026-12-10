// Package pprofsock serves net/http/pprof on a Unix socket, for the amux
// server's and client's debug endpoints.
package pprofsock

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	httppprof "net/http/pprof"
	"os"
	"strings"
	"time"

	"github.com/weill-labs/amux/internal/dialutil"
)

// Endpoint is a pprof HTTP server listening on a Unix socket.
type Endpoint struct {
	SockPath string
	listener net.Listener
	server   *http.Server
	done     chan struct{}
}

// NewMux returns a mux with the standard /debug/pprof/ routes. addRoutes, if
// set, registers extra routes on it.
func NewMux(addRoutes func(*http.ServeMux)) *http.ServeMux {
	mux := http.NewServeMux()
	if addRoutes != nil {
		addRoutes(mux)
	}
	mux.HandleFunc("/debug/pprof/", httppprof.Index)
	mux.HandleFunc("/debug/pprof/cmdline", httppprof.Cmdline)
	mux.HandleFunc("/debug/pprof/profile", httppprof.Profile)
	mux.HandleFunc("/debug/pprof/symbol", httppprof.Symbol)
	mux.HandleFunc("/debug/pprof/trace", httppprof.Trace)
	mux.Handle("/debug/pprof/allocs", httppprof.Handler("allocs"))
	mux.Handle("/debug/pprof/block", httppprof.Handler("block"))
	mux.Handle("/debug/pprof/goroutine", httppprof.Handler("goroutine"))
	mux.Handle("/debug/pprof/heap", httppprof.Handler("heap"))
	mux.Handle("/debug/pprof/mutex", httppprof.Handler("mutex"))
	mux.Handle("/debug/pprof/threadcreate", httppprof.Handler("threadcreate"))
	return mux
}

// Listen serves NewMux(addRoutes) on sockPath. It fails if a live endpoint
// already answers at sockPath and removes a stale socket file left there.
// The socket is readable and writable only by its owner. onStop, if set, is
// called from the serving goroutine with any error other than a normal close.
func Listen(sockPath string, addRoutes func(*http.ServeMux), onStop func(error)) (*Endpoint, error) {
	if _, err := os.Stat(sockPath); err == nil {
		conn, dialErr := dialutil.DialUnixStaleProbe(sockPath)
		if dialErr == nil {
			conn.Close()
			return nil, fmt.Errorf("pprof debug endpoint already running at %s", sockPath)
		}
		_ = os.Remove(sockPath)
	}

	listener, err := net.Listen("unix", sockPath)
	if err != nil {
		return nil, fmt.Errorf("listening on pprof socket: %w", err)
	}
	if err := os.Chmod(sockPath, 0600); err != nil {
		listener.Close()
		_ = os.Remove(sockPath)
		return nil, fmt.Errorf("chmod pprof socket: %w", err)
	}

	endpoint := &Endpoint{
		SockPath: sockPath,
		listener: listener,
		server:   &http.Server{Handler: NewMux(addRoutes)},
		done:     make(chan struct{}),
	}
	go func() {
		defer close(endpoint.done)
		err := endpoint.server.Serve(listener)
		if isNormalServeExit(err) {
			return
		}
		if onStop != nil {
			onStop(err)
		}
	}()
	return endpoint, nil
}

func isNormalServeExit(err error) bool {
	return err == nil || errors.Is(err, http.ErrServerClosed) || strings.Contains(err.Error(), "use of closed network connection")
}

// Close stops the server, waits for it to exit, and removes the socket file.
// It is a no-op on a nil Endpoint.
func (e *Endpoint) Close() {
	if e == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	_ = e.server.Shutdown(ctx)
	_ = e.listener.Close()
	<-e.done
	_ = os.Remove(e.SockPath)
}
