package main

import (
	"os"

	clicmd "github.com/weill-labs/amux/internal/cli"
)

// Version is the release version, set by release builds and install.sh via
// -ldflags "-X main.Version=0.6.0". Empty for plain go builds.
var Version string

// BuildCommit can be set via -ldflags "-X main.BuildCommit=abc1234".
// Falls back to VCS info from runtime/debug at startup.
var BuildCommit string

func run() int {
	return clicmd.Run(Version, BuildCommit, os.Args[1:])
}

func main() {
	os.Exit(run())
}
