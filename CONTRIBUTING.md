# Contributing to amux

## Prerequisites

- Go 1.26+
- tmux (optional, only needed for comparison benchmarks)

## Install

```bash
make setup                         # activate repo git hooks
make install                       # install amux
go test ./...                       # run all tests
```

Hot-reload: both client and server watch the binary and re-exec on changes. Use `make install` so the installed binary is replaced atomically before reload, preserving panes and shells.

To test manually after building:

```bash
amux                              # start or reattach to a session
amux capture --format json        # structured JSON output for agents
```

## AI Agents

- Shared repo instructions live in `AGENTS.md`.
- `CLAUDE.md` is a thin Claude Code shim plus notes about Claude-only hooks.
- Claude Code also loads `.claude/settings.json` and `.claude/hooks/`.
- Codex reads `AGENTS.md` and can discover repo skills from `.agents/skills/`.
- Run `make setup` after cloning so repo Git hooks are active regardless of which tool you use.
- Optional for Codex users: trust the repo, then install the OpenAI Docs MCP server with `codex mcp add openaiDeveloperDocs --url https://developers.openai.com/mcp`.

## Test

Every bug fix and feature lands with a test in the same commit. See [AGENTS.md — Workflow](AGENTS.md#workflow).

### Integration tests

The harness in `test/server_harness_test.go` drives amux directly over the Unix socket. The full suite takes about a minute at `-parallel 8`, so it runs after the push in the main watcher rather than in the pre-push hook.

Keep startup behavior per-session. Parallel tests may bring up many servers at once, so server startup must not do cross-session socket cleanup or other global sweeps that can remove another live test session's socket.

If you add or change harness startup signals, make "ready" mean the next harness operation can succeed immediately. For example, a ready signal used before client attach should only fire once the server can actually accept that attach.

```bash
go test -v -run TestYourFeature ./test/ -timeout 30s
```

### Unit tests

Use table-driven tests with `t.Run(tt.name, ...)` and `t.Parallel()`. See `layout_test.go`, `window_test.go`, `emulator_test.go` for examples.

Root CLI subprocess tests must use the shared hermetic helper in the root package tests. Do not open-code `exec.Command(os.Args[0], ...)` or inherit ambient `AMUX_SESSION` / `TMUX` state in those tests.

### Golden files

Golden files live in `test/testdata/`:
- `.golden` — structural layout frame (status lines, borders, global bar)
- `.color` — border color map using Catppuccin color initials

Regenerate after intentional rendering changes:

```bash
cd test && go test -run TestGolden -update
```

## Adding a feature

1. Check what dependencies already provide before building a custom solution
2. Write an integration test first in `test/`
3. Implement the feature
4. Verify: `go test -v -run TestYourFeature ./test/ -timeout 30s`
5. Add unit tests for complex logic (layout algorithms, rendering, protocol)

## Fixing a bug

1. Write a failing regression test that reproduces the bug
2. Fix the bug
3. Verify: `go test ./...`

## Adding a CLI command

1. Add the command to the `switch` in `main.go` (use `runServerCommand()` for server-side commands)
2. Add the handler in `internal/server/client_conn.go` `handleCommand()` method
3. Update `printUsage()` in `main.go`
4. Write an integration test in `test/`

## Commits

- Commit straight to `main`: one logical change per commit, with its test.
- The pre-commit hook (goimports, golangci-lint, test invariants) must pass.
- The pre-push hook builds, vets and runs the unit tests; a failure blocks the push. Diff coverage is only a warning there, and the main watcher reports merged diff coverage for each commit after the push.

## Releasing

Releases are cut by pushing a `v*` tag. `.github/workflows/release.yml` then runs GoReleaser, which builds darwin and linux binaries for amd64 and arm64, stamps the version so `amux version` prints it, publishes the GitHub release, and updates the formula in `weill-labs/homebrew-tap` (it needs the `HOMEBREW_TAP_GITHUB_TOKEN` repository secret). A `verify` job then installs the release on Linux and macOS.

1. Check the build: `make release-dry-run` builds the same archives into `dist/` without publishing.
2. Tag and push: `git tag -a v0.6.0 -m "amux v0.6.0" && git push origin v0.6.0`.
3. After the workflow finishes, check the release the way a new user installs it:

   ```bash
   make verify-release VERSION=v0.6.0
   ```

   This runs `scripts/install-release.sh` into a temporary HOME and bin dir, checks that `amux version` reports the tag, starts a throwaway server and runs `amux doctor`. It downloads from GitHub, so it needs network and is not part of `go test`. Also run `brew upgrade weill-labs/tap/amux && amux version` to check the tap.

By contributing, you agree that your contribution is licensed under the [MIT License](LICENSE).
