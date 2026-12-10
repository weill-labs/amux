package client

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"time"

	"github.com/weill-labs/amux/internal/dialutil"
	"github.com/weill-labs/amux/internal/pprofsock"
	"github.com/weill-labs/amux/internal/proto"
)

type pprofEndpoint struct {
	*pprofsock.Endpoint
	session   string
	aliasPath string
}

func PprofSocketPath(session string) string {
	return filepath.Join(proto.SocketDir(), session+".client.pprof")
}

func PprofProcessSocketPath(session string, pid int) string {
	return filepath.Join(proto.SocketDir(), fmt.Sprintf("%s.client.%d.pprof", session, pid))
}

func clientPprofSocketGlob(session string) string {
	return filepath.Join(proto.SocketDir(), session+".client.*.pprof")
}

func newPprofEndpoint(session string, pid int) (*pprofEndpoint, error) {
	if session == "" {
		return nil, fmt.Errorf("pprof debug endpoint requires an active session")
	}
	if pid <= 0 {
		return nil, fmt.Errorf("pprof debug endpoint requires a valid pid")
	}
	if err := os.MkdirAll(proto.SocketDir(), 0700); err != nil {
		return nil, fmt.Errorf("creating pprof socket dir: %w", err)
	}

	sockPath := PprofProcessSocketPath(session, pid)
	served, err := pprofsock.Listen(sockPath, nil, nil)
	if err != nil {
		return nil, err
	}
	pruneDeadClientPprofSockets(session, sockPath)

	endpoint := &pprofEndpoint{
		Endpoint:  served,
		session:   session,
		aliasPath: PprofSocketPath(session),
	}
	if err := publishPprofAlias(endpoint.aliasPath, sockPath); err != nil {
		served.Close()
		return nil, fmt.Errorf("publishing pprof socket alias: %w", err)
	}

	return endpoint, nil
}

func publishPprofAlias(aliasPath, sockPath string) error {
	tmpPath := fmt.Sprintf("%s.%d.tmp", aliasPath, os.Getpid())
	_ = os.Remove(tmpPath)
	if err := os.Symlink(sockPath, tmpPath); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, aliasPath); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return nil
}

func pruneDeadClientPprofSockets(session, skipPath string) {
	matches, err := filepath.Glob(clientPprofSocketGlob(session))
	if err != nil {
		return
	}
	for _, path := range matches {
		if path == skipPath {
			continue
		}
		conn, err := dialutil.DialUnixStaleProbe(path)
		if err != nil {
			_ = os.Remove(path)
			continue
		}
		conn.Close()
	}
}

func aliasPointsToSocket(aliasPath, sockPath string) bool {
	target, err := os.Readlink(aliasPath)
	return err == nil && target == sockPath
}

func promoteFallbackPprofAlias(session, aliasPath, skipPath string) {
	matches, err := filepath.Glob(clientPprofSocketGlob(session))
	if err != nil {
		_ = os.Remove(aliasPath)
		return
	}

	type candidate struct {
		path    string
		modTime time.Time
	}
	candidates := make([]candidate, 0, len(matches))
	for _, path := range matches {
		if path == skipPath {
			continue
		}
		info, statErr := os.Stat(path)
		if statErr != nil {
			_ = os.Remove(path)
			continue
		}
		candidates = append(candidates, candidate{path: path, modTime: info.ModTime()})
	}
	sort.Slice(candidates, func(i, j int) bool {
		return candidates[i].modTime.After(candidates[j].modTime)
	})

	for _, candidate := range candidates {
		conn, err := dialutil.DialUnixStaleProbe(candidate.path)
		if err != nil {
			_ = os.Remove(candidate.path)
			continue
		}
		conn.Close()
		if err := publishPprofAlias(aliasPath, candidate.path); err == nil {
			return
		}
	}
	_ = os.Remove(aliasPath)
}

func (p *pprofEndpoint) close() {
	if p == nil {
		return
	}
	p.Endpoint.Close()
	if aliasPointsToSocket(p.aliasPath, p.SockPath) {
		_ = os.Remove(p.aliasPath)
		promoteFallbackPprofAlias(p.session, p.aliasPath, p.SockPath)
	}
}
