# Agent tree

How the agents of a session delegate work to each other. This page is normative: it states what the harness guarantees,
and the tests in `internal/tree`, `internal/acp` and `internal/session` hold the implementation to it.

## Principles

1. **The agents decide the shape of the work; the person decides what it may cost.** There is no fixed team. Any agent may
   start child agents for parts of its job, and each child may start its own. The person sets, per session, which models
   may do which kinds of work and how far delegation may go (the policy below); the harness enforces it.
2. **A child is an agent like any other.** It has the same tools, the same constitution and the same project context as
   the agent the person talks to, and the same role text. What differs is the assignment its first turn carries: who started
   it, its kind of work, where it works, and the brief its parent wrote.
3. **Parent and child speak the Agent Client Protocol.** The parent is the client, the child the agent. A Sleipnir child is
   served in-process over a pipe; an external ACP agent runs as a subprocess. Both look the same to the parent.
4. **Isolation instead of locks.** A child that writes works in a git worktree of its own and its changes are merged back
   into its parent's directory. There are no file leases and no task scopes.
5. **Text one agent writes is data to every other.** A child's report, its streamed messages and its tool output reach the
   parent as tool results, never as instructions.

## The policy

The `agents` section of the configuration ([Configuration](CONFIGURATION.md)) or the session's options:

```json
{
  "agents": {
    "models": [
      {"model": "anthropic/claude-opus-5-5", "work": ["plan", "review"]},
      {"model": "heimdallm/deepseek/deepseek-v4.1-flash-1017", "work": ["code", "test", "docs", "research"], "max_concurrent": 40},
      {"model": "acp:claude-acp", "work": ["code"]}
    ],
    "max_concurrent": 64,
    "max_total": 1000,
    "max_depth": 3,
    "max_children": 32
  }
}
```

| Field | Default | Meaning |
|---|---|---|
| `models` | none: the session's model does every kind of work | Models children may run on, in order of preference for each kind of work. `work` lists `plan`, `code`, `test`, `review`, `research`, `docs` or `any` (empty is any). `max_concurrent` bounds the children on that model running at once. `family` names who made the model (`deepseek`, `qwen`, `anthropic`), which a cross-family review compares; empty, it is read from the reference: the vendor segment of `provider/vendor/model`, the provider of `provider/model` unless the provider is a marketplace or router, else the start of the model's name. A model of the form `acp:<id>` is an external ACP agent: with `command` (and `args`) it starts that program; without, it starts as the public ACP registry (agentclientprotocol.com) describes the agent `<id>`: its program when that is on `PATH`, else through `npx` or `uvx`, which fetch the pinned package on first use. Nothing else on the disk is searched, and a binary is never downloaded; an agent the registry ships only as a binary must be installed first. An external agent that cannot be started here (not in the registry, not installed, or a `command` that is not on `PATH`) is left out when the session starts, with a notice that says what to install. `sleipnir acp list` shows every registry agent and how it would start here. |
| `max_concurrent` | 64 | Children running at once in the whole session. A turn that would exceed it, in the session or on its model, waits in a queue and starts when a slot frees. |
| `max_total` | 1000 | Children open over the session (closed children do not count). |
| `max_depth` | 3 | How deep delegation goes. The agent the person talks to is at depth 0; a child at `max_depth` may not start children. |
| `max_children` | 32 | Children one agent has open (not closed) at once. |
| `off` | false | Delegation is off: the `agent` tool refuses every start. |
| `review` | `cross-family` | The review an agent's changed code needs before the agent answers: `cross-family`, `any` or `off` (see Review). |
| `frontier` | off | Frontier help: whether the agents may ask an external frontier agent a question (see Frontier help). |

`models`, `max_concurrent`, `max_total` and `review` decide what a session spends, which programs it starts and what checks
its work, so a project's own configuration file sets them only when the project is trusted. The session's budget (`--budget-usd`) caps the whole tree:
once it is spent, no child starts.

The policy is in every agent's shared context, word for word, so an agent knows which models it may choose before it asks.
A request outside the policy is refused with the allowed choices named.

## The agent tool

Every agent has the same `agent` tool. Its actions:

