package test

import (
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/weill-labs/amux/internal/testenv"
)

func envWithHome(home string) []string {
	env := testenv.UpsertEnv(append([]string{}, os.Environ()...), "HOME", home)
	env = upsertEnv(env, "GOFLAGS", appendGoFlag(testenv.EnvValue(env, "GOFLAGS"), "-modcacherw"))
	return env
}

// installTools configures the fake tools that install.sh runs in these tests.
type installTools struct {
	uid         string // what `id -u` prints; install.sh probes /tmp/amux-<uid>
	terminfoBin string // runs `<terminfoBin> install-terminfo`; empty skips it
	branch      string // what `git rev-parse --abbrev-ref HEAD` prints; empty runs real git
}

// installTestEnv returns the environment for running install.sh with HOME
// set to home and the fake tools first on PATH.
func installTestEnv(t *testing.T, home string, tools installTools) []string {
	t.Helper()

	env := prependPath(envWithHome(home), installToolDir(t))
	env = upsertEnv(env, "FAKE_ID_U", tools.uid)
	env = upsertEnv(env, "FAKE_INSTALL_TERMINFO_BIN", tools.terminfoBin)
	env = upsertEnv(env, "FAKE_GIT_BRANCH", tools.branch)
	return env
}

func prependPath(env []string, dir string) []string {
	return upsertEnv(env, "PATH", dir+string(os.PathListSeparator)+testenv.EnvValue(env, "PATH"))
}

var installToolsOnce struct {
	once sync.Once
	dir  string
	err  error
}

// installToolDir returns the run's directory of fake install.sh tools,
// writing it on first use. The tools are written once and launched once
// here, so tests skip macOS's first-launch scan of each new executable
// (0.3-5s each, depending on load). Per-test behavior comes from the
// FAKE_* variables set by installTestEnv.
func installToolDir(tb testing.TB) string {
	tb.Helper()
	installToolsOnce.once.Do(func() {
		installToolsOnce.dir, installToolsOnce.err = writeInstallTools(filepath.Join(filepath.Dir(amuxBin), "install-tools"))
	})
	if installToolsOnce.err != nil {
		tb.Fatalf("writing fake install tools: %v", installToolsOnce.err)
	}
	return installToolsOnce.dir
}

// fakeOldAmux returns a fake installed amux, already launched once, that
// reports checkpoint v1 and a live session in `status`.
func fakeOldAmux(tb testing.TB) string {
	tb.Helper()
	return filepath.Join(installToolDir(tb), "amux-old")
}

