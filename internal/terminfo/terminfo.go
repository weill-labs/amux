package terminfo

import (
	_ "embed"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
)

const Name = "amux"

//go:embed amux.terminfo
var source string

// installDeps holds the OS seams Install depends on so tests can inject
// failures without mutating shared state.
type installDeps struct {
	userHomeDir     func() (string, error)
	lookPath        func(file string) (string, error)
	tempDir         string // directory for the temp source file; "" means os.TempDir()
	flockFile       func(f *os.File, how int) error
	writeTempSource func(f *os.File, content string) error
	closeTempSource func(f *os.File) error
	compile         func(tic, installDir, sourcePath string) ([]byte, error)
}

func defaultInstallDeps() installDeps {
	return installDeps{
		userHomeDir: os.UserHomeDir,
		lookPath:    exec.LookPath,
		flockFile:   func(f *os.File, how int) error { return syscall.Flock(int(f.Fd()), how) },
		writeTempSource: func(f *os.File, content string) error {
			_, err := f.WriteString(content)
			return err
		},
		closeTempSource: func(f *os.File) error { return f.Close() },
		compile: func(tic, installDir, sourcePath string) ([]byte, error) {
			return exec.Command(tic, "-x", "-o", installDir, sourcePath).CombinedOutput()
		},
	}
}

// Install compiles the embedded amux terminfo entry into ~/.terminfo.
// It is safe to run repeatedly.
func Install() error {
	return install(defaultInstallDeps())
}

func install(deps installDeps) (err error) {
	home, err := deps.userHomeDir()
	if err != nil {
		return fmt.Errorf("finding home directory for %s terminfo install: %w", Name, err)
	}
	if home == "" {
		return fmt.Errorf("finding home directory for %s terminfo install: HOME is empty", Name)
	}

	installDir := filepath.Join(home, ".terminfo")
	if err := os.MkdirAll(installDir, 0o755); err != nil {
		return fmt.Errorf("creating %s terminfo dir %s: %w", Name, installDir, err)
	}
	lockFile, err := os.OpenFile(filepath.Join(installDir, ".amux.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return fmt.Errorf("opening %s terminfo lock: %w", Name, err)
	}
	defer lockFile.Close()
	if err := deps.flockFile(lockFile, syscall.LOCK_EX); err != nil {
		return fmt.Errorf("locking %s terminfo install: %w", Name, err)
	}
	defer func() {
		unlockErr := deps.flockFile(lockFile, syscall.LOCK_UN)
		if err == nil && unlockErr != nil {
			err = fmt.Errorf("unlocking %s terminfo install: %w", Name, unlockErr)
		}
	}()

	tic, err := deps.lookPath("tic")
	if err != nil {
		return fmt.Errorf("installing %s terminfo requires `tic` in PATH", Name)
	}

	tmp, err := os.CreateTemp(deps.tempDir, "amux-terminfo-*.src")
	if err != nil {
		return fmt.Errorf("creating temp terminfo source: %w", err)
	}
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath)

	if err := deps.writeTempSource(tmp, source); err != nil {
		closeErr := deps.closeTempSource(tmp)
		if closeErr != nil {
			return fmt.Errorf("writing temp terminfo source: %w", errors.Join(err, fmt.Errorf("closing temp terminfo source: %w", closeErr)))
		}
		return fmt.Errorf("writing temp terminfo source: %w", err)
	}
	if err := deps.closeTempSource(tmp); err != nil {
		return fmt.Errorf("closing temp terminfo source: %w", err)
	}

	out, err := deps.compile(tic, installDir, tmpPath)
	if err != nil {
		msg := strings.TrimSpace(string(out))
		if msg == "" {
			return fmt.Errorf("compiling %s terminfo: %w", Name, err)
		}
		return fmt.Errorf("compiling %s terminfo: %w: %s", Name, err, msg)
	}

	return nil
}
