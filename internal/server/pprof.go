package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"time"

	charmlog "github.com/charmbracelet/log"
	"github.com/weill-labs/amux/internal/pprofsock"
)

type DiagInfo struct {
	PID        int    `json:"pid"`
	Uptime     string `json:"uptime"`
	Binary     string `json:"binary"`
	Build      string `json:"build"`
	GoVersion  string `json:"go_version"`
	Goroutines int    `json:"goroutines"`
}

func PprofSocketPath(session string) string {
	return filepath.Join(SocketDir(), session+".pprof")
}

// addDiagInfoRoute returns a route adder that serves infoProvider's result
// as JSON at /debug/amux/info, or nil when infoProvider is nil.
func addDiagInfoRoute(infoProvider func() DiagInfo) func(*http.ServeMux) {
	if infoProvider == nil {
		return nil
	}
	return func(mux *http.ServeMux) {
		mux.HandleFunc("/debug/amux/info", func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			if err := json.NewEncoder(w).Encode(infoProvider()); err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
			}
		})
	}
}

func newPprofEndpoint(sockPath string, logger *charmlog.Logger, infoProvider func() DiagInfo) (*pprofsock.Endpoint, error) {
	return pprofsock.Listen(sockPath, addDiagInfoRoute(infoProvider), func(err error) {
		logger.Warn("pprof debug endpoint stopped",
			"event", "pprof_stop",
			"socket", sockPath,
			"error", err,
		)
	})
}

func (s *Server) DiagInfo() DiagInfo {
	sess := s.firstSession()
	startedAt := time.Now()
	if sess != nil && !sess.startedAt.IsZero() {
		startedAt = sess.startedAt
	}
	binary, _ := os.Executable()
	build := BuildVersion
	if build == "" {
		build = "dev"
	}
	return DiagInfo{
		PID:        os.Getpid(),
		Uptime:     time.Since(startedAt).Round(time.Millisecond).String(),
		Binary:     binary,
		Build:      build,
		GoVersion:  runtime.Version(),
		Goroutines: runtime.NumGoroutine(),
	}
}

func (s *Server) EnablePprof() error {
	if s == nil || s.pprof != nil {
		return nil
	}
	sess := s.firstSession()
	if sess == nil {
		return fmt.Errorf("pprof debug endpoint requires an active session")
	}

	endpoint, err := newPprofEndpoint(PprofSocketPath(sess.Name), s.logger, s.DiagInfo)
	if err != nil {
		return err
	}
	s.pprof = endpoint
	s.logger.Info("pprof debug endpoint enabled",
		"event", "pprof_start",
		"session", sess.Name,
		"socket", endpoint.SockPath,
	)
	return nil
}