func writeInstallTools(dir string) (string, error) {
	realTools := map[string]string{}
	for _, name := range []string{"go", "id", "git"} {
		path, err := exec.LookPath(name)
		if err != nil {
			return "", fmt.Errorf("look up %s: %w", name, err)
		}
		realTools[name] = path
	}
	newAmux := filepath.Join(dir, "amux-new")
	tools := map[string]string{
		// The "built" binary is a symlink to amux-new, so it is never a new
		// executable. Not a hard link: install.sh moves it to dest, which the
		// test deletes, and deleting a name of a shared executable lets
		// macOS SIGKILL other launches of it (see privateBinDir).
		// FAKE_GO_BUILD_LINK instead hard-links an already-launched real
		// build, for a dest that lives until the end of the run.
		"go": fmt.Sprintf(`#!/usr/bin/env bash
set -euo pipefail
if [[ "${1:-}" != "build" ]]; then
	exec %q "$@"
fi
if [[ -n "${FAKE_GO_BUILD_ARGS_FILE:-}" ]]; then
	printf '%%s\n' "$@" >"$FAKE_GO_BUILD_ARGS_FILE"
fi
out=""
while [[ $# -gt 0 ]]; do
	case "$1" in
		-o) out="$2"; shift 2 ;;
		*) shift ;;
	esac
done
if [[ -z "$out" ]]; then
	echo "fake go build: missing -o" >&2
	exit 1
fi
if [[ -n "${FAKE_GO_BUILD_LINK:-}" ]]; then
	ln -f "$FAKE_GO_BUILD_LINK" "$out"
	exit 0
fi
ln -sf %q "$out"
`, realTools["go"], newAmux),
		"codesign": "#!/usr/bin/env bash\nexit 0\n",
		"xattr":    "#!/usr/bin/env bash\nexit 0\n",
		"id": fmt.Sprintf(`#!/usr/bin/env bash
set -euo pipefail
if [[ "${1:-}" == "-u" && -n "${FAKE_ID_U:-}" ]]; then
	printf '%%s\n' "$FAKE_ID_U"
	exit 0
fi
exec %q "$@"
`, realTools["id"]),
		"git": fmt.Sprintf(`#!/usr/bin/env bash
set -euo pipefail
if [[ -n "${FAKE_GIT_BRANCH:-}" && "${1:-}" == "rev-parse" && "${2:-}" == "--abbrev-ref" && "${3:-}" == "HEAD" ]]; then
	printf '%%s\n' "$FAKE_GIT_BRANCH"
	exit 0
fi
exec %q "$@"
`, realTools["git"]),
		"amux-new": `#!/usr/bin/env bash
set -euo pipefail
if [[ "${1:-}" == "version" && "${2:-}" == "--json" ]]; then
	printf '{"build":"newbuild","checkpoint_version":2}\n'
	exit 0
fi
if [[ "${1:-}" == "install-terminfo" ]]; then
	if [[ -n "${FAKE_INSTALL_TERMINFO_BIN:-}" ]]; then
		exec "$FAKE_INSTALL_TERMINFO_BIN" install-terminfo
	fi
	exit 0
fi
printf 'unexpected args: %s\n' "$*" >&2
exit 1
`,
		"amux-old": `#!/usr/bin/env bash
set -euo pipefail
if [[ "${1:-}" == "version" && "${2:-}" == "--json" ]]; then
	printf '{"build":"oldbuild","checkpoint_version":1}\n'
	exit 0
fi
if [[ "${1:-}" == "-s" ]]; then
	shift 2
fi
if [[ "${1:-}" == "status" ]]; then
	printf 'windows: 1, panes: 1 total, build: oldbuild (checkpoint v1)\n'
	exit 0
fi
printf 'unexpected args: %s\n' "$*" >&2
exit 1
`,
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	for name, body := range tools {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o755); err != nil {
			return "", err
		}
	}
	// Pay each tool's first-launch scan here, once. Exit status does not
	// matter: the launch itself is the point.
	for name := range tools {
		_ = exec.Command(filepath.Join(dir, name), "version", "--json").Run()
	}
	// realBuildToolDir: only the fake id, so go, codesign and xattr are real.
	// A symlink, not a copy, so it is the id launched above.
	if err := os.MkdirAll(filepath.Join(dir, "real-build"), 0o755); err != nil {
		return "", err
	}
	if err := os.Symlink(filepath.Join(dir, "id"), filepath.Join(dir, "real-build", "id")); err != nil {
		return "", err
	}
	return dir, nil
}

// TestBuildInstallRealBuild is the one install.sh test that runs the real
// go build, xattr and codesign, then launches the result: every other
// install test fakes them for speed. Only `id -u` is faked, so the
// live-session probe sees an empty socket dir instead of the user's
// sessions, and HOME is temporary, so install-terminfo stays out of the
// real one.
func TestBuildInstallRealBuild(t *testing.T) {
	t.Parallel()

	root := repoRoot(t)
	head, err := exec.Command("git", "-C", root, "rev-parse", "HEAD").Output()
	if err != nil {
		t.Fatalf("git rev-parse HEAD: %v", err)
	}
	commit := strings.TrimSpace(string(head))[:7]

	// The temporary HOME would otherwise give go an empty build and module
	// cache, and a cold build (~4s more under load).
	caches, err := exec.Command("go", "env", "GOCACHE", "GOMODCACHE").Output()
	if err != nil {
		t.Fatalf("go env: %v", err)
	}
	cacheDirs := strings.Fields(string(caches))
	if len(cacheDirs) != 2 {
		t.Fatalf("go env GOCACHE GOMODCACHE = %q, want two paths", caches)
	}

	dest := filepath.Join(t.TempDir(), "amux")
	cmd := exec.Command("bash", repoPath(t, "scripts/install.sh"), dest)
	cmd.Dir = root
	cmd.Env = prependPath(envWithHome(t.TempDir()), filepath.Join(installToolDir(t), "real-build"))
	cmd.Env = upsertEnv(cmd.Env, "GOCACHE", cacheDirs[0])
	cmd.Env = upsertEnv(cmd.Env, "GOMODCACHE", cacheDirs[1])
	cmd.Env = upsertEnv(cmd.Env, "FAKE_ID_U", "999999999")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("install.sh with a real build failed: %v\n%s", err, out)
	}

	out, err := exec.Command(dest, "version").CombinedOutput()
	if err != nil {
		t.Fatalf("installed amux version: %v\n%s", err, out)
	}
	if want := "build: " + commit; !strings.Contains(string(out), want) {
		t.Fatalf("installed amux version = %q, want it to contain %q", out, want)
	}
	if describe, err := exec.Command("git", "-C", root, "describe", "--tags", "--match", "v[0-9]*").Output(); err == nil {
		want := "amux " + strings.TrimPrefix(strings.TrimSpace(string(describe)), "v") + " build:"
		if !strings.HasPrefix(string(out), want) {
			t.Fatalf("installed amux version = %q, want it to start with %q", out, want)
		}
	}
}

