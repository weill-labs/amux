package client

import (
	"strings"

	uv "github.com/charmbracelet/ultraviolet"
)

const fileScheme = "file://"

// localLinkHosts returns the host names to drop from file:// links before
// drawing them, or nil to draw links as the program printed them.
//
// VS Code reads file://host/path as the path //host/path, which does not
// exist, so it cannot open the link in an editor even when host is this
// machine. Other terminals handle the host themselves, and some need it to
// tell remote files from local ones, so their links are left alone.
func localLinkHosts(flavor int, hostname func() (string, error)) []string {
	if flavor != terminalVSCode {
		return nil
	}
	hosts := []string{"localhost"}
	if name, err := hostname(); err == nil && name != "" {
		hosts = append(hosts, name)
	}
	return hosts
}

// dropLocalLinkHost turns file://host/path into file:///path when host is one
// of localHosts. Every other link is returned unchanged.
func dropLocalLinkHost(link uv.Link, localHosts []string) uv.Link {
	if len(localHosts) == 0 || len(link.URL) < len(fileScheme) || !strings.EqualFold(link.URL[:len(fileScheme)], fileScheme) {
		return link
	}
	host, _, hasPath := strings.Cut(link.URL[len(fileScheme):], "/")
	if host == "" || !hasPath {
		return link
	}
	for _, local := range localHosts {
		if sameHost(host, local) {
			link.URL = fileScheme + link.URL[len(fileScheme)+len(host):]
			return link
		}
	}
	return link
}

// sameHost compares two host names, ignoring case and the ".local" that macOS
// adds to a machine's own name in some places and not in others.
func sameHost(a, b string) bool {
	return strings.EqualFold(trimDotLocal(a), trimDotLocal(b))
}

func trimDotLocal(host string) string {
	const suffix = ".local"
	if n := len(host) - len(suffix); n > 0 && strings.EqualFold(host[n:], suffix) {
		return host[:n]
	}
	return host
}
