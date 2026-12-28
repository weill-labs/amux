# CLAUDE.md

## Design Philosophy

See [README.md -- How it works](README.md#how-it-works) for the project overview and system model.

**Client-server architecture.** The server is a background daemon that owns PTYs and layout state. Clients connect over a Unix socket, receive layout snapshots and raw pane output, and render locally. This enables hot-reload: rebuilding the binary auto-restarts the client with new rendering code while preserving running shells.

**Pane metadata is in-memory.** All pane state lives in `mux.PaneMeta` structs on the server. No external database or state files.

**Names over IDs.** Users reference panes by name (`pane-3`) or numeric ID (`3`). `Window.ResolvePane()` handles resolution. Prefix matches are also supported.

## Architecture

### Key Abstractions

**Client-server protocol** -- Clients send `MsgTypeInput`, `MsgTypeResize`, `MsgTypeCommand`. Server sends `MsgTypePaneOutput` (raw PTY bytes per pane), `MsgTypeLayout` (layout tree snapshot), and command results, clipboard, and control messages.

**`mux.Window`** -- Owns the layout tree (`LayoutCell`) and active pane. All layout operations (split, close, resize, focus) go through Window methods.

**`mux.LayoutCell`** -- Binary tree of splits. Leaves hold panes. Internal nodes hold a split direction and children. `Walk()` for traversal, `FindPane()` for lookup, `FixOffsets()` after structural changes.

**`Window.ResolvePane(ref)`** -- Accepts pane name (`pane-1`), numeric ID (`1`), or prefix match. All CLI commands route through this.

**`render.RenderFull()`** -- Composites pane content, borders with junction characters, per-pane status lines, and the global session bar into a single ANSI output string.

**Capture architecture** -- `amux capture` renders server-side by default (source of truth, works with no client attached). `capture --client` is the opt-in path that reads an attached client's last rendered grid to show what the user sees; `capture --client --format json` returns the client's JSON capture, which adds client-local UI state and copy mode.

### Patterns To Follow

**One package per concern.** Layout logic in `mux/`, rendering in `render/`, server protocol in `server/`. Packages depend on interfaces and shared types (`proto/`), not on each other's internals.

**Unit tests for layout/rendering logic.** See `layout_test.go`, `window_test.go`, `emulator_test.go`. Use `fakePaneID()` helper to create minimal panes for testing.

**Integration tests for end-to-end behavior.** The harness in `test/server_harness_test.go` drives amux directly over the Unix socket -- no tmux dependency. The suite (about 525 tests) takes about a minute at `-parallel 8` on the shared development machine, so it runs after the push in the main watcher, not in the pre-push hook (see Workflow).

**Inject dependencies, do not add package-level `var` for test seams.** When production code needs a swappable dependency (e.g., clipboard command, time function, exec resolver), pass it as a function parameter or struct field -- never as a mutable package-level `var`. Tests pass stubs directly; production call sites pass the real implementation. This keeps tests parallel and eliminates shared mutable state. See PR #388 for the canonical pattern.

The same lever covers branches that are unreachable through real I/O. When an error or empty-result branch can only be hit behind a live client connection, lift the decision into a pure function over a small interface and fake it in a unit test, rather than fighting to reach it through the integration path (which also keeps diff coverage honest).

**Use the persistent harness when server lifetime matters.** Prefer `newServerHarnessPersistent()` for integration tests that must keep the server alive independent of client detach timing or transient attachment windows. Use the default harness when exit-on-unattached behavior is part of the behavior under test.

**Guard against impossible states.** Focus fallback finds nearest pane when strict overlap matching fails.

**Commands fail loudly on no-ops.** A command must return an error, not a success `Output`, when it performs no observable action -- no pane created, dropped input, a target that does not exist. When a handler returns `commandpkg.Result{Output: ...}`, confirm the action actually happened first.

**Save/restore cursor state in copy mode motions.** Compound motions (word, paragraph, etc.) call `moveDown()`/`moveUp()` in scanning loops. These helpers mutate `cy`/`oy` on each call, so the caller must save both values before the loop and restore them when returning `ActionNone`. Otherwise the cursor drifts silently on failed motions.

**Colors live in `config/config.go`.** The Catppuccin Mocha palette (`CatppuccinMocha`), letter abbreviations (`CatppuccinLetters`), and named hex constants (`DimColorHex`, `TextColorHex`) are defined once in the config package. Reference these constants instead of hardcoding hex values like `"f5e0dc"` or `"6c7086"`.

## Development

### Build And Test

```bash
make setup                         # activate repo git hooks
make install                       # install amux (client hot-reloads automatically)
go test ./... -timeout 120s        # run all tests
make coverage                      # merged unit + integration coverage (use this, not go test -coverprofile)
```

### Testing Live

See [README.md -- CLI Reference](README.md#cli-reference) for the full command reference. Key commands for testing:

```bash
amux                              # start or reattach
amux capture --format json        # structured JSON for agents
amux capture --format json pane-1 # single pane JSON
```

### Confirm Before Any Destructive Pane or Daemon Action

**Get explicit user approval before** killing panes, closing windows, or any action that destroys worker state. No exceptions. These actions lose running agent context, in-progress work, and session history that cannot be recovered.

Destructive actions that require user confirmation:

- **Killing or closing a pane** (`amux kill`, closing a window)
- **Killing a process** in a worker pane — capture diagnostics first (`kill -3` / SIGQUIT for Go goroutine trace). The trace is the only evidence for deadlock root cause and is destroyed on kill.
- **`/exit` on codex** — run postmortem first. Session context (reasoning, corrections, decisions) is destroyed on exit and cannot be recovered.
- **Mass `send-keys`** — if sending to more than 3 panes, present the message and pane list to the user for approval. Batch operations are where mistakes scale.

- **Recovery ≠ assignment**: restoring a codex process is a separate action from giving it work. After recovery, leave workers at idle prompts. Only assign specific, user-approved issues.
- **Detecting when a codex pane finishes**: poll `amux capture` for the **absence** of the `esc to interrupt` line (shown as `Working (Ns • esc to interrupt)` while codex is busy). Do **not** key on the input-box placeholder (`Improve documentation in @filename`) — it is always present, even mid-task, so it false-signals "idle" immediately. Give codex a few seconds to pick up a submitted prompt before the first poll.

### Workflow

Commit straight to `main` and push. No issue tracker, no PRs, no CI.

- Each commit is one logical change and carries its test: a bug fix includes a regression test that fails without the fix.
- The pre-commit hook (goimports, golangci-lint, test invariants) must pass.
- The pre-push hook (`scripts/pre-push-checks.sh`) runs `go build ./...`, `go vet ./...` and the unit tests (`./internal/...`, `./cmd/...`, with `-race`; about 25-30s on the loaded shared machine). A failing build, vet or unit test blocks the push. Diff coverage against the 70% target, measured from unit tests only, is a warning and never blocks: run `make diff-coverage` for the merged unit + integration number before pushing a change whose new lines only integration tests reach.
- Push with `scripts/push-main.sh`. It fetches, rebases onto `origin/main` and pushes inside a push lock, so the push is not rejected because main moved while you waited.
- Integration tests (`./test`) run after the push: the main watcher (`scripts/main-watcher.sh`, run by the coordinator in its own pane) tests each new `origin/main` commit in its own worktree, reruns failures alone to tell breaks from flakes, and bisects a break to the first bad commit. It also reports, without blocking, the merged unit + integration diff coverage of the lines changed since the last commit it tested (flagged `LOW` under 70%) and any failures in a unit-test run without `-race`, which is the only automatic run of the randomized tests that run fewer cases under the race detector. Its status is the watcher pane's task in `amux list` (pane meta `watcher_status`, `watcher_diff_coverage`, `watcher_unit_tests`), and its log is `$TMPDIR/amux-main-watcher.log`. **The agent whose commit breaks main fixes or reverts it.**
- Several agents share one machine. Run every `go test ./test` under the shared lock: `lockf -k "$TMPDIR/amux-itest.lock" go test ./test ...`. Inside a command that already holds the lock, set `AMUX_ITEST_LOCK_HELD=1` so nested runs (such as `make coverage`) do not wait on it forever.
- For parallel agents, give each its own git worktree under `.claude/worktrees/` and merge the results onto `main`.

### Test Philosophy

Tests should read like specs. Minimize logic in assertions so a human can read the test and immediately understand what behavior is expected. Prefer golden file comparisons (`assertGolden`) over inline predicate functions -- the golden file is the spec, viewable as a standalone document. Use table-driven tests for unit tests with multiple cases -- define a `tests` slice of structs, iterate with `t.Run(tt.name, ...)`, and call `t.Parallel()` in each subtest.

When a change adds a new test or modifies an existing test, run that targeted test slice with `-count=100` before calling the work done. Treat any failure in those repeated runs as a flake to investigate, not as an acceptable one-off.

**Fix flaky tests by finding the root cause.** Never make tests serial to avoid a flake — that hides the bug (shared state, resource contention, missing synchronization) instead of fixing it. If tests deadlock under `-count=3 -parallel=2`, the fix is in the code, not the test runner flags.

**CLI subprocess tests must use the shared hermetic helper.** Do not open-code `exec.Command(os.Args[0], ...)` or `exec.Command(amuxBin, ...)`, and do not inherit ambient `AMUX_SESSION` / `TMUX` state in root or `test/` package tests. Route those tests through the shared helper, for example `newHermeticAmuxCommand(t, "-s", session, "list")`, so they always run with an isolated session and scrubbed env.

**Changes to `main.go` CLI dispatch need direct unit coverage on the touched lines.** Keep the hermetic subprocess tests for end-to-end CLI behavior, but when a change touches the dispatch branches in `main.go`, add direct unit coverage (for example in `main_test.go`) for those specific lines too. The diff coverage check measures the changed `main.go` lines directly and may miss coverage that only arrives through subprocess tests.

**Tests never send real signals to processes they did not start.** A test must never pass a real signalling function (`syscall.Kill`, `os.Process.Signal`, or a production wrapper around them) a pid the test did not start itself. Every signal goes through `internal/procsignal`, whose pure guard refuses pids <= 1 (and process groups <= 1, so a group can never become kill(-1)); test signalling logic by passing a recording fake `procsignal.Func`. To kill(2), -1 means every process the user owns and 0 means the caller's own process group: on 2026-12-15 a test that sent SIGTERM to pid -1 took down the user's whole session.

**Cover every branch of a new function before pushing.** Changed lines should meet the patch target (currently 70%). Nothing blocks on it: the pre-push hook warns from unit-test coverage, and the main watcher reports merged unit + integration coverage for each commit after it lands. Check before pushing with `make diff-coverage`, which measures merged coverage and fails below the target. Write unit tests for the early returns too -- nil guards and error paths, not just the happy path -- so the function's branches are covered up front. To exercise a tty-ioctl error path on macOS, pass a regular file as the fd: it reliably yields `ENOTTY`, whereas a pipe fd does not.

**Golden files** live in `test/testdata/`. Two types:

- `.golden` -- structural layout frame (status lines, borders, global bar). Open one and you see the expected screen layout.
- `.color` -- border color map using Catppuccin color initials (`R`=Rosewater, `F`=Flamingo, `M`=Mauve, `.`=dim, `|`=global bar). Shows which borders should be colored at a glance.

Regenerate goldens after intentional rendering changes: `cd test && go test -run TestGolden -update`

### User Handoffs

Before stopping to wait for user input, suggest the next concrete action the user should take or approve. Do not end at "waiting on you" without a specific next step.

### Merge Conflict Resolution

After resolving merge conflicts, run `go vet ./...` locally before committing. Git auto-merge can silently produce duplicate declarations (e.g., methods defined in both sides) that compile but fail vet.

### Adding A New Feature

See [CONTRIBUTING.md](CONTRIBUTING.md) for the workflow. Additional note for agents:

1. **Check what dependencies already provide.** Before designing a custom solution, check if the underlying library (for example, `charmbracelet/x/vt`) already supports the capability. Read tests and exported methods in `go/pkg/mod/`.

### Fixing A Bug

See [CONTRIBUTING.md](CONTRIBUTING.md) for the workflow.

### Adding A New CLI Command

See [CONTRIBUTING.md](CONTRIBUTING.md) for the workflow.

### Debugging Rendering

Use `amux capture --format json` to inspect composited output programmatically. To isolate whether a rendering bug is in the compositor (multi-pane compositing) or per-pane terminal emulation:

1. Capture the full session: `amux capture --format json` -- identify which panes show artifacts
2. Zoom the affected pane: `amux zoom pane-N` -- wait a few seconds, capture again
3. If the zoomed view is clean but the unzoomed view is corrupted, the bug is in the compositor or diff renderer (cell-grid boundary calculation, status bar overlay, or border compositing)
4. If the zoomed view is also corrupted, the bug is in the terminal emulator or PTY output

For cursor bugs in TUIs that may draw their own cursor (for example, Claude Code), compare `amux capture --format json` with `amux capture --ansi pane-N`. If ANSI shows a reverse-video block in pane content but JSON reports a stale cursor position, treat the app-drawn cursor as the visible source of truth and debug cursor-block detection separately from emulator cursor metadata.

Trigger patterns for compositor bugs: long or truncated lines near pane boundaries, status bar overlays adjacent to wrapped content, and high-frequency output (for example, `htop` or progress bars).

### Debugging Client Performance

When the user reports cross-pane lag (typing in one pane stalls others, scrollback feels slow under load), the bottleneck is almost always the client renderer actor — a single goroutine that drains PTY output, publishes captures, and serves snapshot queries for every pane. Server pprof will not show it; capture the client.

Enable pprof first in `~/.config/amux/config.toml`: `[debug]\npprof = true`, then restart.

Prefer the built-in `amux debug` commands — they target the latest attached client pprof endpoint directly, so you skip hand-probing for a live socket (the `main.client.pprof` symlink can be stale):

```bash
amux -s <session> debug frames                         # render frame stats: p50/p95/p99 frame time, cells diffed
amux -s <session> debug client-profile --duration 20s  # client CPU profile while the user reproduces the lag
amux -s <session> debug client-goroutines              # live client goroutine dump
amux -s <session> debug client-heap                    # client heap summary
```

`debug frames` is the fastest triage: high p95/p99 frame times point straight at the renderer actor. For a CPU profile, run `debug client-profile` while the user reproduces the lag, then analyze with `go tool pprof -top -cum <file>` — look for cumulative time under `actorLoop` and per-line cost in `capturePaneRenderSnapshot`, `publishPaneCapture`, or `withRendererActorValue` call sites.

If the `amux debug client-*` commands cannot reach the client (none attached, or you need the raw socket), fall back to probing by hand — probe by PID since the symlink may be stale:

```bash
for s in /tmp/amux-$UID/<session>.client.*.pprof; do
  curl -s --max-time 2 --unix-socket "$s" http://amux/debug/pprof/ -o /dev/null -w "$s: %{http_code}\n"
done
curl -s --max-time 30 --unix-socket "$LIVE_SOCKET" \
  "http://amux/debug/pprof/profile?seconds=20" -o /tmp/amux-client.pprof
```

Before forming a code-analysis hypothesis on a capture-path regression, read the full commit-message bodies of the adjacent changes in that area (LAB-1634, LAB-1663, LAB-1731, LAB-1833 as of 2026-05). Each one documents a deliberate trade-off (what was kept on the actor vs moved off, what was left as a follow-up) that is invisible from the diff alone. Skipping this step has produced wrong-function hypotheses that pprof later corrected.

### Hot-Reload

Both client and server watch the binary and re-exec on changes (`reload.go`). Running `make install` replaces the installed binary atomically, which then triggers automatic reload of both -- panes and shells are preserved across server reloads via checkpoint and restore.

Socket location: `/tmp/amux-$UID/<session-name>`

## Configuration

See [README.md -- Configuration](README.md#configuration) for the `config.toml` format. Config parsing lives in `config/config.go`.