func TestBuildInstallInstallsTerminfo(t *testing.T) {
	t.Parallel()

	home := t.TempDir()
	dest := filepath.Join(t.TempDir(), "amux")
	cmd := exec.Command("bash", repoPath(t, "scripts/install.sh"), dest)
	cmd.Dir = repoRoot(t)
	cmd.Env = installTestEnv(t, home, installTools{uid: fmt.Sprintf("%d", os.Getuid()), terminfoBin: amuxBin, branch: "main"})
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("build install failed: %v\n%s", err, out)
	}

	verify := exec.Command("infocmp", "-A", filepath.Join(home, ".terminfo"), "amux")
	verify.Env = envWithHome(home)
	termOut, err := verify.CombinedOutput()
	if err != nil {
		t.Fatalf("infocmp amux failed: %v\n%s", err, termOut)
	}
	if !strings.Contains(string(termOut), "amux") {
		t.Fatalf("infocmp output missing amux entry:\n%s", termOut)
	}
}

func TestBuildInstallRewritesInvalidMetadata(t *testing.T) {
	t.Parallel()

	rootDir := repoRoot(t)
	dest := filepath.Join(t.TempDir(), "amux")
	metaPath := dest + ".install-meta"
	if err := os.WriteFile(metaPath, []byte("not-valid-metadata\n"), 0644); err != nil {
		t.Fatalf("write meta: %v", err)
	}

	cmd := exec.Command("bash", repoPath(t, "scripts/install.sh"), dest)
	cmd.Dir = rootDir
	cmd.Env = installTestEnv(t, t.TempDir(), installTools{uid: fmt.Sprintf("%d", os.Getuid()), terminfoBin: amuxBin, branch: "main"})
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("install with invalid metadata failed: %v\n%s", err, out)
	}

	meta, err := os.ReadFile(metaPath)
	if err != nil {
		t.Fatalf("read meta: %v", err)
	}
	if !strings.Contains(string(meta), "source_repo="+rootDir) {
		t.Fatalf("expected metadata rewrite, got:\n%s", meta)
	}
}

func TestBuildInstallBlocksIncompatibleCheckpointHotReloadWithoutConfirmation(t *testing.T) {
	t.Parallel()

	home := t.TempDir()
	dest := filepath.Join(t.TempDir(), "amux")
	fakeUID := "424242"
	// The installed binary is serving live sessions, so it has run before:
	// link the shared fake that was launched once already. A newly written
	// executable pays macOS's first-launch scan (1-5s under load), which
	// would land inside install.sh's 2s live-session probe, hide the
	// session, and skip the confirmation prompt this test expects.
	if err := os.Symlink(fakeOldAmux(t), dest); err != nil {
		t.Fatalf("link fake installed amux: %v", err)
	}

	socketDir := filepath.Join("/tmp", "amux-"+fakeUID)
	if err := os.MkdirAll(socketDir, 0700); err != nil {
		t.Fatalf("mkdir socket dir: %v", err)
	}
	session := fmt.Sprintf("install-guard-%d", time.Now().UnixNano())
	socketPath := filepath.Join(socketDir, session)
	ln, err := net.Listen("unix", socketPath)
	if err != nil {
		t.Fatalf("listen unix socket: %v", err)
	}
	defer func() {
		_ = ln.Close()
		_ = os.Remove(socketPath)
	}()

	cmd := exec.Command("bash", repoPath(t, "scripts/install.sh"), dest)
	cmd.Dir = repoRoot(t)
	cmd.Env = installTestEnv(t, home, installTools{uid: fakeUID, branch: "main"})
	out, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatalf("install should fail without confirmation for incompatible live checkpoint\n%s", out)
	}
	output := string(out)
	if !strings.Contains(output, "checkpoint version") || !strings.Contains(output, "Proceed with install?") {
		t.Fatalf("install output = %q, want incompatible checkpoint warning with prompt", output)
	}

	destData, readErr := os.ReadFile(dest)
	if readErr != nil {
		t.Fatalf("read dest after failed install: %v", readErr)
	}
	if !strings.Contains(string(destData), "checkpoint_version\":1") {
		t.Fatalf("dest should remain the original fake binary after refusal, got:\n%s", destData)
	}
}

