package cli

import (
	"flag"
	"fmt"
	"io"
	"net"
	"time"
)

// ServerOptions are hidden `_server` flags for tests: they shorten server
// timings and let a test hold a reloading server at a known point. They
// follow the session name, as in
//
//	amux _server <session> --idle-settle 500ms --no-meta-refresh
//
// so tools that look for "_server <session>" in ps output still match. Hot
// reload and watchdog recovery re-exec the server with its own argv, so the
// flags carry through a restart with no extra plumbing. A server started by
// the CLI gets none of them, and their zero values keep the defaults.
type ServerOptions struct {
	// IdleSettle overrides the vt-idle settle window; zero keeps
	// config.VTIdleSettle.
	IdleSettle time.Duration
	// CheckpointDebounce overrides the crash checkpoint debounce; zero
	// keeps the coordinator's default.
	CheckpointDebounce time.Duration
	// NoMetaRefresh turns off the background cwd, git and agent refresh.
	NoMetaRefresh bool
	// ReloadGate names a Unix socket that a reload-restored server dials
	// and reads to EOF before it restores its checkpoint. Tests accept the
	// connection to learn that the exec'd server is running, then close it
	// to let the restore go on.
	ReloadGate string
}

// parseServerArgs splits `_server` arguments into the session name, which
// defaults to fallback when the first argument is a flag or absent, and the
// options that follow it.
func parseServerArgs(fallback string, args []string) (string, ServerOptions, error) {
	name := fallback
	if len(args) > 0 && !isFlagArg(args[0]) {
		name, args = args[0], args[1:]
	}
	opts, err := parseServerOptions(args)
	return name, opts, err
}

func isFlagArg(arg string) bool {
	return len(arg) > 1 && arg[0] == '-'
}

func parseServerOptions(args []string) (ServerOptions, error) {
	var opts ServerOptions
	fs := flag.NewFlagSet("_server", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.DurationVar(&opts.IdleSettle, "idle-settle", 0, "vt-idle settle window")
	fs.DurationVar(&opts.CheckpointDebounce, "checkpoint-debounce", 0, "crash checkpoint debounce")
	fs.BoolVar(&opts.NoMetaRefresh, "no-meta-refresh", false, "turn off the background cwd/git refresh")
	fs.StringVar(&opts.ReloadGate, "reload-gate", "", "Unix socket a reload-restored server reads to EOF first")
	if err := fs.Parse(args); err != nil {
		return ServerOptions{}, err
	}
	if fs.NArg() > 0 {
		return ServerOptions{}, fmt.Errorf("unexpected argument %q", fs.Arg(0))
	}
	if opts.IdleSettle < 0 {
		return ServerOptions{}, fmt.Errorf("--idle-settle must not be negative, got %v", opts.IdleSettle)
	}
	if opts.CheckpointDebounce < 0 {
		return ServerOptions{}, fmt.Errorf("--checkpoint-debounce must not be negative, got %v", opts.CheckpointDebounce)
	}
	return opts, nil
}

// waitReloadGate dials the Unix socket at path and blocks until the other
// end closes the connection. An empty path or a gate nobody listens on
// returns at once.
//
// The gate was a FIFO, but on macOS a FIFO reader now and then misses the
// close of a writer that opens and closes quickly, and then reads forever.
// A socket's close always ends the read.
func waitReloadGate(path string) {
	if path == "" {
		return
	}
	conn, err := net.Dial("unix", path)
	if err != nil {
		return
	}
	defer conn.Close()
	_, _ = io.Copy(io.Discard, conn)
}
