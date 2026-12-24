# Terminal interface

## Chat

Run `sleipnir` or `sleipnir chat` in a terminal. Conversation output goes to
scrollback; the input, current activity, approval prompt, and key hints occupy
the live region. `--plain` selects the line-oriented interface.

A turn ends on a line that says how long it ran, the tool calls every agent of the session made meanwhile (none is not said) and
what the session has spent (`── 12s · 6 tool calls · $0.08`); the web page ends a turn on the same line.

The model can stream text while input is edited. Ordinary messages submitted
during a turn queue for the next turn. Inspection commands such as `/cost`
answer during work.

## Goals and interruption

In interactive terminal chat and on the web, `/loop TEXT` repeats a task until
you stop it. For example, `/loop improve search and test each change` starts a
new cycle after each successful turn, including after GitHub delivery. You can
also start a message with `loop forever: ` followed by the task. There is no
completion judge or continuation limit. Each cycle can spend more of your
session budget and uses the current permissions and delivery settings.

Use `/loop` to continue the current task or convert a standing goal. Esc or
`/loop pause` pauses work. `/loop resume` continues it. `/loop stop` clears
the loop and its plan. A restarted chat restores the loop paused. A spent
budget or a failed turn after retries also pauses it.

`/goal TEXT` starts a standing goal. The completion judge checks evidence after
each turn and can request another pass. It searches the durable session log for
the tool evidence of every agent across earlier turns and compaction. Results are
paged newest first, including full stored tool outputs, so the latest run of a
check is found before older ones and missing evidence in the current
conversation does not by itself require repeating completed work. Inspection is
read-only, supports batched record reads, and is bounded by the session budget,
model context budget and 24 retrieval requests per judgment; an exhausted
inspection limit pauses the goal without certifying completion. A judge answer
that is neither an evidence request nor a verdict is asked for again, twice at
most; a third pauses the goal. `/goal` shows its state and plan. An update that omits or renames an open step
leaves the previous plan intact. Omitted finished steps stay at the front. When the agent tries to finish with
open steps, Sleipnir asks it to continue up to three times within the run's step limit. A `Blocked:` report
after a reminder, exhausted reminders or a final answer at the limit leaves the run incomplete if work is still open.
After the reminder limit, an active standing goal still gets its normal judgment or loop continuation.
The person empties the plan with `/goal clear-plan` (the web plan's *Clear the plan*, which
asks first); `/goal clear` drops the goal and its plan.

The judge runs on the session's model unless the `judge` role names one
(`--role-model judge=provider/model`, `models.roles.judge`, or `/roles
judge=provider/model`). With a judge model of its own, a "done" is checked a
second time on the session's model before the goal is met: when that judgment
disagrees, the agent is sent on with what it found missing. Only "done" is
checked twice, so the second judgment costs a request at most once per claimed
completion.

Standing goals keep a lesson memory (the Lesson memory plugin, on by default).
A goal's first message carries up to five lessons from earlier goals that bear
on its objective, and when the goal is met or given up on, the lessons it was
shown are credited or debited and up to three new ones are distilled from the
judge's verdicts, with any credential in them withheld, and saved in
`~/.sleipnir/lessons.json`. Lessons are found by the content words they share
with the objective, rare words counting most; when the `embedder` role names an
embeddings model (`models.roles.embedder` or `--role-model
embedder=provider/model`, any OpenAI-compatible `/embeddings` endpoint) they
are found by meaning as well, and a lesson's relevance is the higher of the two.
Lessons are ranked by relevance and by how often they helped; ones that keep
failing are dropped. The model that distills a goal's lessons is shown the
earlier lessons the goal was shown and the others closest to its objective
(eight at most); when the outcome shows one of them wrong or outdated, the new
lesson that corrects it replaces it, and keeps its text, which the Memory page
shows struck through under the new lesson. Only a lesson the model was shown
can be replaced. An optional `reranker` role (a `/rerank` endpoint) orders
the closest twelve before five are shown. No model is built in: both are
whatever you name. A session started with `--no-memory` keeps no lessons.

Escape or Ctrl+C during a turn cancels it. `/goal pause` and `/goal clear`
interrupt first, then update goal state after the running turn has stopped.
`/goal resume` continues a paused goal. `/exit` cancels active work and exits.

## Panels

- Ctrl+G or `/agents` opens the Agents page: the tree of the session's agents,
  each with its state, kind of work, model and cost. Ctrl+G returns to chat.
- Ctrl+T or `/stats` opens live token usage, cache reads, estimated cost, and
  the current prompt layers. Escape or Ctrl+T returns to chat. Up/Down and
  Page Up/Page Down scroll the panel.
- `/browser` describes the session's browser: its tabs, which agent drives each, and the newest screenshot,
  saved to a file to open; `/browser point X Y [W H] NOTE` shows the main agent a spot of the page
  ([Browser](BROWSER.md)).
- `sleipnir watch` follows a session in a separate terminal.
- `sleipnir replay` reads recorded events. It is not a live model run.

Panels read the event log and do not append stale snapshots to conversation
scrollback. Approval prompts take precedence over panels.