func appendGoFlag(current, flag string) string {
	if current == "" {
		return flag
	}
	for _, existing := range strings.Fields(current) {
		if existing == flag {
			return current
		}
	}
	return current + " " + flag
}

// install.sh must stamp the commit it builds from. Go's VCS stamping only
// treats a .git directory as a repo root, so in a git worktree nested inside
// the main checkout (like .claude/worktrees/<name>) it stamps the enclosing
// checkout's HEAD, and `amux version` reported a stale commit.
func TestBuildInstallStampsWorktreeCommit(t *testing.T) {
	t.Parallel()

	home := t.TempDir()
	repo := filepath.Join(t.TempDir(), "repo")
	worktree := filepath.Join(repo, ".claude", "worktrees", "wt")
	git := func(dir string, args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@example.com", "-c", "commit.gpgsign=false"}, args...)...)
		cmd.Dir = dir
		cmd.Env = append(envWithHome(home), "GIT_CONFIG_NOSYSTEM=1")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
		}
		return strings.TrimSpace(string(out))
	}
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	git(repo, "init", "-q", "-b", "main")
	git(repo, "commit", "-q", "--allow-empty", "-m", "main checkout commit")
	git(repo, "worktree", "add", "-q", "-b", "wt", worktree)
	git(worktree, "commit", "-q", "--allow-empty", "-m", "worktree commit")
	git(worktree, "tag", "v9.9.9")
	worktreeCommit := git(worktree, "rev-parse", "--short=7", "HEAD")
	mainCommit := git(repo, "rev-parse", "--short=7", "HEAD")
	if worktreeCommit == mainCommit {
		t.Fatalf("worktree and main checkout share commit %s; test setup is wrong", mainCommit)
	}

	argsFile := filepath.Join(t.TempDir(), "go-build-args")
	dest := filepath.Join(t.TempDir(), "amux")
	cmd := exec.Command("bash", repoPath(t, "scripts/install.sh"), dest)
	cmd.Dir = worktree
	cmd.Env = append(installTestEnv(t, home, installTools{uid: "999999999"}), "FAKE_GO_BUILD_ARGS_FILE="+argsFile)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build install failed: %v\n%s", err, out)
	}

	args, err := os.ReadFile(argsFile)
	if err != nil {
		t.Fatalf("read go build args: %v", err)
	}
	for _, want := range []string{"-X main.BuildCommit=" + worktreeCommit, "-X main.Version=v9.9.9"} {
		if !strings.Contains(string(args), want) {
			t.Fatalf("go build args = %q, want them to contain %q", args, want)
		}
	}
}

func TestBuildInstallPrintsNextStepsOnlyOnFirstInstall(t *testing.T) {
	t.Parallel()

	home := t.TempDir()
	dest := filepath.Join(t.TempDir(), "amux")
	install := func() string {
		cmd := exec.Command("bash", repoPath(t, "scripts/install.sh"), dest)
		cmd.Dir = repoRoot(t)
		cmd.Env = installTestEnv(t, home, installTools{uid: "999999999"})
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("build install failed: %v\n%s", err, out)
		}
		return string(out)
	}

	first := install()
	for _, want := range []string{"amux installed to " + dest, "Next steps:", filepath.Dir(dest) + " is not on your PATH"} {
		if !strings.Contains(first, want) {
			t.Fatalf("first install output missing %q:\n%s", want, first)
		}
	}
	if again := install(); strings.Contains(again, "Next steps:") {
		t.Fatalf("reinstall should not repeat the next steps:\n%s", again)
	}
}