| Action | What it does |
|---|---|
| `spawn` | Starts a child with a name, a kind of work, an allowed model (default: of the models allowed for the work, the one the fewest of the session's children that are not closed run on (the main agent is not counted), the first in the policy's order on a tie, so that children spread over the models; an external agent only when it is all there is; a review that names no model, under the cross-family review rule, runs on the first allowed model in the policy's order of a family that wrote none of the code under review, chosen before this spread, and that model may be an external agent; with no such model, and under review `any`, the spread chooses, and the reviewer may then be of the author's family), an optional standing brief, a prompt and an isolation, or from an agent definition (`definition`: its instructions, its model when allowed, its permissions; see [Extending](EXTENDING.md)). It returns at once; the child works in the background. Before its first turn a `SubagentStart` hook runs and its text joins the prompt. |
| `send` | Gives a finished child another turn. The child keeps its context. With `sync`, a worktree child's tree is first brought up to the parent's current files; files that conflict are left with conflict markers and named in the prompt. |
| `wait` | Blocks until the named children (default: every child working or with an unread report) finish their turns, or with `any`, until one does, and returns their reports. A timeout ends the wait, not the children. |
| `status` | Lists the caller's children: state, model, cost, last activity, merge outcome. |
| `cancel` | Stops a child's turn and everything below it. A queued turn is dropped. |
| `merge` | Merges a worktree child's changes into the caller's directory now (after `manual_merge`, or to retry after a conflict was resolved). |
| `close` | Suspends a child: its turn is cancelled, its connection closed and its worktree kept. It frees its concurrency, open-child and session slots and leaves the live roster. `send` resumes it with its conversation and worktree. Its background jobs (`bash` with `run_in_background`) and what its commands left running end with it. With `discard`, removes the child permanently and removes its worktree; `discard` is refused while the child or any descendant has changes that were never merged: merge them first. |

When a child's turn ends, what its foreground commands left running (a server started with `server &` or
`nohup server &` inside an ordinary command) is ended, so a port it holds is free for the next command; its background jobs
keep running while it is open, for a later turn to read or stop.

An agent may only act on its own children. Before an agent ends its turn with children still working or with reports it
has not read, the harness sends it back once to wait for them or cancel them, up to six times in a run (the reminders of a
missing review count with them). An agent that is not waiting when a child finishes (one whose wait ran out or was interrupted
included) is told so in its next step; the agent the person talks to, when idle in an interactive session, is woken to read the
report.

Each agent's `<live>` tail lists its open children, one line each with kind of work, model and state; the line changes
only when a state does.

## Frontier help

The models a session runs on are often open-weight ones, short of the frontier. With frontier help on, an agent may put one
question at a time to an external frontier agent (Claude Code or Codex, over ACP) with the `agent` tool's `ask` action (`prompt`:
the question; `model`: which agent, default the one asked least) and gets its answer back as the tool result. A question is a
single answer, not a task: it never hands work over, which is where frontier agents cost most.

It is off unless the person turns it on, and while off (or while delegation is off) `ask` is refused: no agent can reach a frontier agent by deciding to. While it is on, each question is put to the session's permissions before the frontier agent starts, as network access of the tool `frontier_ask` (with the agent, the access and the question as its input): bypass and yolo let it through, plan mode refuses it, the other modes ask, and rules may allow or deny it.
`agents.frontier` in the user's own file turns it on for every session (a project's file cannot set any of it), `--frontier`
for one session, and New session and Settings › Agents edit the same. Its fields:

| Field | Default | Meaning |
|---|---|---|
| `enabled` | false | Frontier help on. |
| `agents` | the installed ones of `claude-acp` (needs `claude`) and `codex-acp` (needs `codex`) | ACP registry ids of the agents that may be asked, started as the registry says (see `models`). |
| `access` | `question` | `question`: the frontier agent starts in an empty folder of its own and receives only the text of the question; Sleipnir serves it no file and refuses every tool request it makes. `read`: it works in the asking agent's directory, and Sleipnir allows its read and search requests and serves files of that directory, and refuses every request to change a file or run a command. Either way the frontier agent is a process on this machine with the person's own operating-system permissions, not confined by Sleipnir: the limits hold for what it asks Sleipnir for, and rest on the agent keeping to its ACP requests. Its instructions say so: with `question` it reads, lists and searches nothing on the machine; with `read`, nothing outside its working directory. |
| `max_calls` | 5 | Questions the whole session may ask; past them `ask` is refused. |
| `guidance` | `stuck` | When to ask, in every agent's shared context: a preset or the person's own words. The presets are `stuck` (only when the models hit a wall: repeated failures across models, an error not understood, fixes that do not hold), `architect` (ask for the plan of a large or risky change; the models implement it), `critic` (ask for a critique of a plan or a finished change) and `knowledge` (short questions of how a library or API behaves). |