## Approval prompts

Prompts identify the requesting agent, operation, and scope. Paths are shown
relative to the project; a child that works in a worktree of its own asks about
its copy of the project, which the prompt names (`orders/list.go  (wr-2's
copy)`, `in wr-2's copy`) instead of the worktree's own path. Approval choices
distinguish one operation from remembered rules and recognized project
build/test commands. Input typed before a prompt becomes active must not approve it.

Long operations must remain inspectable before approval. A tool's displayed
duration is the time it worked: the time its questions waited for an answer,
in line behind another agent's question included, is left out (the agent
measures it, and `tool.result` carries it as `waited_ms`).

## Rendering requirements

- Check at 80 columns, in short windows, and after resize.
- Preserve readable highlights in color and monochrome modes.
- Sanitize untrusted terminal text.
- Keep focus, cursor position, and queued input visible.
- Respect `NO_COLOR`, `REDUCE_MOTION`, `SLEIPNIR_ANIM=0`, and `--no-anim`.
- Report child agents at work separately from the limits of the agent tree.
- Show observations as observations: cache estimates and unknown prices need
  appropriate labels.

## Verification

Terminal tests run the program against scripted sessions and inspect an emulator.
Visual changes also require a real-terminal capture and image inspection.
See [Building](BUILDING.md).

Committed recordings are fixtures with specific provenance.
[Gallery](GALLERY.md) identifies scripted and real-model recordings; they are
not a guarantee that the current interface or performance matches a capture.

## Web interface

`sleipnir web` serves the same sessions in a browser. The first line it prints is the address to open (see
[Command-line reference](CLI.md)); opening it signs the browser in and replaces the address with a clean one. A tab that
has no session, or whose session has ended (24 hours without use, logout, or a rotation of the token), shows a short page that says to
open the address again; nothing is shown from the session until then.

