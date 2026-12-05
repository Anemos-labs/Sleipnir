# Architecture

Sleipnir assembles a provider, tools, permissions, context management, and an
event log into a coding session. A session has one agent the person talks to;
any agent may start child agents for parts of its job (the agent tree).

## Request path

1. The agent applies any ready compaction or shared-context update.
2. `internal/kv` renders stable context before conversation history and the
   agent's live tail. It plans provider-supported cache boundaries.
3. A prefix guard compares the internal prompt with the previous request.
   It detects undeclared changes; it cannot prove server-side cache reuse.
4. The agent tree admits child turns within its concurrency limits (`max_concurrent`, per session and per model).
5. A provider adapter renders the API payload and streams a response.
6. The event log records requests, responses, usage, and tool results.
7. Tools run subject to permissions, worktree confinement, checkpoints, and stale-read checks.

## Packages

| Package | Responsibility |
|---|---|
| `cmd/sleipnir` | CLI and session commands |
| `internal/session` | Configuration and component assembly |
| `internal/agent` | Model/tool loop, retry, budgets, compaction, and the snapshots a resume restores (written after each turn, each compaction and, during a turn, between tool batches at most once a minute, so a killed process resumes from the work done) |
| `internal/goal` | Standing-goal state and completion evaluation |
| `internal/research` | Deep research runs: depths, the evidence ledger, quote checks, phase checks and the wiki renderer ([Research](RESEARCH.md)) |
| `internal/scan`, `internal/pentest` | Deep scans of a repository and penetration tests of a live target, run by the agents of a session ([Deep scan](SCAN.md), [Penetration test](PENTEST.md)) |
| `internal/sched` | Goals run on a cron schedule, with pause and resume, and the daemon that runs the due ones |
| `internal/kv` | Prompt layers, rendering, cache guard, compaction and archive |
| `internal/provider` | Chat Completions, Responses, Messages, probes and mocks |
| `internal/cost` | Token categories, provider cache models and pricing |
| `internal/tree` | The agent tree: the delegation policy, the `agent` tool, child agents and their worktrees, and three-way merges back into the parent's directory ([Agent tree](AGENT-TREE.md)) |
| `internal/acp` | The Agent Client Protocol between a parent and its child, in-process for a Sleipnir child or over a subprocess's pipes for an external ACP agent |
| `internal/gitguard` | The git hooks, `gh` and credential helper that hold a session's git mode in what its commands run |
| `internal/workspace`, `internal/gitx` | Worktrees for writing children; git plumbing and file merges |
| `internal/tools`, `internal/perm` | Tool execution and permission enforcement |
| `internal/browser` | The session's headless browser over the DevTools protocol: tabs per agent, the request gate, the project's file server, pointing ([Browser](BROWSER.md)) |
| `internal/checkpoint` | File snapshots and rewind |
| `internal/events` | Append-only log and content-addressed blobs |
| `internal/tui` | Terminal input, rendering, live views and replay |
| `internal/web` | Browser interface: loopback HTTP server, authentication, event streams and the embedded UI (its routes, confirmations and stream: [Web API](WEB-API.md)); `wire` (its JSON shapes), `seam` (the interfaces between its packages) and `webtest` (fakes and a fake server) |
| `internal/web/translate`, `approvals` | Events of a session as the page's vocabulary (live, replayed or followed from a log); permission questions bridged to the page |
| `internal/web/wsvc`, `settings`, `tools`, `runner`, `clispec` | Routes of the workspace, the settings, the recorded sessions, schedule and doctor, and the command runner with the specification of the command line generated from `docs/CLI.md` |
| `internal/config`, `internal/memory` | Settings and instruction files |
| `internal/lessons`, `internal/lore`, `internal/codeindex` | Memory across sessions: lessons from ended goals, a project's notes by role, and code search by meaning (`memory.semantic`) |
| `internal/delivery` | The GitHub lifecycle of one objective: auto-fix and auto-merge ([GitHub delivery](GITHUB-DELIVERY.md)) |
| `internal/sandbox`, `internal/harden`, `internal/trust` | Container sessions, hardening of the harness process, and the remembered trust of a project's files ([Security](SECURITY.md)) |
| `internal/skills`, `internal/hooks`, `internal/mcp` | Extensions |
| `internal/mcpserve`, `internal/acpserve` | Sleipnir as a tool server (MCP) or as an agent (ACP) for other harnesses; each drives runs of its own and translates their events for the calling client ([MCP](MCP.md), [ACP](ACP.md)) |
| `internal/plugin` | The plugin catalogue, profiles, layered resolution and the kernel that turns plugins on and off ([PLUGINS.md](PLUGINS.md)) |
| `internal/rl` | Rollouts, verification, rewards and trajectory exports |

## Plugins

A session resolves its plugin set before anything else (`plugin.Resolve` over the catalogue, the profile and every
configuration layer), and every feature asks the set whether it is on: the tool registry is built by kernel activators
(one per tool plugin), skills, commands, agents, hooks and instruction files are loaded only for plugins that are on, and
delegation and the goal machinery read the same set. The web page reads the set too (`GET /api/plugins`)
and leaves out each view whose plugin is off. A change waits for the session to start again, because tool lists and the
shared layer are part of the prompt cache key.

## Goals and the agent tree

A standing goal records an objective and plan. After a turn, a separate judge
uses the answer, plan, and tool evidence to decide whether to finish, continue,
or request user input. Continuations append to the conversation. Cancellation
pauses the goal. Progress and continuation limits bound the loop. A goal may
name a spec file and list milestones; the spec is snapshotted when the goal is
set, and the judge must confirm each milestone with cited evidence in the same
verdict before the goal is met. The judge runs on the `judge` role's model when
one is named; a "done" from a judge model that is not the session's is then
confirmed by a second judgment on the session's model, and the goal is met only
when both agree. When the `embedder` role names a model, `internal/lessons`
keeps a store of strategies and pitfalls distilled from ended goals: retrieval
by embedding similarity weighted by each lesson's win rate (optionally reordered
by the `reranker` role) feeds a goal's first message, and the outcome credits
the lessons it used.

Any agent may start child agents with the `agent` tool, each for a kind of work
on a model the session's delegation policy allows; a child may start its own, up
to the policy's depth. Children share the tool list, the constitution and the
project context, and every agent's role layer is the same bytes; what differs
is the assignment its first turn carries (its parent, kind of work, directory and
brief).
Parent and child speak the Agent Client Protocol (`internal/acp`), so an external
ACP agent can be a child too. A child that writes works in a git worktree of its
own and its changes are merged three ways into its parent's directory when its
turn ends well; planning and research children are read-only, and a reviewer of changed code works in a copy of it
that is never merged. Reports
and streamed messages reach the parent as tool results. Each agent's live tail
lists its open children. [Agent tree](AGENT-TREE.md)

## Context and caching

Stable context precedes private history. Compaction and shared-context changes
are explicit rebases. Responses routes persist live-tail notices so earlier message
endings remain present. Provider cache behavior is a capability, not a property
of the internal prompt alone. [Cache design](CACHE-DESIGN.md)

## Trust boundaries

Tool output, remote content, other agents' reports and messages, and repository
files are data. Project trust gates executable configuration and the models and
programs the delegation policy may start. Writes use permission checks, worktree
confinement, checkpoints, and file-state validation. Credentials stay outside tool
environments. [Security](SECURITY.md)

## Observability

The CLI, terminal panels, inspector, and trajectory exporters read session events.
Replay reconstructs recorded prompts and state; it does not reproduce a
provider's hidden prompt processing or cache placement.