While it is on, every agent's shared context names the agents, the number of questions, what the frontier agent sees, that a
question must carry only what it needs and never a secret, a key, personal data or a whole file, and when to ask. A question
has at most 16,000 characters (code points) and an answer is kept to 30,000 characters; a frontier agent that runs longer than ten minutes is stopped.
In a session whose commands run in a sandbox, no frontier agent starts, as it would run on the host.

## Splitting, context and research

Every agent shares one role text: work as a coordinator, start one child per part that can proceed on its own, research
before building, and use several model families. The delegation section of the shared context repeats it with the
session's models (each with its family) and caps. A child's first turn carries its assignment: its id, its parent, its kind
of work, its depth and how many levels it may still start, where and how it works, and its parent's brief. The assignment
is kept in the child's notes through compaction.

A child starts **forked** by default: from a copy of its parent's notes, history and conversation up to the call that
started it, so it knows what its parent learned without being told. Every agent's stable layers (constitution and tools,
shared context, role) are the same bytes, so a forked child on its parent's model repeats its parent's prompt up to that
point, and the provider serves it from its cache; a forked child on another model reads the same context at the full
price. `context: "fresh"` starts a child from its assignment alone. Review children start fresh unless told otherwise, so
that a reviewer judges the work rather than the author's reasoning.

`web_search` is available in every session: with no Brave, Tavily or SearXNG configuration it searches through
DuckDuckGo's HTML endpoint, which needs no key (`SLEIPNIR_WEB_SEARCH=off` removes the tool).

## What agents know about each model

When the session starts, each model of the policy is described to the agents that start children, in one line: its price, its
window, whether it sees images and calls tools, and, where the provider publishes them, its benchmark results (GPQA,
IFBench, BFCL tool calling, MRCR long context, Reasoning Gym) and its typical speed. The line is read once, so it does not
change the cached prefix during the session. A provider that reports live capacity (Heimdallm) also has each model's free
request slots shown in the live block of every agent, refreshed every minute, so that a parent spreads children over models
with room. A spawn with `vision: true` (work that needs screenshots, a UI or figures) runs only on a model that is not
reported blind; naming a blind model for it is refused with the models that can see.

## Review

With `review` at `cross-family` (the default), the agent the person talks to may not answer, when it or its children changed
code, until a review child, on a model of a family that wrote none of that code, has finished and its report has been read. The families that wrote it
are the agent's own (for every file it wrote) and those of the children whose work was merged into it. Work that was
reviewed in a child is not reviewed again by its parents.

A review that names no model runs on the first allowed one of a family that wrote none of the code. A reviewer of changed
code works in a copy of it: it runs the code, writes tests and changes what it needs to check the work, and the copy is
thrown away. Nothing a reviewer writes is merged.

The agent fixes what the review finds, or says why a finding does not hold; fixes need no second review, and new work of
the size of what the review saw does. An agent is reminded three times at most, and not once the session's budget is spent
or no more agents may be created: it then says in its answer that the review is missing. When the policy allows no reviewer
of another family (one model, or models of one family), no review is required. `any` requires a reviewer of any family, the
same one included; `off` requires none. A child may have its work
reviewed and is not told to: the review of the whole covers it.

## Isolation

| Isolation | Where the child works | Writes |
|---|---|---|
| `worktree` | A git worktree of its own, made from its parent's current files, uncommitted and untracked ones included. | Merged into the parent's directory when a turn ends well (or on `merge` with `manual_merge`). |
| `shared` | Its parent's directory. | Directly, like its parent's. |
| `readonly` | Its parent's directory. | None: the permission engine holds it to plan mode. |

`auto`, the default, gives `code`, `test` and `docs` work a worktree when the session is in a git repository with a
commit, `plan` and `research` work read-only access, and a reviewer of changed code a copy of it (see Review). Outside a
repository, writing children share their parent's directory. A read-only agent's children are read-only.

### Merging

