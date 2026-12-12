# Testing

## Required checks

```sh
go test -race -count=1 ./...
go vet ./...
go build ./...
gofmt -l cmd internal
```

The terminal and web interfaces are kept level by `internal/parity` and the tests it names (`docs/PARITY.md`); they run with the
required checks above and the node tests of `internal/web/uidev/test`.

`scripts/check.sh` also checks generated files, module consistency, dependency
policy, action pinning, and release builds. CI configuration is in
`.github/workflows/`. The broad Windows suite excludes packages listed with reasons
in `scripts/windows-excluded.txt`. A required Windows runtime job checks session
lock contention, release, and recovery after process death; command quoting across
`cmd.exe`, hooks, and shell tools; detected shell guidance in fresh and resumed
provider requests; and native workspace reads and writes, path rules,
protected files, symlink and junction escapes, and worktree confinement:

```sh
go test -count=1 -timeout 3m ./internal/session -run 'Test(SessionDirectoryLock|ASessionDirectoryHasOneWriter)'
go test -count=1 -timeout 3m ./internal/perm ./internal/session -run 'TestWindows(Workspace|Junction|Glob)'
go test -count=1 -timeout 3m ./internal/executil
go test -count=1 -timeout 3m ./internal/session -run 'TestWindowsQuotedCommands'
go test -count=1 -timeout 3m ./internal/tools/shell ./internal/session -run '^TestRuntimeShell'
```

## Coverage by layer

| Check | Purpose |
|---|---|
| Unit and regression tests | Behavior, errors, input limits, and concurrency |
| Provider wire and streaming tests | API payloads, tool and reasoning replay, usage, partial streams |
| Cache boundary tests | Reuse of complete previously sent messages, not just internal blocks |
| Golden prompt tests | Deliberate changes to stable bytes |
| Real-binary and pseudo-terminal tests | Keyboard input, signals, exit status, resize and rendering |
| Fuzz tests | Malformed inputs and parser limits |
| Leak, chaos and soak tests | Cleanup, endpoint failures and long sessions |
| Allocation gates and benchmarks | Memory behavior and hot-path performance |
| Long-session load | Resuming a synthetic session of 36,000 events (`internal/events/eventstest`) costs at most six decodings of its log, measured without the race detector; `BenchmarkResumeLongSession` and `BenchmarkReadLongHistory` time a resume and the web page's history of one of 200,000 events |
| Repository checks | Links, workflows, platform and release configuration |
| Code-age collector | Committed line attribution across formatting and renames, unusual paths, incomplete history, and safe report rendering; see [Maintenance](MAINTENANCE.md) |
| Production doc coverage | At least 90% of named, non-generated Go functions and methods have doc comments; tests and fixtures are excluded |
| Browser interface: Go | The server envelope (token, Host and Origin, CSRF header, body limits, confirmation ids), every route with its error cases, the registered routes against the tables of [Web API](WEB-API.md), the event translator against recorded logs, and the host over real sessions on the mock provider, including the real binary with `sleipnir web --fixture` |
| Browser interface: JavaScript | `node --test internal/web/uidev/test/*.test.mjs`: the data layer, the reducer on recorded streams, the forms and state machines, and hostile strings in every field the server sends (names, diffs, command output, tool-server text) rendering as text; on a stand-in browser (`fakechrome.mjs`), that the DevTools client of the `*.browser.mjs` scripts (`cdp.mjs`) kills a browser that hangs or exits while it starts, removes its profile, names the step it stopped at, and ends a call that is never answered |
| Browser interface: appearance | The `*.browser.mjs` scripts of `internal/web/uidev/test` drive the page in headless Chromium (outside `node --test` and CI), and `node scripts/web-shots.mjs` takes the screenshots of `docs/media/web` from `sleipnir web --fixture` servers; a change to a screen is then looked at; see [Building](BUILDING.md) |
| Built-in skill scripts | `node --test internal/skills/builtin/test/*.test.mjs`: the reverse-engineering-ui skill's `compare.mjs` on recorded captures: the claims it fails (a missing page, sideways scrolling, errors and failed requests the original does not have, missing landmarks), the measured differences it names, and that a width or page never captured is reported as not compared and never passes; the shodan skill's `shodan.mjs` and the vuln-check skill's `vulns.mjs`: requests, refusals, ranking and reports, with no network |
| Recordings | `go test ./internal/tui/app -run TestTheCommittedGalleryIsWhatTheCodeDraws` and `scripts/record-demo.sh --check`: the SVGs of `docs/media` match what the code draws from the committed session log and chat transcript |
| Agent tree | `go test ./internal/tree ./internal/acp`: the delegation policy and its caps, nested children, cancellation, the reminder to read reports, three-way merges and conflicts (concurrent merges into one file included), an external agent over ACP, ACP's permission round trip and file confinement, ids never reused, and 150 children at up to 48 at once, each in a worktree, all merged |

Use a focused test while fixing a bug, then run the relevant package suites.
A regression test should demonstrate the original failure. Do not add tests
whose only purpose is to enforce prose, test counts, or a preferred document layout.

Widget growth checks compare CPU work for an input and eight times that input.
They use process CPU time on Unix and process CPU cycles on Windows, excluding
scheduler wait time from the ratio. Control workloads verify that the check
tolerates scheduling delays and detects quadratic growth. Other platforms use
elapsed wall time and skip the scheduler-wait control.

## Terminal verification

Inspect changes in a real terminal at narrow and wide sizes. Open generated
screenshots and check contrast, wrapping, focus, and cursor placement.
See [Building](BUILDING.md).

## Endpoint and task quality

Mocks exercise protocol contracts. They do not establish real provider caching,
latency, pricing, or task quality.

[Validation](VALIDATION.md) covers endpoint behavior.
[Benchmarks](BENCHMARKS.md) covers paired task comparisons.
[Manual acceptance checks](DOGFOOD.md) covers the interactive workflow.
