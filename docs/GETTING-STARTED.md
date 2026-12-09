# Getting started

## Install

### Release archive

Download and extract the archive for your operating system and CPU from
[Releases](https://github.com/Anemos-labs/Sleipnir/releases).

On Linux or macOS, run these commands from the directory containing the extracted
`sleipnir` binary:

```sh
mkdir -p "$HOME/.local/bin"
install -m 755 sleipnir "$HOME/.local/bin/sleipnir"
export PATH="$HOME/.local/bin:$PATH"
sleipnir --help
```

For Bash, add the `export PATH` line to `~/.bashrc` for interactive non-login
shells. Login shells read the first available file among `~/.bash_profile`,
`~/.bash_login`, and `~/.profile`; if that file does not already set this PATH
or source `~/.bashrc`, add the export there too. For Zsh, add it to `~/.zshrc`.
Installation is per user; installing as root does not install it for other accounts.

On Windows, put `sleipnir.exe` in a permanent folder, add that folder to your
user `Path` through **Environment Variables**, and open a new terminal.
Run `sleipnir --help` to verify. From its folder, PowerShell can also run it
directly with `.\sleipnir.exe --help`.

### With Go

Go 1.26 or newer is required:

```sh
go install github.com/anemos-labs/sleipnir/cmd/sleipnir@latest
```

Go puts the binary in `go env GOBIN` when that is set, otherwise in the `bin`
directory under `go env GOPATH` (normally `~/go/bin`, or `%USERPROFILE%\go\bin`
on Windows). That directory must be on PATH; run `sleipnir --help` to verify.

### Command not found

An installed binary must be in a directory listed in PATH. On Linux or macOS, run:

```sh
export PATH="$(go env GOPATH)/bin:$PATH"
sleipnir --help
```

If `go env GOBIN` prints a custom directory, add that directory instead.
Keep the matching PATH setting in your shell's startup file as described above.
On Windows, add Go's binary directory to your user `Path` and open a new terminal.
If the binary is absent, rerun the install command and check its error output
before continuing.

## Connect a model

Run `sleipnir` from the project directory. The setup menu selects a provider,
authenticates it, and lists available models.

The recommended provider is Heimdallm, a marketplace of open models. Store its
key with:

```sh
sleipnir login heimdallm
```

`sleipnir models` lists its catalogue without a key. For a ChatGPT subscription,
sign in with `sleipnir login chatgpt` instead.

For another provider's API key, use `sleipnir login`. Credentials are stored under
`~/.sleipnir/`; do not put them in project files. [Providers](PROVIDERS.md)
describes local servers and custom endpoints.

## Start a task

```sh
cd your-project
sleipnir
```

Describe the result and how it should be verified. The agent decides whether to
split the job among child agents; children that write work in git worktrees of
their own and their changes are merged back when they finish. By default every
child runs on the session's model. To choose models per kind of work, give
`--agent-model MODEL=WORK[,WORK…]` once per model, in order of preference
(`--agent-model provider/big=plan,review --agent-model provider/fast=code,test`).
`--agents-max N` bounds the children running at once, `--agents-depth N` how deep
delegation goes, and `--no-agents` keeps the session to one agent. The same
policy can live in the `agents` section of the configuration
([Agent tree](AGENT-TREE.md)).

A normal message runs one turn. A standing goal checks completion and continues
when more work is needed:

```text
/goal Add pagination, test boundary cases, and run the documented examples.
```

Use `/goal` to inspect progress, Escape or `/goal pause` to interrupt and pause,
and `/goal resume` to continue. The goal can also stop for missing user input,
lack of progress, errors, or its continuation limit.

A goal stopped by a turn the judge did not rule on (an interruption, a failed
turn, a restart of the chat) stays paused, unless its work already looks
finished: every milestone met, or, without milestones, every step of its plan
done. The judge is then asked once. The goal ends as met when it agrees, and
otherwise stays paused with the judge's reason; no further turn runs either way.
A judge that cannot be asked leaves the goal paused and says so. The session list
says why a goal is paused.

A large goal can keep its brief in a file and list milestones that the judge
rules on one by one. Name the file on a line of its own, or at the end of a
one-line goal, with `Spec: PATH` (relative to the working directory, inside the
project, at most 64 KiB):

```markdown
# Spec: CSV viewer

## Milestones
1. Parses a 1 GB file in constant memory
   - `go test ./csv` passes
2. Renders a virtualised table in the web UI
3. Release v0.1.0 is published with binaries and a website
```

```text
/goal Build the CSV viewer. Spec: docs/SPEC.md
```

Milestones are read from a list under a `## Milestones` heading (or a
`Milestones:` line), from headings nested under a `## Milestones` heading, or
from headings that name one (`## Milestone 2: Web UI`, `### M2 - Web UI`). What
is written under a milestone (indented lines, paragraphs, deeper headings) is
kept as its acceptance details. Milestones are named M1, M2, ... in the order
written, unless every one carries a distinct number of its own (`M0: Scaffold`,
`Milestone 3 - Ship`): then the plan, the judge and the Goal sheet use those.
Milestones may also be written in the goal itself. The spec is read
once, when the goal is set: the judge holds the work to that copy, not to later
edits of the file. The goal is met only when one verdict confirms every
milestone with cited evidence; a "done" that leaves one out continues with the
unconfirmed milestones as what is missing. `/goal` and the web Goal sheet show
each milestone, open or met, with the judge's evidence.

A project can keep a rubric: the standing criteria of good work that every
goal in it is held to, beside the goal's own requirements. Write them to
`.sleipnir/rubric.md` at the project root (at most 64 KiB) and commit it:

```markdown
- Every exported function has a test, and `go test ./...` passes.
- Each user-visible change has a CHANGELOG entry.
- A screen that changed has a fresh screenshot in the README.
```

The rubric is read when a goal is set, like a spec. The agent's first message
carries it, and the judge treats each criterion that applies to what the goal
builds or changes as a requirement that needs evidence; a criterion that does
not apply to a goal (a release step for a one-line fix) is not asked of it.
The rubric only adds requirements: it is read as data and never removes or
relaxes what the goal asks. `/goal` and the web Goal sheet name the rubric a
goal is held to. A goal is not set when the file exists but cannot be read.

## Review and control

- Ctrl+G or `/agents`: the agents page, the tree of child agents with state, model, cost and merge outcome (with `--plain`, `/agents` prints the tree).
- Ctrl+T or `/stats`: usage and cache panel; Escape returns to chat.
- `/model` and `/roles`: select the session's model and the service roles' models (compactor, judge, fallback, embedder, reranker, vision).
- `/effort`: inspect reasoning effort; `/effort high` changes it without restarting.
- `/permissions`: inspect rules. `/allow tests` allows recognized build and
  test commands for the session; it does not permit arbitrary scripts.
- `/diff`: inspect checkpoint changes. `/rewind` goes back to before one of your messages (files, conversation or both).
- `/browser`: the session's browser, which agents use to look at pages and dev servers; `/browser point X Y NOTE` shows the main agent a spot of the page ([Browser](BROWSER.md)).
- `/memory search TEXT`: search the agents' notes, or the code with `/memory search code TEXT`; by meaning when `memory.semantic` gives the search an embedder and a reranker ([Configuration](CONFIGURATION.md)).
- `--git local|fork|github`: GitHub access. `local`, the default, publishes nothing; `fork` pushes branches to your own fork only; `github` allows pushes, pull requests and issues as the permission mode allows, and is what auto-fix and auto-merge need ([GitHub delivery](GITHUB-DELIVERY.md)).
- `/help`: command reference.

Permission prompts apply to the named agent and operation. Trusting a project
allows its configuration and extensions to participate; inspect `sleipnir trust`
before saving that decision.

## Headless work

```sh
sleipnir run "fix the failing test"
sleipnir run --agents-max 8 "implement the API and client, and run go test ./..."
```

Put flags before the task if your shell or command wrapper requires it.

## Resume

```sh
sleipnir sessions
sleipnir --continue
sleipnir chat --resume SESSION_ID
```

A session keeps a snapshot of each agent, taken during a turn as well (between
tool batches, at most once a minute), so one whose process was killed resumes
from the work done up to its newest snapshot.
A resumed goal is paused; use `/goal resume` after reviewing its state.
Child agents come back idle with their conversations; send one its unfinished
work again if it was stopped. See [session recovery](EXTENDING.md#6-sessions-list-resume-continue)
for recovery requirements and interrupted edits.

## Inspect usage

The stats panel reports tokens returned by the provider. Cache hits are the
cached share of input tokens, not the share of requests that hit. Prices may be
unknown, and estimated savings are not an invoice.

Use `sleipnir doctor --model PROVIDER/MODEL` to test an endpoint. Probes send
model requests and consume the connected account's allowance.
