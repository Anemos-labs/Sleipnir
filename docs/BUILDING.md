# Building and contributing

## Toolchain

Use Go 1.26 or newer. The minimum version is declared in `go.mod`.
Dependencies are deliberately limited to the standard library and
`golang.org/x/{net,sys,term}`. Change module files only when needed.

```sh
go build ./...
go build -o bin/sleipnir ./cmd/sleipnir
go test -race -count=1 ./...
go vet ./...
gofmt -l cmd internal
```

The final command must print nothing. `scripts/check.sh` runs the broader
repository checks. See [Testing](TESTING.md) and [Repository setup](REPO-SETUP.md).

## Code conventions

- Keep provider-specific serialization in adapters.
- Return actionable tool errors as `tools.Result{IsError: true}`; use Go errors
  for harness failures.
- Sort map-derived prompt content. Never insert clocks or random identifiers
  into stable prompt layers.
- Keep tool schemas and descriptions concise. Every agent sends the same tool
  list; enforce restrictions through permissions.
- Protect shared state explicitly. Avoid mutable globals.
- Route writes through permissions, checkpoints, and stale-read checks.
- Use the event log for usage and progress shown by the UI.
- Keep command help and tables readable in an 80-column terminal.

## Tests

Use temporary directories and isolated homes. Test observable behavior,
cancellation, hostile input, and concurrency. Synchronize concurrent tests with
barriers; use timeouts as hang guards, not performance assertions.

Platform tests must account for symlinks, case-insensitive filesystems, CRLF,
process semantics, and unavailable tools. Do not hide an implementation failure
by weakening an acceptance test.

## Terminal changes

Run changed screens in a real terminal and inspect their colors and layout:

```sh
scripts/look.sh /tmp/menu.png --cols 80 --key Down -- sleipnir login
node scripts/svg2png.mjs docs/media/chat.svg /tmp/chat.png --at 2
```

Open the PNG. Test narrow windows, resize, cancellation, and approval prompts.
A text snapshot cannot verify contrast. `scripts/look.sh` requires tmux,
util-linux script, Go, Node, and Playwright Chromium; it builds `bin/sleipnir` and uses a temporary home unless `--home` names one.

`scripts/record-demo.sh` draws the recordings in `docs/media` from the committed session log and chat transcript; `--check`
and a test in `internal/tui/app` fail when they differ from what the code draws.
Label scripted model output as such. Do not use stale recordings to describe
the current interface.

## Browser interface changes

The page is plain files in `internal/web/ui` (no build step, no network access at run time) embedded in the binary. Work
on it against a server with canned data, or against the real one on a demo project:

```sh
go run ./internal/web/webtest/cmd/fakeserver          # canned sessions, no model and no keys
SLEIPNIR_HOME=$(mktemp -d) sleipnir web --fixture shop     # a real server over a demo project on the mock provider; a scratch state directory
SLEIPNIR_HOME=$(mktemp -d) sleipnir web --fixture browser  # the same, the main agent looking at a page in the Browser tab
                                                      # (also orders, docs, fanout, outage, all)
node --test internal/web/uidev/test/*.test.mjs        # data layer, reducer, forms, hostile strings
node scripts/web-shots.mjs                            # the screenshots of docs/media/web, each from a `--fixture` server of bin/sleipnir (build it first; Playwright)
node scripts/web-ui-dev.mjs                           # the page's files alone, with the server's Content-Security-Policy
```

Open the page and look at it, in a wide and a phone-sized window; a test of the markup cannot tell a readable
highlight from white on white. Strings from the server are data: they reach the page through `esc()` or `textContent`,
never as markup. After a change to a flag or a command, `sh scripts/gen-cli-docs.sh` and `sh scripts/gen-clispec.sh`
regenerate `docs/CLI.md` and the specification the page's command runner reads.

## Changing prompt bytes

Prompt changes affect cache reuse. Review golden diffs before accepting them.

1. Update the relevant golden test intentionally.
2. If `kv.Render` changes output for the same stack and options, bump
   `kv.RendererVersion` and append the reported digest to `renderHistory`.
3. Describe the scope and cost of the change in `CHANGELOG.md`. Run
   `sleipnir sim` when assessing a policy change; identify its assumptions.
4. Check the final provider payload, including message boundaries and replayed
   output items. An internal hash is not a provider cache key.

## Documentation

Doc comments cover at least 90% of named production Go functions and methods in
`cmd/` and `internal/`. The check excludes `_test.go`, generated files, `testdata`,
and vendored code, and includes every platform variant. Anonymous callbacks are
not separate declarations. Run `go test ./internal/repocheck -run TestProductionDocCoverage -v`
to inspect coverage. CI enforces the same check without external services.

Comments describe observable behavior, return values, side effects, errors,
ownership, and concurrency constraints where relevant. They must remain accurate
when code changes. A percentage measures comment presence; review establishes
whether the comment is useful. Avoid comments that merely repeat the function name.

Describe current behavior, configuration, invariants, and limitations.
Use timeless, impersonal language. Keep session narratives, handoffs, personal
notes, and unsupported performance claims out of the repository. Git records
implementation history; the changelog records compatibility changes and links
the versioned release history.

[Maintenance](MAINTENANCE.md) lists sources of truth, automated drift checks,
and the file/line age audit used to prioritize reviews.