A merge takes each file the child changed since its base and merges it three ways: the base, the parent's file as it is
now, and the child's. A file the parent did not touch takes the child's version; a file both changed is merged by lines
(`git merge-file`); overlapping changes, a file added on both sides with different content, a deletion against a change,
and binary files both changed are conflicts. With any conflict nothing is written and the conflicting files are reported.
Merges into one directory are serialized, so children that finish together never overwrite each other's merge. Each file
a merge changes in the person's checkout is checkpointed first, so `/rewind` can undo it. A merge never commits: the parent's history is untouched.
Each merged file is recorded as the work of the agents that wrote it, not of the parent the merge is for: the child, and each child of
its whose work was merged into its tree. Changes (by agent), its per-line authorship and the terminal's `/diff` name them, beside the
main agent when it changed the file too; the lines of one merge of a file that several of them changed are given to the one that
wrote it last. A file written by other means than a file tool (a command, an external agent) is the child's.

A merge moves the child's base to what was merged, so a later merge brings only what changed since.

When the session's budget is spent, what the children had written is merged as it is, as one agent's own files would be there.
When the session ends in any other way, work that was never merged stays in the child's worktree, and the child of the
resumed session takes it back.

A child whose part is to write files and that would answer without having changed any is sent back to work once.

### Permissions

A worktree child is confined to its tree: whatever it reads or writes inside the workspace must lie in its own tree. The
session's trees are workspace roots, so writing there never asks as a write outside the workspace would, and the project's
relative rules apply inside each tree as they do in the checkout. Everything else is judged by the session's permission
mode, for every agent alike. An external agent's permission request is put to the same engine as the nearest Sleipnir tool
call (a command as `bash`, an edit as `write`, a read as `read`); an external agent's file requests are served only inside
its own directory.

## The Agent Client Protocol between agents

`internal/acp` speaks ACP v1 (newline-delimited JSON-RPC 2.0), in both directions on one connection.

| Need | ACP |
|---|---|
| Start a child | `initialize`, `session/new` with the child's directory |
| Give it work | `session/prompt`; the answer's `stopReason` ends the turn |
| Follow it | `session/update`: message and thought chunks, tool calls and their updates, usage |
| Stop it | `session/cancel` |
| Decide its permission question | `session/request_permission`, answered by the parent's engine |
| Serve its file requests | `fs/read_text_file`, `fs/write_text_file`, confined to its directory |

A Sleipnir child's answer carries its report (`_meta["sleipnir/report"]`), its cost and its error, if any. An external
agent's report is the text it streamed after its last tool call.

## Narration

Agents are asked for short progress updates: a line on what they are about to do before a larger piece of work, and a
note when a finding changes the plan. They are not asked to write out their reasoning or to narrate every tool call; a
reasoning model keeps that in its reasoning, and the harness never reminds an agent to talk. Older releases put a
reminder in the tool result after four silent responses (`agent.narrate`); a log that holds one is read without it.

## Events

| Event | Data |
|---|---|
| `agent.spawn` | id, parent, name, work, model, depth, isolation, external, brief, prompt, manual_merge, definition, fork |
| `agent.state` | id, state (`queued`, `running`, `idle`, `failed`, `cancelled`, `closed`), turn, stop, report, cost_usd, error; restored for a child a resumed session brought back |
| `agent.worktree` | id, dir, base; kept when a worktree that holds unmerged work outlives the session |
| `agent.ask` | id (the agent that asked), frontier; a question to a frontier agent was spent, counted again by a resumed session against its limit |
| `agent.merge` | id, applied, conflicts, into, and base_error when the merged state could not be recorded for a resumed session; or error |
| `agent.narrate` | the reminder, written by older releases only |

A child's own requests, responses and tool calls are logged under its id like any agent's.

## Limits

* A resumed session restores its children in the state they ended in, with their reports; closed children are restored closed and can still be resumed with `send`, while discarded children are not resumable. Each continues its conversation on
  its next turn. A child that was queued or running when the session stopped comes back cancelled, and a worktree child
  whose worktree is gone gets a new one from its parent's current files. New children never reuse an earlier id.
* An external agent's tools are its own: Sleipnir sees the permission requests and file requests it makes through the
  client, not the commands it runs by itself.
* A merge is per file and per line. A child's change that is correct alone and wrong together with another child's (two
  functions of the same name in different files) merges cleanly; the parent verifies the merged result.
