package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"runtime/debug"
	"strings"

	"github.com/weill-labs/amux/internal/checkpoint"
	"github.com/weill-labs/amux/internal/client"
	"github.com/weill-labs/amux/internal/server"
	"github.com/weill-labs/amux/internal/terminfo"
	"golang.org/x/term"
)

type versionInfo struct {
	Version           string `json:"version,omitempty"`
	Build             string `json:"build"`
	CheckpointVersion int    `json:"checkpoint_version"`
}

func (v versionInfo) String() string {
	return fmt.Sprintf("%s (checkpoint v%d)", v.Build, v.CheckpointVersion)
}

func currentVersionInfo(buildCommit string) versionInfo {
	return versionInfo{
		Build:             buildHash(buildCommit),
		CheckpointVersion: checkpoint.ServerCheckpointVersion,
	}
}

func buildHash(buildCommit string) string {
	if buildCommit != "" {
		return buildCommit
	}
	if info, ok := debug.ReadBuildInfo(); ok {
		for _, s := range info.Settings {
			if s.Key == "vcs.revision" && len(s.Value) >= 7 {
				return s.Value[:7]
			}
		}
	}
	return "dev"
}

func buildVersion(buildCommit string) string {
	return currentVersionInfo(buildCommit).String()
}

// releaseVersion normalizes the version stamped by the release build or
// install.sh ("v0.6.0", "0.6.0", "v0.5.0-12-gabc1234") to drop the leading v.
func releaseVersion(version string) string {
	return strings.TrimPrefix(strings.TrimSpace(version), "v")
}

// versionLine is the `amux version` text: the release version when one was
// stamped, then the build hash and checkpoint version that hot reload and
// install.sh key on.
func versionLine(version, buildCommit string) string {
	if v := releaseVersion(version); v != "" {
		return fmt.Sprintf("amux %s build: %s", v, buildVersion(buildCommit))
	}
	return "amux build: " + buildVersion(buildCommit)
}

func writeVersionOutput(version, buildCommit string, w io.Writer, args []string) error {
	switch len(args) {
	case 0:
		_, err := fmt.Fprintln(w, versionLine(version, buildCommit))
		return err
	case 1:
		switch args[0] {
		case "--hash":
			_, err := fmt.Fprintln(w, buildHash(buildCommit))
			return err
		case "--json":
			info := currentVersionInfo(buildCommit)
			info.Version = releaseVersion(version)
			return json.NewEncoder(w).Encode(info)
		}
	}
	return fmt.Errorf("usage: amux version [--hash|--json]")
}

func defaultRuntime(version, buildCommit string) Runtime {
	return Runtime{
		Stdout: os.Stdout,
		Stderr: os.Stderr,
		Stdin:  os.Stdin,
		AttachSession: func(sessionName string) error {
			return client.RunSession(sessionName, buildVersion(buildCommit), term.GetSize)
		},
		WriteVersionOutput: func(w io.Writer, args []string) error {
			return writeVersionOutput(version, buildCommit, w, args)
		},
		InstallTerminfo: terminfo.Install,
		RunDebugCommand: runDebugCommand,
		RunServer: func(sessionName string, opts ServerOptions) {
			RunServer(sessionName, buildVersion(buildCommit), opts)
		},
		RunServerCommand: RunServerCommand,
		ServerRunning:    server.SessionRunning,
		WaitServerStopped: func(sessionName string) error {
			return server.WaitSessionStopped(sessionName, stopServerTimeout)
		},
		RunEventsCommand: RunEventsCommand,
		CheckNesting:     CheckNesting,
		PrintUsage:       PrintUsage,
	}
}

// Run runs the amux CLI. version is the release version stamped at build
// time (empty for untagged builds); buildCommit is the short commit hash.
func Run(version, buildCommit string, args []string) int {
	return RunWithRuntime(args, defaultRuntime(version, buildCommit))
}