Its sessions work in `--cwd`, else in the folder it was started in when that is in a git project, else in the default workspace,
`workspace` in the state directory (`~/.sleipnir/workspace`), a git repository made with an empty first commit on first use. What
the agents write there is listed in Files and Changes and checkpointed, as in any project, and the state directory's write
protection does not reach into it (its own `.sleipnir` folder stays protected). Chosen this way, its sessions start trusted
(`--trust-project`) while it is the repository Sleipnir made there (its history starts with Sleipnir's empty first commit);
a repository put there otherwise (a clone), and the same folder named with `--cwd`, are trusted as any project is (`--trust-project`, or the person's earlier trust of its unchanged files). It is made once the address is
bound, so a run that cannot listen leaves nothing behind.

- The page follows a session through an event stream. When the connection drops, the browser reconnects and the server
  replays what was missed from its recent history; when the browser has been away longer than that history reaches, or the
  server restarted, the page is told and fetches the current state instead of guessing.
- A client that cannot keep up with the stream loses progress updates first, then ordinary events, and is told that it
  did. Questions and state changes are never dropped: a client that cannot hold them is disconnected and reconnects.
- Actions that raise privilege (a permissive mode, trusting a project, approving a tool server, adding a schedule,
  updating, saving a key) take a second step: the page asks for a single-use confirmation that is valid for one minute and
  for that action only. The server decides what a request raises from the settings that would take effect (a dangerous mode,
  allow rules the session does not have, a verify command, a project's own files, the removal of a deny or ask rule); the page
  lists those reasons, with the request (method and path) and the scope it confirms, and asks before it sends the request
  again. Every reason is in view at once: the rules of the tests preset are one line (`allow the tests preset: build and test
  commands of go, cargo, npm… (N rules) ▸ show`), and any other list of more than six rules is one line with its count; each
  comes after the other reasons and opens to its rules on a click. Outside the New session dialog, a dangerous mode is confirmed by typing its name; in that dialog, choosing the mode is
  the confirmation. A confirmation covers what was shown: when an approved tool server's entry changed after its card was read,
  nothing is confirmed, and the card shows the entry as it is now for a new approval.
- Names in a session log (agents, tasks, questions) are shown only when they are plain words (letters, digits, `.`, `_`, `:`
  and `-`, at most 64); any other name is shown as `invalid-id`.
- The page sends no request to any other origin; the server's Content-Security-Policy would block it.

### The layout

The page is laid out as a chat application: the sessions on the left, the conversation in the middle, and a side panel on the
right that opens when it is wanted.

![The conversation, light theme](media/web/chat-light.png)

- **The sidebar** lists the sessions this server runs (its state as a coloured dot: running, needs you, done, ready; a pin for a
  pinned session; `⚠` for one in bypass or yolo mode), then the recent recorded sessions, which open read-only to replay or resume (a session in which nothing was asked and no turn ran is not
  listed, as `sleipnir sessions` leaves it out).
  `New session`, `Search` (the command palette) and `Resume…` are at its top; `Needs you`, the spend of every session when there are
  several (each dollar once: a fork's own figure includes what its source spent before the fork, and the sum leaves that part out of
  the fork while the source runs on the page, or the session a conversation rewind of the source goes on in (a rewind's origin line
  names the session it continues); only once the source is closed does the fork count all it has, and a rewind of the source to before
  the fork's point leaves the spend between the two points uncounted), `Settings & tools` and the connection are at its foot. The sidebar folds away (its button, or the one in the header).
- **The header** names the session and its goal (a click opens the goal and its plan), says how many child agents are at work (a
  click opens the Agents panel), `bypass` or `yolo` when the session asks nothing, what the session spent against its budget (a click or a tap opens its cost, tokens, cache hit and
  the saving the cache made, with the Budget and Cache pages a step away), the session menu (`⋯`: rename, pin, stop the run, start
  it again, close) and the side panel's button.
- **The conversation** shows what the person writes (on the right), what the main agent says (Markdown, typed as it streams; a
  finished message and each of its code blocks have a `Copy` button, the message's copying it as it was written; a model's reasoning
  is one faint folded line, `Thinking… 40 words` while it streams and `Thought` after, that opens to the reasoning), the
  steps of its work and its child agents as cards. Steps that follow one another between two messages (tool calls, the files it
  writes, the lines about its children's ends and merges) are one collapsed line that says how many there are and which tools ran
  (`› 6 steps  Read 3 · Edit 2 · Bash`), and which children the lines are about (`21 updates of 12 child agents: search-1, audit-1,
  gateway-1 and 9 more`); a click opens it, a single step keeps its own row, and `/verbose` opens every line the person did not close.
  Every child's start, end and merge has its line, however many work at once; only the harness's other notices are held to a rate
  limit, and the line that counts the ones held back (`380 more notices`) opens to list them. A tool row shows one line of the
  call; its `⤢` (or a click on the row, when the row does not open a file) opens the whole call read from the session's log, with
  the whole command, the whole output and the arguments as JSON, each with a Copy button. A row that names a file opens it in
  Changes; an Edit or Write row also has `diff ▾`, which opens that call's change under the row, in the conversation (an edit's
  lines before and after, each of its edits, a patch's lines, a write's content), with a link to the whole file. A call that
  returned pictures (an image an agent read, a browser screenshot) keeps its own row, out of the collapsed steps, with the pictures
  under it as the tool returned them, each opening at full size; they stay on the page after the model is given their description
  in their place. A conversation opens on its last 100 rows; scrolling up to its top (or `Show 100 earlier` there) draws the 100
  before them, where they were, as long as the page holds them (the newest 4,000 events of a resumed session's history; Replay of
  the recorded session has all of it). A conversation that follows its end keeps its last 220 rows.
- **Under the conversation** come, when they apply: the goal plan (its steps weighed by their estimates, the step in hand drawn as an
  outline, with the judge's verdict and, opened, *Clear the plan*) and the notices of the session's start, each one collapsed line; a question that waits for an
  answer (what the agent wants, its scope and the reason it asks under a label column, then its answers as full-width rows, the first
  one filled, and the rule answer 2 would remember); what runs now (`Working · 2 child agents at work`, with `Stop all` and
  `Interrupt`); and the message box. The message box queues a line while a turn runs (each
  queued line has `Send now`, `Edit` and `×`), takes images (attached, pasted or dropped), shows text pasted in five lines or more as
  a chip (`[pasted text #1 +20 lines]`; the message sent and the conversation have the text itself, a message of more than 12 lines
  folded there with `Show all`), completes commands after `/` and paths
  after `@`, and has the permission mode as a dropdown (`default`, `accept-edits`, `plan`; the dangerous modes are set by typing
  their name in a dialog, never by a click) and the two GitHub switches of the next message (`Auto-fix CI`, `Auto-merge`), toggle
  chips that show `+` off and `✓` on; they are off, with `Needs full GitHub access` beside them, while the session's GitHub access is not
  `Full` (`--git github`). Under it the status line says what the main agent does and the tokens of the session
  (`tokens 270.3k in (77% cached) · 1.0k out`: the share of the prompt the cache served), with a chip for the background jobs, and
  the model. With several sessions the sidebar's foot says what they spent together against the sum of their budgets.

The theme follows the system's light or dark setting unless Settings › Appearance sets one.

![The conversation, dark theme](media/web/chat-dark.png)

### Visuals in an answer

An agent's answer is Markdown, and the page draws more than its text. A fenced block of one of these languages is drawn in a card
instead of shown as code, in the conversation, the agent drawer and the Workspace's Markdown preview:

| Block | Drawn as |
|---|---|
| `chart` | A chart from JSON: `{"type": "bar" \| "line" \| "area" \| "pie" \| "donut" \| "scatter", "title", "x": [labels], "series": [{"name", "data"}], "unit", "stacked", "y": {"min", "max", "label"}, "x_label"}`; scatter data are `[x, y]` pairs. Drawn in the page's colours, with the value under the pointer, the data to copy as CSV, and a download as SVG; a chart of several series has a legend that hides one. A pie or donut has one series, its slices named by `x`. At most 8 series of 1000 points. |
| `svg` | A picture. It is rebuilt from an allow-list of drawing elements and attributes: scripts, event attributes, style elements, classes, links and references outside the picture are dropped, and its ids are made its own, so it is styled by attributes and inline style. Colours may name the page's (`var(--fg)`, `var(--accent)`, `var(--v1)` to `var(--v8)`), so the picture follows the theme. At most 300 KB. |
| `widget` | An interactive view: one HTML page with inline style and script, run in the widget frame (`GET /api/preview/widget`), a sandboxed document of an opaque origin that loads nothing and connects nowhere. It gets the page's colours as CSS variables and a base style for its controls, and grows to its content's height. `sleipnir.ask(text)` puts text in the message box without sending it. A view starts once its message is complete, and starts afresh when the conversation is drawn again. At most 400 KB. |
| `mermaid` | A diagram, drawn by the diagram frame. |

A chart's card has Source (what the agent wrote), Copy CSV, Download and Expand; a picture's Source, Download and Expand; a
diagram's Source, Copy and Expand; an interactive view's Source and Copy. A block that cannot be drawn says why, shows its source,
and has Copy. A block whose fence is still open while the message streams shows what is coming instead of half its source (a
message that ended with a fence open shows it as written), and a chart or picture drawn for the first time plays a short entrance
(none when the system asks for reduced motion). A Markdown table sorts by a column when its heading is clicked and copies as
tab-separated text. A quote whose first line is `[!NOTE]`, `[!TIP]`, `[!IMPORTANT]`, `[!WARNING]` or `[!CAUTION]` is a callout. The
terminal shows these blocks as their source.

### Agents

The person talks to the main agent. Any agent can start child agents with its agent tool, within the session's delegation policy;
a child may start children of its own. A child is observed, never steered: its card has nothing to type into, and what the person
wants a child to do goes to the main agent.

Each child of the main agent is a card in the conversation, where it was started. The card names the child (by its id, `wr-2`, when
another child has the same name, as its questions and the terminal call it), its kind of work
(`plan`, `code`, `test`, `review`, `research`, `docs`) and its model, says what it is now (queued, running, needs your answer, done,
failed, cancelled, closed) with a mark (a spinner while it runs, a check, a cross; a state that needs the person, needs your answer or
failed, is also a pill, and a waiting card is tinted), shows its last line while it runs (its streamed
words, else what its state says it does) and its report or error when it ends, and what it cost itself and, when its children cost
something, what it and every agent below it cost together (`$0.0038 · $0.02 with children`), as the terminal's Agents page says it. A click opens
the child in a pane of its own, in place of the conversation and its message box: its head, the way back up through its parents
(`Main agent › cat › tests`, each a link), what its parent told it (its task and its role), its own transcript (its words and its tool
calls, the steps folded as in the conversation), kept to its end while it runs, its children's cards (where it started them; a click
opens a child's own pane), its report or its error, how its worktree was merged into its parent's directory (the files merged,
each of which opens in Changes, or the conflicts left to resolve) and where it works. The pane has nothing to type into; a question a child asks is
still answered under it. `Conversation` (or `Esc`) goes back to the conversation where it was left.

Four or more children side by side that are simply at work or queued are one row (`12 working · 3 queued`) that opens, in the
conversation and in the Agents tab; a child that needs an answer, failed or ended stays in view.

![A child in its own pane, with its own children's cards in it](media/web/agent-pane.png)

The side panel's **Agents** tab (`ctrl+g`, `/agents`, the header's count) lists the whole tree: the main agent, then every child in
the order it started, indented by its depth, each with its state, kind of work, model, cost and last line. A click on a child opens
its pane, and the row of the child shown is marked; the main agent's row is the conversation.

![The Agents tab of the side panel](media/web/panel-agents.png)

Settings › Agents edits the delegation policy a new session starts with (the `agents` section of the user's configuration): the
models child agents may run on, in order of preference, each for some kinds of work and with its own limit of agents at once; the
limits of the tree (children at once, in all, how deep, how many per agent; empty is the built-in default); delegation off; the
review mode (`agents.review`, `--review`: `cross-family`, the default, has code an agent changed reviewed by a child on a model of
another family before it answers; `any` takes any child; `off` none); each model's family (who made it, which a cross-family review
compares; empty: read from the reference); and
external agents that speak the Agent Client Protocol: `Choose from the ACP registry…` lists the agents of the public registry (as
`sleipnir acp list` does), the installed ones first, then those that run through npx or uvx, then those that need installing and how,
and adds one as `acp:ID`; `Add by its command` takes any other. Saving a new external agent asks for a confirmation that names what it
runs. The page says which file and which layer each value comes from, which settings of an
untrusted project are ignored, and the policy the running session has; the form can be staged for the session's next start. The New
session dialog has the same choice for one session: `My settings`, `Custom` (children at once, depth, models by kind of work, for this
session only, with its review mode, which the dialog's command line carries as `--review`) or `None` (no child agents).

![Settings › Agents](media/web/settings-agents.png)

### The side panel

The side panel has five tabs: **Agents** (above), **Changes** (the files the agents changed, by agent or flat, with the diff, its
per-line authorship and hunk revert), **Files** (the project as of any checkpoint, with a preview of images, Markdown, diagrams and
tables), **Checkpoints** (diff and restore, with a preview and a confirmation) and **Browser** (below). The time-travel scrubber shows any checkpoint.
In a narrow panel the list and the file take turns; the panel's `<>` widens it so that they sit side by side. Its left edge resizes
it to any width that leaves the conversation 440 px (a drag, or the arrow keys on the focused edge, 24 px a press); the width is kept
for this browser, and a double-click on the edge gives the default back. A click on a line
number of a diff or of a whole file comments that line; while comments wait, `Send N comments` puts them in the message box, each as
`path:line`, the line and the comment, for the person to read and send.

![Changes in the widened side panel](media/web/panel-changes.png)

### The browser

The side panel's **Browser** tab (`/browser`) shows the session's browser live ([Browser](BROWSER.md)): the page an agent works on,
its picture fetched again every second and a half while the tab is shown, its address and title, the agent that drives it with its
last action, and its size; chips switch between tabs when there are several. The address bar opens a page, and back, forward and
reload act on the shown tab, as the person. A click on the picture marks a spot, a drag a box (or `write about the whole page`);
the note under it says what is wrong, and `Send to the agent` (or Ctrl+Enter) sends the main agent a message with the page, the
element there and a crop of the picture with the spot marked in red. Esc or `Cancel` drops the pointing. Before any page, the tab
says that the agents open pages with their browser tool; with the plugin off, that it is off.

![The Browser tab, widened, with a box drawn around a button and the note for the agent](media/web/panel-browser.png)

### Settings: this session and every session

The `Settings & tools` menu opens with the split between scopes: `This session's settings` (the model, budget and permissions of the
open session only) and `Settings for every session` (saved in the user's configuration file). In Settings, the pages stand in three
groups, and the head of every page says which it changes: **This session only** (Models, Budget, Agents & running, Permissions & trust; the
`Default` buttons of Models are the exception and say the file they write), **Every session** with the file it writes (Defaults,
Agents, Connections, Skills & extensions, Configuration), or **This browser only** (Appearance). `Defaults` holds what a new session
starts with: the model (`models.default`), the permission mode (`permissions.mode`: any mode, each described in plain words; bypass
and yolo are kept once the person confirms them, the page says what they still guard, and a session started in the kept mode asks no
further confirmation) and GitHub access (`permissions.git`); New session starts from them, and a running session keeps what it runs with,
also when it starts again. A change to the open session's own settings on these pages (its GitHub access on Permissions & trust, a model, its delegation
policy and the caps of its agent tree on Agents & running, `Start without tool servers`, `Use this project’s own files`, a tool server approved or revoked) applies at once: it is saved for
the session (`PATCH .../launch`) and the session starts again with its conversation and goes on with its work, as a model switch does. Agents & running also changes how the open session runs, saved for the session the same way (only what changed) and applied at once: the compaction share (`--compact-at`), the global memory (`--no-memory`), the sandbox of its commands (`--sandbox`, `--sandbox-network`) and frontier help (`--frontier`, `--frontier-access`, `--frontier-calls`); the terminal does the same with `/restart` and those flags. The Agents page
warns when the review mode is cross-family and no model of another family is listed, as the New session dialog does. The page that
lists every sleipnir command is `Commands`; the agents' own tools are under Plugins. The list of every live and recorded session is reached from the
sidebar's `All sessions…`, which is always there. A session row in the sidebar names its folder (with the folder above it when two
sessions work in folders of the same name). In the session menu, `Stop the run…` and `Close this session…` stand apart from
`Rename…`, below a rule.

### Rewind and fork

Under each message the person sent are two small buttons, `Rewind` and `Fork`, always there and always in the same place; the
message's right-click menu names them too.
`Rewind` offers three choices: `Code and conversation`, `Conversation only` and `Code only`. The code goes back by restoring the first
checkpoint taken after the message, through the same preview, confirmation and safety checkpoint as the Checkpoints tab. Files the
agents made after the message are removed, those their shell commands made included (not what a background job makes later, nor
dependencies and build output); files others made stay. A file a command moved goes back where it was; what only a command overwrote
or deleted is not brought back. Nothing is removed or overwritten that is not saved first: a file too large to save, or one a command
made that may hold older content (a copy, an archive, a file moved in from elsewhere), is left as it is and named with the reason. The dialog opens at once and fills in its plan, and a file that cannot
be put back (an existing file changed after the agents' last write) is named with the reason, with no restore offered. A choice
that needs it is disabled when no file changed since. The conversation goes back by starting the session again on a copy of its log
up to the message: the main agent continues from where it stood before it (before the first message, the chat starts empty), and
the message is put back in the message box to change and send again. The conversation it leaves stays recorded, so `Resume…`
reaches it. The checkpoints go with it, so the undo of the restore and a rewind to an earlier message work there as before, and so do
the permissions as they are now: a rule taken back stays away and a denial holds. `Fork` opens a new session that continues from just before the message, in the same folder and with the same flags, with the message in
its box, and this one runs on. Where the conversation goes on, a line says what it is a fork or a rewind of. In a replay either action takes the view live first. In the terminal `/rewind` opens a menu of the person's
messages, newest first, and then of what goes back (`/rewind N both`, `conversation` or `code`); a checkpoint's id restores its
files only. It lists every file it would change first: `/rewind yes` does it, and `/rewind undo` takes it back. The terminal runs one session at a time: there a rewind of the conversation is the fork, the message is put back in its
prompt, and `/resume` reaches the session it leaves.

### Pages

`Settings & tools` at the foot of the sidebar opens the other pages; each covers the conversation in the main column, as a normal page
with a title, one sentence of what it is for and its primary action, until `‹ Conversation` (or the logo) goes back. A page whose
plugin is off is left out (docs/PLUGINS.md).

| Page | What it is for |
|---|---|
| Settings | this session: Models (the session's model, the service roles: compactor, judge, fallback, embedder, reranker, vision; effort), Budget, Agents & running (child-agent caps, compaction share, memory, sandbox, frontier help), Permissions & trust (the mode, the session's GitHub access now and when it starts again, the rules); every session: Defaults (model, permission mode, GitHub access, the machine and the agents' share of it), Agents (delegation, frontier help), Connections (providers, tool servers), Skills & extensions, Configuration; this browser: Appearance (theme, motion, density, cache detail, tab title, notifications, keys) |
| Plugins | every plugin by category with a switch, its state, what it adds and its settings |
| Commands | every `sleipnir` command line, with a form built from its real flags; the runner, Doctor and Schedule |
| Memory | the agents' notes, the project's notes, the lessons, the lore and the instruction files, and how a memory search ranks what it finds (`memory.semantic`: by meaning with an embedder and a reranker, or by keyword) |
| Research, Deep scan, Pentest | the project's research runs, deep scans and penetration tests |
| Sessions (from the sidebar's `All sessions…`) | live and recorded sessions: open, resume, replay, watch, prune, delete |
| Schedule | goals that run on a cron schedule: add, edit, run now, pause and resume, each job's log, and the daemon |
| Cache | how much of each prompt was read from the cache, by layer, request and agent, the folds and the misses |

Every list that chooses a model (New session, a service role, Defaults, a scheduled job) groups the models by provider, Heimdallm's
first and the others in alphabetical order, and names each model without its provider; a starred model leads its provider's group.
The terminal's `/model` menu and first-run picker list them in the same order, by their whole reference.

![Plugins, dark theme](media/web/plugins.png)

`New session` starts a session with every chat flag, seeded from the flags `sleipnir web` was started with. Its folder is a path
typed in a field that completes folder names (`Tab` completes, the arrow keys choose, `Enter` takes one; `~` is the home folder) and
says what the path is: a project, a folder that will be made, a git repository or not. A new or empty folder can be made a git
repository with an empty first commit (on by default). Whatever needs explaining has a `?` beside it that explains it on hover,
keyboard focus and a tap. The budget starts at `off` unless `sleipnir web --budget-usd` or the configuration sets one. When the
project's own files need trust, for a new session and for a resume alike, the trust dialog lists every file it named, and its yes
stays disabled until that list is on screen. `compaction at` (`--compact-at`) is a slider from 10 to 90 percent of each model's
context window, sent only when it differs from the share a session takes without the flag. The dialog fits one screen: the
project, the model, the child agents and the first goal on the left; the permission mode (one segmented row, with what the chosen
mode allows under it), GitHub access (`--git`: `Off`, the default, `local`: nothing leaves the computer; `Fork only`, `fork`: branches
pushed to your own fork, no pull request or issue; `Full`, `github`: as the mode allows, which Auto-fix CI and Auto-merge need; each
option says what it allows when pointed at; it starts at the configuration's `permissions.git` and is sent only when it differs), the pre-approved actions and the budget on the right; and the rarer options (trust, tool servers, memory,
the lesson memory's search, the sandbox and compaction) under `More options`, which opens by itself when one of them is set or the
sandbox cannot start. `Start the session` and `Cancel` stay pinned at the foot of the dialog. Once the server has made the session it
is in front at once; a line sent while it starts is sent again until it has started. The dialog's command line quotes every value for
a POSIX shell. With no session hosted, the page opens this dialog.

`What it is` at the head of the dialog chooses the kind of session: `Chat`, `Research` (a question and a depth), `Deep scan` (an
optional focus and a depth, over the session's folder) or `Pentest` (a target, what the test is for, and a depth). A kind whose
plugin is off says so in the dialog, and its start button turns the plugin on in the person's settings, for every session started
from then on, before it starts; a plugin held off above those settings (by the project, the environment or a flag) is named with what
holds it, and nothing is changed. A start the server refuses is explained in the session's conversation. A pentest of anything but
this machine asks first whether the person may test it. A research, scan or pentest starts as a session of its own with every other option of the dialog, and
its run starts in it once it has started; the sidebar marks such a session with its kind. The pages Research, Deep scan and Pentest
name the session they show, with `Open its conversation`: the agents' messages are in the conversation, the runs and their results
on the page.

The folder field selects the path it starts with on its first focus, so typing replaces it. A folder whose parents do not exist
either is made with them, after the same confirmation (`createParents`). Whatever stops a start (a file where a folder should be,
a budget that is not a number, a sandbox that cannot start) is said over the dialog's buttons as well as in a toast. A press outside
the dialog does not close it; `Cancel`, `Esc` or the close button do, and the dialog opens again with what it held until a session
starts or `Start over` clears it. On a narrow screen the sidebar laid over the page closes when any dialog opens.

![The New session dialog](media/web/new-session.png)

A session can be pinned from the session menu or the palette: each time `sleipnir web` starts it opens the pinned sessions again,
unless one would need a new confirmation (the server's terminal then says why, and the Resume dialog marks it pinned). Closing a
pinned session unpins it; a pinned session is never pruned. A recorded session opens read-only, to replay or to follow while another
process writes it; its first 400,000 events are read, and the banner says when the log has more. A replay has its controls in the
banner over the conversation: back to the start, ten seconds back and forward, play and pause, the speed and a slider to seek, and
`Go live` for a live session.

If an update replaces the executable while `sleipnir web` is running, wait for turns and background jobs to finish before
stopping the server. Start the newer release within 30 minutes with the same executable path, bound address and working
directory. If you used `--addr 127.0.0.1:0`, pass the port from the previous server's URL instead of `0` when restarting.
This handoff works only between release builds when the new version is strictly newer. The server makes one attempt to
reopen tabs that ran at least one turn or resumed a saved session. It skips unused tabs and does not pin restored tabs.
Sessions that need confirmation still require manual resume. `--resume` and `--continue` override this handoff.
The server does not restart itself or transfer running jobs.

While the session has background jobs (a dev server, a watcher: `bash` with `run_in_background`) or strays, the status line has a
chip that opens them: each job's agent, command and state, the local addresses its output named as links, its output (`/jobs log
ID`) and Stop. A stray is a process group an agent's finished command left running; it is listed with its live processes and Stop.
`/jobs` opens the same.

The connection line at the foot of the sidebar reads `Connected` (the server's address in its tooltip), `Reconnecting…`, `The server
stopped` or `Disconnected`. A tab whose state could not be loaded says so in its banner and is fetched again. A message the server
refuses comes back into the message box, and what is typed there is kept in the browser, by session, until it is sent: a reload or
a restart of the server does not lose it. Error toasts stay until they are clicked away or for 12 seconds.

On a phone (900 pixels wide or less) the conversation fills the screen; the sidebar and the side panel are sheets over it, opened
from the header and closed by a tap outside, `Esc` or their own button. While the sidebar is folded, its button counts the questions
that wait in other sessions.

![The conversation on a phone](media/web/phone-chat.png) ![The Agents tab on a phone, dark theme](media/web/phone-agents.png)

### When the provider does not answer

While an agent's request is sent again because the model's provider is down, overloaded, rate limiting or silent, a line over the
message box says what the provider does, since when, and when the next try is. `Interrupt` stops the turn. `Switch model…` stops the
turn, moves the conversation to the model named and has the agent go on there (a paused goal resumes). The terminal's status line says
the same; there the way out is `Esc`, then `/model`. Both go as soon as the provider answers. A child agent that waits for its provider
says so on its card and in the list of agents.

### The live view and questions

The view follows the session as it happens: an event is drawn as soon as it arrives, wherever the pointer or the keyboard focus
is, and a tab that was in the background or hidden draws every row it missed, as rows, when it is shown again. A replay is a view
of the session at an earlier moment, and `Go live` goes back to live. Questions are not held back: the question box, the `Needs
you` count and the tab's badge appear at once, also during a replay, with a toast when the question is in a replay or in another
session. A form being typed in stays as it is when the agent tree grows or the page fetches a session again. The tab title shows
`(? N) <session>` while N questions of the open session wait, and `(? N elsewhere)` while only other sessions have some (the
sidebar marks which), unless Settings › Appearance turns the badge off.

While a question waits in any session, the sidebar shows `Needs you` with the number of open questions and how long the oldest has
waited, and the session's row its count. A click on it makes that question's session the active one, shows the conversation and puts
the focus on the question. While a page covers the conversation, a line under the header says which agent asks what, with `Answer`.
Settings › Appearance › Question notification (off by default, kept in the browser) sends one browser notification per question
that has waited the set number of seconds (30 unless changed) while the page is hidden or in the background; turning it on asks
the browser for permission, a click on the notification opens the question, and an answered question's notification closes.
The same setting sends one notification when a session's turn ends while the page is out of sight (`finished`: the goal is met,
paused, or the session waits for the next message), unless the turn ended on a question, which has its own; a click on it makes
that session the active one.

A replay never stops answering: while the view is a replay, the question box carries a `Replay: the view shows the past; an answer
takes it live` banner with `Go live`, and an answer (a button or a key) takes the view back to the live edge before it is sent. `No,
and tell Sleipnir what to do instead` sends only the typed instruction: `Send` stays inactive while the field is empty, and a redraw
of the question keeps what was typed.

![A question that waits for an answer](media/web/chat-question.png)

### Approvals

A question names the agent (the main agent or a child, with its kind of work), what it wants to do (run a command, edit or write a file, apply a patch, fetch a page,
open a page in the browser, search the web), the working directory, the scope and why it asks; paths are relative to the project, and a child that works in a worktree of its own
is said to work in its own copy of the project (the worktree's path is in a tooltip). Only a command has a shell's prompt (`$`) in front of
it, and an agent that waits is said to want what its question asks (wants to write `orders/list.go`, wants to run `make`) on its card
and in the Agents tab; a change to a file is shown as a diff, which opens whole in a
larger view. The command, the reason and the diff are shown whole, each in a box of its own scroll in which every line wraps;
a long one is headed by its number of lines and bytes and a `Show the end` button. The command, the rules, the path, the scope
and the reason are drawn left to right in the order they are written, so a right-to-left word keeps its place, and every
character outside printable ASCII is marked, with its code point in the mark's title and a count under the command; a
directional formatting character acts on nothing beyond its own mark. Copying the text copies it as written. The answers are 1 yes, 2 yes and do not ask
again for that kind of request in this session (the exact rules it adds are listed under it; offered only when it would remember
something, else the option is absent), and 3 no with an instruction for the agent; a build or test
command also offers allowing builds and tests for the session, which takes place 3 and moves no to 4. A question that closes without
an answer (canceled, timed out, the session closed) leaves a row that says so.
A question is answered with its buttons, which answer at once on a click or a tap, or with the keys `1` to `4` and `Esc` on its
focused card, which answer only after the keyboard has been quiet for 0.8 seconds since the question appeared on screen or since
the last key; text typed in the message box never reaches a card and never answers. A question that arrives while a page covers the conversation is announced under the header. The server also refuses an
answer given within 350 ms. The `Needs you` inbox answers questions of every session under the same rule.

### The right-click menu

A right-click (a long press on a touch screen, or the Menu key or Shift+F10 on the focused element) opens the page's own menu in
place of the browser's. It has a section for each thing under the pointer, the closest first:

| Under the pointer | Entries |
|---|---|
| a session of the sidebar | switch to it, rename, pin or unpin it (it opens again when Sleipnir starts), open it in a new browser tab, copy its id, stop the run, start it again, close |
| an agent (a card, a row of the Agents tab, a row of its transcript) | answer its open question, open it in its pane, show where it started (its card in the conversation), ask the main agent about it, copy its name (the main agent: write to it, show the agents, interrupt its turn) |
| a file or a folder of the side panel, or a tool row that names a file | open its changes, the whole file or its preview, mention it in a message (`@path`), copy the path |
| a message of a transcript | copy its text, quote it in a reply; your own line: edit it and send it again |

Elsewhere the menu holds the palette, the message box, a new session, resume and help. Each entry does what a button of the page
does; the menu adds no action of its own, so the terminal has nothing to match. The browser's menu stays in text fields, on links,
pictures, videos and frames, over selected text, and on a right-click with Shift held. The arrows, `Home` and `End` move in the
menu, `Enter` runs an entry, and `Esc` or `Tab` closes it.

### Keys

| Keys | Action |
|---|---|
| `Enter` | send; while a turn runs, queue the line for after it (Ctrl+Enter, or Cmd+Enter, sends it to the running turn as a steer instead; each queued line has Send now, Edit and ×, and Up in an empty message box takes the last one back to edit) |
| `alt+Enter`, `ctrl+J`, or a backslash at the end of the line before `Enter` | a new line |
| `↑` `↓` | in the message box: the lines sent before |
| `ctrl+R` | in the message box: search the lines sent before |
| `/`, `@` | in the message box: commands of the session; a path of the project |
| `Tab`, `Enter`, `↑` `↓`, `Esc` in a menu | complete, choose, close (commands, paths, permission mode, palette, the Settings & tools menu) |
| `shift+Tab` | in the message box: mode default → accept-edits → plan (never bypass or yolo) |
| `ctrl+G` | show or hide the Agents tab of the side panel, wherever the focus is (the terminal's `ctrl+g` opens its Agents page) |
| `Esc` | close what is open (a dialog, a menu, the side panel or the sidebar over a narrow screen); in a field, leave it |
| `↑` `↓`, `Home`, `End`, `F2`, `Delete` | on a focused session of the sidebar: move between sessions, rename, close |
| `←` `→` | on the side panel's tabs: the previous or the next tab |
| `1` `2` `3` `4`, `Esc` | on a question card that has the focus, once the keyboard has been quiet for a moment: answer it (`4` only where it offers builds and tests; a tap or a click answers at once) |
| `Space`, `shift+←` `shift+→` | while a replay plays and the focus is not in a field: pause or play; seek ten seconds back or forward (as in `sleipnir replay`) |

`ctrl+g` and the replay keys are the page's only shortcuts, and the replay keys act only while a replay is shown and the focus is
not in a field: text typed before clicking the message box never changes the view or answers a question (a question's keys answer
only on its focused card). Views, questions and
commands are buttons, and the other keys are those of the message box and of the widget that has the focus.

Changes to the page are checked in a real browser at narrow and wide sizes, light and dark, with the screenshots opened and read,
as terminal changes are. See [Building](BUILDING.md).
