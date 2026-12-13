# Prompt and cache design

Sleipnir controls prompt content and request structure. The provider controls
cache writes, placement, retention, and reads. Shared bytes make reuse possible;
they do not guarantee it.

## Layers

| Layer | Content | Change policy |
|---|---|---|
| G0 | Constitution and universal tool list | Session configuration |
| G1 | Project map and instruction files | Shared epoch |
| G2 | Role instructions, the same bytes for every agent (a child's assignment comes in its first turn) | Role epoch |
| G3 | Private notes | Compaction |
| G4 | Summary spine | Compaction |
| G5 | Conversation and tool results | Append between rebases |
| G6 | Live tail: the agent's plan and its open children | Route-dependent |

Stable layers come first. All agents send the same tool list; permissions apply
at execution time. The tool list is fixed for a session by its plugin set
(docs/PLUGINS.md): a tool plugin that is off leaves its tools out for every
agent alike, and a change waits for the session to start again, so the list never
changes under a running cache. Every stable layer is sent on every request and, once
cached, read at the cached-input price: the constitution carries the full
working guidance once for every agent, while shared context stays focused on
what differs by project.

## Rendering

`internal/kv.Render` produces the constitution, pinned context, thread, and
live notices. The provider adapter turns this into the final API payload.

Text identity is insufficient when a provider caches only at particular
boundaries. A message ending can be lost by extending or shortening a message,
even if most of its text remains unchanged.

### Live notices

- `HotInline` appends a temporary tail after persistent context. Use it only
  where the cache can reuse shorter prefixes and reasoning bindings permit it.
- `HotPersist` writes changed notices into history. Earlier notices stay
  unchanged until compaction. The update interval limits context growth.
- `HotTurnScoped` uses persistent system messages with provider-supported
  turn scope.

Responses routes select `HotPersist`. Removing a temporary user message on the
next request can remove the implicit cache boundary that was just written.
The integration test in `internal/agent/responses_cache_test.go` compares actual
Responses input items across a tool loop.

[OpenAI cache semantics](https://developers.openai.com/api/docs/guides/prompt-caching)
describe message-boundary lookup on supported models. Feature availability
must still be checked on the selected account and endpoint.

## Explicit cache markers

The marker planner uses provider capabilities: minimum prefix length, marker
count, lookback, and supported lifetimes. Anthropic-style routes can place
markers after stable layers and at a rolling thread boundary.

Automatic caching is not interchangeable with explicit-marker caching.
A mock that stores every token prefix cannot validate an API that writes only
at message endings. Cache expectations and hit estimates must reflect those
differences.

## Compaction

The planner chooses whether and when to replace old context: from the share of
each model's window set by `cache.compact_at_percent` (a quarter by default),
forced halfway from there to 95% of it. A compactor proposes a patch;
deterministic validation protects user instructions, tool pairs, and retained
history. Mechanical masking provides a fallback.

The compactor is given a budget, half of the planner's soft limit for the
agent's model, and decides what to keep by what the work in progress depends
on rather than by age: the task's statement and criteria, the files being
edited, the material the current output is built from (a file being
documented, a spec being implemented), unresolved errors. Its brief lists each
foldable unit with its size, how much keeping from it would keep, the
references of its large tool results and the reads made stale by a later edit
or read of the same file. Besides `keep_from`, the folded turns' spine lines
and the notes, a patch names results in the kept region to `mask` (replaced by
a placeholder that `recall` restores) and results to `keep`, which stay
verbatim where the harness would otherwise mask old bulky results by age. The
mechanical fallback keeps the same budget, never more than half the thread.

A patch also carries a `summary`, two to four plain sentences on what the folded turns did, where the work stands and what comes
next. The harness keeps it in the notes section `progress` (escaped like any text a model wrote, at most 900 characters), which the
next summary replaces and a compactor's note ops cannot write, and the chat shows it under the compaction's line. Since an agent is
compacted every so often, these summaries are the account of the work that agents were once asked to write between tool calls.

**Agent requests.** Each agent can call `compact` with no arguments to request a fold of its own history once per run.
The tool is always visible. It can decline if compaction is disabled, a compactor is busy or too little history can
be folded. A successful call queues a request but does not guarantee a fold. Sleipnir handles it at the next step
boundary, after recording the entire batch of tool results. Automatic overflow protection still takes priority.
When the meter shows a break-even estimate, compare it with the number of cached requests likely to follow. A short
task may end before the savings cover the compactor call and cache rewrite.

**Step folds.** An agent working through a plan also compacts at its own milestones. When a tool batch marks a plan step done and the
step's work is checked (the last test command after the last code edit passed, or the run changed no code), the next boundary starts
a compaction whose brief names the step and asks for its turns to fold into two to four spine lines. It commits at the next boundary
whenever it shrinks the prompt, the rewrite included: by the time a cheaper moment comes, the next step has grown on top of it. A
step fold moves a compaction that is coming anyway to the step's end rather than adding one: a step is folded only once the thread
has reached half the planner's soft limit for the model (at least 4,000 tokens), since a thread far from its limit never pays for a
compactor call and a rewrite. A step marked done without that check, or before that point, is not folded (a `compact.plan` event with
`"decision":"step"` says why). What the person typed stays pinned in the notes and the plan and goal are layers of their own, so a
fold loses neither. The commit event carries `step`, and both chats show "step done: …" on the fold's line.

The harness keeps a ledger of reads in the notes (section `reads`): every file the folded turns read with the `read` tool and every
page they fetched with `web_fetch`, once each, with the turn that holds what its newest read returned and the number of lines; a
failed read is not listed. An entry ends with the target, so any name reads back whole; a target longer than 160 characters is cut
and ends in a short digest of the whole name. Its head line says that the text is in the archive and how to recall it. A compactor's patch cannot write the section,
and it outlives every compaction, so an agent working through a long list knows what it has read and recalls it instead of
reading it again. It is bounded (`MaxReadsTokens`, 3,000 by default): past it the oldest entries collapse into one line that
counts them.

Committing a patch changes private prefix bytes and can require a cache rewrite.
The archive and `recall` retain older conversation content. Compaction can reduce
total input even when the immediate hit rate falls.

Compaction, shared-context updates, and reasoning-binding recovery are declared
rebases. Bound reasoning is removed atomically with incompatible history changes.

Automatic model compaction runs in the background by default. With
`cache.compaction_mode: "blocking"`, each agent waits for its compactor and
considers the resulting patch before its next request. The same thresholds,
commit policy, protected context, timeout, and mechanical fallback apply.
Other agents still run concurrently. This can avoid sending the same long
history to a cold slot while its warm slot is occupied by the compactor, at
the cost of waiting for that compaction. It does not pin a server slot or
guarantee reuse between different agents.

## Images

Many endpoints accept one or two images in a prompt and fail past that (too many
images, too many image tokens, a gateway that times out encoding every picture
of a long history on every request). An image is therefore attached to a request
only while it is needed: from the turn that brings it (a picture a person
attached, a screenshot a tool returned) for the rest of the run that received
it, and only the newest `cache.attached_images` of those (default 1; `-1` attaches
none). Every other image is retired: its block in the thread is replaced by a
text block with a description of it, durably, as a declared rebase like a
compaction commit (thinking bound to the old bytes is stripped on routes that
replay it). The event log keeps the image, so both interfaces still show it.

The description is asked for as soon as the image enters the thread, in a side
request that carries only that image, the context it came with (the person's
words, or the tool call that returned it) and an instruction to transcribe its
text and describe what matters; it is usually ready when the image retires. A
turn with more images than can be attached is thereby split: each extra image is
described in its own request, one image per request, and the conversation request
carries the descriptions and the newest image. The `vision` role
(`models.roles.vision`, `--role-model vision=M`) names the model that writes the
descriptions, so an agent whose model cannot see still works from pictures;
without it each agent's own model describes. `cache.describe_images: false`
retires images to a short placeholder and sends no description request.

A request the endpoint refuses for its images (an error that names images,
vision or the image part) is sent again once with every image described, and the
agent attaches no image from then on. Before an image is sent, a blob reference
is turned into a data URL, scaled down when its long side is over 1568 pixels or
it is larger than about 3.7 MB (PNG stays PNG, other formats become JPEG; WebP is
sent as it is). Chat Completions and Responses carry tool results as text, so an
image a tool returned follows the results in the user message of the same turn,
introduced by the call it came from.

The rewrite changes the bytes from the retired image on, so the cache misses
from there once; with one image attached, that is the span since the previous
image. Retiring every image of an earlier run at the start of the next one
costs the same as one more retirement.

## Concurrent requests

Concurrent requests are not held back until a shared prefix is warm: child
agents started together each send their first request at once, and each may
pay a cold prefill. A forked child on its parent's model repeats a prefix its
parent has already written, so it usually reads it. `sleipnir sim` models a
warm gate as a policy, to price what holding back would save. Independent
server slots or replicas may each need a cold prefill; warming one does not
ensure the next concurrent request reaches that cache.

Cache keys group related requests. They use the whole session identity and a
stable shared-prefix hash. Providers may use them as routing hints; they do not
pin requests to a machine. Shards distribute requests across key groups.

The Responses adapter sends the same key in `prompt_cache_key` and the
`session-id` header, matching the session routing mechanism in
[OpenAI's client](https://github.com/openai/codex/blob/main/codex-rs/codex-api/src/requests/headers.rs).
Sending only the body field is insufficient to establish session affinity on
every Responses route.

Agents share only the context before their first difference. Every agent has the same
role layer, so private notes, model choice and provider serialization are what limit
reuse. A forked child (the default for every kind of work but review) starts from a copy
of its parent's notes, spine and thread: on the parent's model its first request reads
the parent's cached prefix, and its assignment follows it. Its recall reaches the turns
it inherited. A fresh child starts from the shared layers and its assignment.

## Accounting and diagnostics

Usage separates ordinary input, cache reads, cache writes, and output. Cache-hit
ratio is:

```text
cache_read_tokens / total_input_tokens
```

Aggregate counts before computing the session ratio; do not average percentages
from differently sized requests. Cache writes are part of total input, not
additional input tokens.

The guard compares internal prompt blocks and reports undeclared changes. Its
expected reads are estimates, not measured server behavior. A low-hit event
without internal drift leaves several possible causes: API serialization,
missing boundaries, eviction, routing, or unsupported cache behavior.

For message-boundary routes, the guard only estimates reuse of a complete
eligible ending from the previous request. It does not assume every logical
layer has an implicit server entry. Explicit-marker and token-prefix routes
retain their own partial-prefix calculations.

Only provider-reported cached tokens count as observed hits. Unknown prices
must not be presented as evidence that work was free. Subscription allowances
are separate from API-dollar estimates.

## Validation

Check stable request fields, complete message boundaries, reasoning replay,
tool-result order, and the selected provider profile. Compare sequential
requests before increasing concurrency. Test cancellation, compaction, resume,
and child-agent fan-out separately.

`sleipnir sim` models synthetic workloads. Its assumptions and cost tables are
in [Cache economics](CACHE-ECONOMICS.md). Use [Validation](VALIDATION.md) for real
endpoints and [Benchmarks](BENCHMARKS.md) for task comparisons. Neither internal
hash agreement nor a mock hit rate proves real savings.
