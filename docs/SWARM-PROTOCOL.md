# Swarm protocol

How one manager and up to dozens of workers coordinate over one repository. This page is normative: it states what
the harness guarantees, and the tests in `internal/swarm` and `internal/session` hold the implementation to it. The
cache side of the design (why a worker costs a cache read, not a briefing) is in `docs/CACHE-DESIGN.md`.

## 1. Principles

1. **Agents are not peers; the harness is the authority.** Models propose (create a task, finish it, mail a teammate);
   deterministic code validates, applies and records. Task status, "done", leases, scopes, mail delivery and
   promotions never depend on a model's say-so.
2. **A shared board, not a chat.** Agents coordinate through typed operations on an immutable, versioned snapshot.
   There is no free-form channel between agents; mail is typed, capped and routed.
3. **Read-mostly and cheap.** Almost everything an agent needs is already in its cached prefix (project map, role
   conventions, its own notes). Coordination adds a few hundred tokens of *hot* view and the occasional mail.
4. **Requests, not tokens, are scarce** on marketplaces (for example 600 requests/minute per key): a manager that
   sleeps (`wait`) instead of polling costs nothing; parallel read-only tool calls and batched edits save requests.
5. **Failure is expected.** The harness settles stopped workers, releases their leases, reports failures to
   the manager, and names stalls it can see (section 10). Provider retries are bounded; reassigning unfinished
   tasks uses the same worker and task ID in configured teams. The manager revises an assignment when the original scope or acceptance criteria were wrong.
6. **Text one agent can influence is data to every other agent.** Task titles, notes, mail, status lines, alerts,
   file names and command lines are made single-line, bounded and inert before another agent sees them; nothing in
   them can forge a harness header, close a tag, grant permission or change a task's status.

## 2. Roles and tools

Roles are pins (G2) plus runtime restrictions. Built-ins: `manager` (plans, delegates substantial work, reviews and handles direct requests),
`backend`, `frontend`, `devops`, `tester`, `docs`, `architect`, `reviewer`, `scout`. Every built-in role can write files and run
programs on a work task; the reviewer and the scout report (their `task done` text is kept whole as the report the manager reads,
and their tasks are not counted as implementation), and a planning task holds whoever owns it to reading while it plans (below).
A project role can still be read-only (`readonly: true`). The legacy executable `fullstack` role is unavailable. Users add roles
with markdown files (`.sleipnir/agents/*.md`).

**The team.** A session's team is a list of worker slots, one role each (`swarm.Config.Team`). The chat, run and web
commands give a session the default team, one slot of each worker role, unless `--role-model` names one (a role given
more than once, or bare, is one slot per value; a slot may name its own model). Configured teams keep persistent role pools. `spawn` reuses the existing worker automatically;
`agent=…` selects a particular member without bypassing the pool protocol (it leads a pooled parent). `solo=true` is the
exception for small work (see **Solo tasks** below). Idle members
retain their slot and context. Only relevant pools are activated. The manager's pin carries a team card, written once per session: each role with its slots, what it may do (edits
files or not, its shell, the web) and what it is for. Its hot view carries the live occupancy (`team: backend 1/2 ·
tester 0/1`). A team has at least 8 workers on the command line and in the page; library callers, tests and training
rollouts may build any team, or none (roles then limited by `MaxWorkers` alone).

**Cooperating pools.** Multiple slots of a role activate together for one parent task, at most
`swarm.pool_max` of them (4 by default; a negative value sets no cap); a larger role's other members stay free for
its next parent.
A role works several parents side by side: when the manager assigns a role a parent
while another of its parents is open, the members that one can spare (it is executing
its plan, and they neither lead it nor hold an open subtask of it) leave its pool,
without being excused, and form the new parent's pool; its leader is told who left.
A parent whose pool is still agreeing on its plan, or reconciling its finished parts (every member votes on the merged
result), needs every member, and one whose
members are all busy spares none. A `spawn` of an existing task by the manager is then
queued: the answer names what holds the members (`be-1 leads T2, be-2 leads T3`), and the
harness starts the task on the first member of the role that is free, on the supervisor's
pass, and tells the manager; a queued task that is assigned, revised or closed meanwhile is
dropped from the queue, and a resumed session starts with none. Any other caller is refused
with what to do (wait, or have the busy parent's leader take the work as a child).
The manager's `spawn` of an existing todo task whose dependencies are not done is queued the
same way (`T3 waits for T2 (doing), so it is queued`): the harness starts it once the last
of them is done, on the member `agent=` names or the first free member of its role, and a
dependency that fails drops it with a mail that says so. A `spawn agent=<id>` of an existing
todo task while that member is in a run it cannot be told of is queued for that member and
started when its run ends. A queued task is the harness's to start: while only queued tasks are left unstarted,
the manager's `wait` is not refused for them.

A task goes to a member of its own role. Roles exist to run each kind of work on the model and instructions chosen for it
(`--role-model frontend=<model>`), so a task whose `role` names a role the team can staff is refused to every agent of
another role: a `spawn` with another `role`, a `spawn agent=` naming a member of another role, that member's own `task
claim` and a handover. The refusal names the task's role and its members, and says how to go on: `spawn task=<id>` without
`agent=` starts it on the first free member of its role or queues it, and `task revise id=<id> role=<role>` moves a
top-level task outside any pool to another role when the work really is that role's. Neither the queued answer nor the live
view offers a queued task to a member of another role that happens to be free. A task that names no role, or a role the team
has no slot for, can go to any role; an agent continuing a task it already owns is not refused.
The first configured member leads, including after resume. `pool propose` records a
shared agreement covering conventions, interfaces, work division and acceptance.
Every member calls `pool agree` with its current revision before `pool execute` can
unlock writes. A vote (`agree`, `confirm`) without `revision` counts for the revision
the member last read in full (`task get`, `pool inspect`, which answers with the
pool's task, or the proposal or reconciliation text it wrote, whose answer names
the revision; a reconciliation without text answers with the pool's task) while
that revision and its agreement are current. A read counts once its result has
reached the model: one from an earlier model response than the vote's, or a text
the member wrote; a read in the vote's own batch of calls does not. That memory is
not kept across a restart. Otherwise a refusal names its one cause (no
revision, a stale or unknown one, nothing proposed yet, the pool already executing,
the wrong phase for the action) with the current revision and phase and the exact
call. Single votes are not mailed to the leader: the vote that completes a round
tells it once what follows (`pool execute`, or `task done` with the result), the
vote that leaves only the leader's own to give tells it so once (a leader that
proposed and went idle is woken), and a refused `pool execute` names the members
still to agree. The leader creates children
with `task create parent=…` (a child takes the parent's role and kind unless it names
them), assigns existing peers with `spawn`, and claims its own child with `task
claim`. A member that is still in a turn (waiting for its share, or finishing one)
cannot be started, so `spawn` reserves the child for it instead (a `reserve`
operation): the child stays todo, owned by that member, the member is told to claim
it, and the harness starts it on the child if its run ends first. A member already
working on another child is refused, with the members who have none. A leader that
claimed a child it meant for a member gives it away with the same `spawn`. A child is created, claimed and assigned while its parent executes, and also
while the parent is blocked on that very child. Children
must stay within the parent's role, membership and scope. A child's scope is inside
its parent's when every path each entry names lies there: a path without a glob is
that path (`README.md` lies inside `**/*.md`), and a glob is compared segment by
segment (`docs/*.md` and `*.md` lie inside `**/*.md`, `docs/**` does not); a glob
only several parent entries cover together counts as outside. A child writes only
what both scopes hold: the lease guard, and the merge queue in an isolated run,
refuse a child's change below a path it names that lies outside the parent's scope
(`docs/pkg/x.go` for a child `docs/pkg` of a parent `docs/*`). A worker's self-claim
updates its isolated checkout from integration, just as an explicit assignment does.
Recovery preserves every owned parent and child, along with the agreed plan and
execution phase. Interrupted reconciliation retains its contract but requires a
fresh inspection and confirmation cycle.

**Solo tasks.** A pool's rounds (proposal, every member's vote, children, reconciliation,
every member's confirmation) cost more than a small task is worth, and work that depends on
the task waits for all of them. `spawn … solo=true` gives a top-level task of a role with
several members to one member without the pool: the named member (`agent=`), or the first
free one in leadership order, where a member is free when its run has ended, no open pool
of the role keeps it, and it owns no other open solo task. The role's members are made
first, as for a pool, so the choice is among all of them. The task is marked solo on the
board and runs as an ordinary single-owner task: its member may claim it, and a restart, the
repair pass or a queued start gives it to one member again, never to a pool. A named member
that is not free is refused with what holds it; with no member named and none free, the
manager's spawn of an existing task is queued as for a pool. While a member owns an open solo
task, no new pool of its role takes it. `solo` is refused for a child (it already has one
owner) and for a parent that already has a pool. The manager's pin asks for it for small
work (one owner, a handful of files, no shared decision: a scaffold or foundation, a config,
a single fix). When a small task reaches a pool anyway, the pool's start tells its members
not to divide it: the leader proposes one child it does itself, and the others agree at once. A
parent whose pool would have one member (the others work alone or are held by pools that
spare nobody) is given to that member as a solo task instead: a pool of one would only propose
to itself, agree with itself and make one child repeating its parent. That holds when the one
member is spared by an executing pool too: it leaves that pool and takes the task alone, once
any run it is still ending is over (the spawn queues the task until then).

Planning-pool children inherit their parent’s task kind when `kind` is omitted.
Planning children and their reconciled parent submit agreements for acceptance
without running the implementation verifier. An explicit `kind: work` retains
code verification. The manager can repair an incorrect kind with `task revise`
using `kind: plan` or `kind: work`; the task ID and previous worker are retained,
and prior submissions are invalidated. Planning tasks require a read-only role.

Once all children are accepted, `pool reconcile` assembles the result. Its optional
`text` replaces the initial plan with the combined contract that all members confirm. In isolated
runs each member calls `pool inspect` to update its tree, examines the combined
result, then calls `pool confirm`. Every member must confirm before the parent can
be submitted and accepted. When every child of an executing pool is accepted or
waiting in review and its leader is idle, the harness sends the leader one request:
accept the children still in review, reconcile, have the members confirm, and submit.
It is sent again only after a child, the pool's assignment or its revision changes,
not for each idle turn. A newer change that may touch the pool's files invalidates
reconciliation: an accepted task or a revised one whose scope overlaps the pool's, a
direct manager edit of one of its files, or a change whose files are not known. A
change elsewhere in the tree leaves it current, and so does a change of documentation
only (Markdown, `docs/`) unless the pool's own files are documentation. A restored
team reconciles again.
Objections go through typed mail; the manager settles disagreements and can revise
the existing task. A member that cannot take part (its model keeps failing or does
not answer) is excused by the manager with `pool excuse` (`member`, `text` = why):
it leaves the pool and its votes stop counting, so the others' agreement and
confirmation suffice; its open subtasks of the parent return to the board
unassigned; the next member leads if it led; and it stays read-only in the
pool's work while the parent is open. A member, excused or not, that is doing a task
of its own outside its open pools (neither the task nor an ancestor is one of them),
or a child that another pool executing with it as a member gives it, writes in that
task's scope under the session as any writer does: the pool it left does not refuse
it. A path outside such a task, or a shell command while it still holds a task in
doing that a pool holds back, stays the pool's. A resumed pool keeps it out. The last member cannot be excused, and
neither can one that is running and made progress (an edit, a test, a task update)
within the stall check's bound of model turns: being out of the manager's view or
quiet in mail is not a sign that a member stopped. One that has stopped, made no
progress at all, or gone the bound without progress may be excused, and so may one
whose runs are failing: a member the harness is restarting after a failed run, or
whose restarted run is under way, is not shielded by the tests it keeps running.
Parent phase and member identities appear on the board; children
are grouped under their parent (expandable cards in the browser, indented terminal rows).

**Direct manager delivery.** `task deliver` verifies the manager's direct changes,
integrates them, and commits the verified result to the original checkout. `text`
supplies a commit message when already-applied edits need a new commit; a clean
checkout fast-forwards to the verified integration commits. This operation creates
no board task. It retains explicit permission rules, refuses unrelated dirty files
or a changed branch, and rechecks the integration snapshot after authorization.
Workers cannot invoke it. Push and PR commands remain direct manager operations.
Between model steps the manager's checkout is submitted to the merge queue only when it
holds uncommitted changes or commits the integration branch does not contain; a checkout
that only carries already-integrated work is synced, not submitted.

**Repair.** Configured teams do not expire idle contexts or exhaust a task's total
repair attempts. Failed assignments return to the same worker with bounded backoff:
first as automatic restarts with the work kept in place (section 10), then, past their
bound, through the board (the task waits in todo and the repair pass restarts its last
owner on it at most every 30 seconds).
`task revise` changes the existing title, description, scope or dependencies and
invalidates its old submission; dependency cycles are refused and accepted dependents
are reopened. A revised pool child returns to the board; its owner's run is stopped,
unless the owner is the pool's leader, whose run also leads the pool and goes on (it
claims the child again). The parent changes no more than that requires: a pool that
was reconciling, or whose result was submitted or accepted, executes again with its
revision moved on and no confirmation or inspection left, so none of the old result
counts; a parent that was submitted or accepted gets a new assignment of its leader;
any other parent keeps its assignment, and a pool that plans or executes keeps its
revision and votes (a pool back in planning after a revise of the pool task itself
stays there, and agrees and executes before its children start again). The leader and the child's owner are
told; the rest of the pool is not. A revise of the pool task itself stops every
member and the harness restarts them, so the manager is not asked to resume it: a
leader's stop reaches the manager only when the manager could not have caused it. `task resolve` records “no longer needed” with an explanation once any
children are closed, and tells the owner of each task blocked on it, with that explanation, to block on its replacement or resume. The manager cannot finish while tasks, reconciliation or review
remain unresolved. Cancellation, budget exhaustion and unanswered permission requests
stop or suspend progress without pretending that the objective succeeded. A tool
that ignores cancellation keeps its worker slot quarantined until it exits; a second
worker is never run concurrently on that identity.

**Auto-docs.** With `swarm.auto_docs` (default true) and a docs slot, the harness keeps the docs worker at work: every
task the board closes as done that the docs worker did not do becomes a pending change, and when a docs worker is idle
(or the docs slot is free) the harness gives it one `docs: catch up` task listing every pending change, scoped to
`*.md` (the Markdown at the root) and `docs/**`, plus, by name, the Markdown beside each change: the `*.md` files of the
directory its scope names, or, when that directory has none, of the nearest directory above it that has some
(`svc/README.md` for a change to `svc/ratelimit/**`). Other Markdown inside a code directory stays with the role that owns that
directory: `**/*.md` overlaps every directory a task holds or will claim, so a pass scoped so would wait for every code
task to close and, while it ran, keep every task scoped to a directory from being claimed. A pass that cannot start says
why in the keeper's state (`pass T12 waiting to start: scope "*.md" overlaps T6 …`). The first pass waits for the first accepted implementation task: an agreement accepted before
any code exists stays pending (and holds nobody) and is folded into that pass. A pass is also held while the team is still
building: while an implementation task other than docs and the tester's suites is todo, doing, blocked or in review, for at most
20 minutes after the oldest change it would cover (`pass waiting to start: held while the team is still building (T7 doing)`),
so it describes the code as it ends up rather than the defects review is still fixing. Once the hold is over the state stops naming it; a pass that then waits for a docs worker busy on another task says so (`pass waiting to start: the docs worker is at work on another task`). It never interrupts a running docs worker; the docs worker's own tasks are not changes, and neither is a task whose scope names test files alone (`*_test.go`, `test_*.py`, `*.spec.ts`, a `tests/` directory): it leaves no document stale. The product files the manager edits by itself are a change of their own (`manager`) once it has left them alone for 90 seconds, or at once when it means to finish; its test and Markdown edits are none. The
docs worker keeps README, `docs/` and `AGENTS.md` current; `AGENTS.md` is also the team's map of the project. A pass
writes the README of a project that has none, from what is merged; it adds no `AGENTS.md`. Its brief
has it read the diff of the changed files and leave testing the code to the reviewer and the verifier. The
manager's pin says that documentation is automatic, every other worker's pin says to read `AGENTS.md` and to mail facts
to the docs worker, and every hot view carries the keeper's state (`docs (auto): 2 change(s) pending`). A batch run's
manager is held while a pass is pending. `--auto-docs=false` makes docs an ordinary role.

**Staffing and review.** Under the team's occupancy the manager's hot view says when slots are free while ready tasks
(todo, no owner, dependencies done) wait (`2 free slot(s) (devops, tester), 3 ready task(s) with no owner: start
workers`), and which idle worker could take a ready task of its role now. While a task is open, idle workers that no pool
keeps, that own no open task, and whose role has no ready or queued task are named in one line (`idle with nothing planned
for them: be-2, be-3 (backend); ts-1 (tester): ...`) asking the manager to plan independent work with disjoint file scopes
for them, or to leave them idle when nothing independent remains. In a team with a reviewer slot a merged change
is due a review: every accepted implementation task of a writer (not an agreement, not the docs worker's) counts as a
merge, and a task owned by a reviewer accepted after the last merge covers it. When the team's reviewer slots run on two or
more different models, a merge is covered only once reviewers on two different models have each had a review accepted that
covers it (independent vantages: one model's blind spots are another's findings); a second review by the same model does not
count twice, and the gate's line asks for a review from the slot on the model that has not covered it yet. When the reviewers all
run on a model a writer uses and the team has another model, the manager's start shows a one-line tip (an info notice, nothing
in a prompt) that a reviewer on another model would catch what the writers' model misses; a team on one model gets none. After an accepted review the
gate's line names the merges since it, and the next review covers that work alone (the accepted review stands for the rest).
With one reviewer model, a merge after an accepted review whose work tree, compared with the tree that review began on, has
changed in test files and docs alone (`*_test.go`, `test_*.py`, a `.test` or `.spec` suffix, a `test/`, `tests/`,
`__tests__/`, `spec/` or `testdata/` directory, `*.md`, `docs/`) leaves that review standing: a test cannot change what the
product does. A review accepted after such a merge (a tester's suite accepted while the review waited for its verdict)
covers it the same way. Any other change since, a merge that was already unreviewed, no review yet, or a tree git cannot read keeps
the review due. Until then the manager's hot view says so,
its `wait` is refused once nothing else runs, and the manager's final answer is held. The agent bounds stop vetoes per run; configured
persistent teams continue the same manager context until the board and review gate settle. The manager's pin asks for a scout when the code or an outside source is unknown, devops and the tester to start from
the accepted agreement in parallel with the implementation, and the reviewer pass before the goal is reported met.
While implementation submissions wait in review on a team with a reviewer slot, the manager's `wait` result names them and
says to decide each from its evidence: testing them again is the reviewer's task over the merged result.

**The manager answers routine questions first.** With `permissions.manager_approves` (default true; `--manager-approves`),
a worker's permission question that the engine marks routine goes to the manager before the person
(`perm.Config.Delegate`, `internal/swarm/approvals.go`). Routine is decided by the engine, never by the model: the question
comes from the mode (no `ask` rule, no built-in protection, nothing high risk), every file the action touches resolves inside
the workspace (the worker's own tree, `$TMPDIR`), it reaches no network but this machine, nothing in it escapes analysis (a
substitution, a variable that steers what runs, a path only known when the command runs), and it is not a package install or download,
a signal to another process, a service, scheduler or container command. The one install that is routine is the one the tests preset
allows: creating a Python virtual environment in the workspace and installing into it from the package index with its own pip
(`Bash(python:venv)`, `docs/SECURITY.md`); its message tells the manager that it reaches the package index and runs the packages' build
code. A program is judged by its name wherever it is run from, so `.venv/bin/pip install --index-url ...` is an install, not routine. The manager gets a harness message (`Approval A3: be-1 (task T4) asks to run
"PORT=8080 ./bin/app &" in its own tree. The permission engine asks because: ...`) and answers with the `approve` tool (manager
only; every agent sends the same tool list): `decision=yes`, `decision=no` with `text` (the worker reads it with the refusal,
as a person's "no, and tell it what to do"), or `decision=escalate`. A question unanswered within 60 s, or escalated, goes to
the person as before. The engine records the outcome as `perm.decide` with `by: "manager"`; a manager's yes is never
remembered as a rule. The page shows each such decision as its question and answer (`by: "manager"`) sent together. With mailman mode on (section 5) the harness adds one more, `mailman`, which is not
spawnable, is on no roster, board or hot view, and may call `mail` and nothing else.

**Every agent sends the same tool list**, byte for byte (fs, bash, web, recall, skill, any MCP tools, frozen for the session, and the
swarm tools), so the provider caches the schemas once for the whole swarm. Roles are restricted at run time: the permission engine judges
each call under the session posture *and* the role's profile (read-only roles run under the plan profile: writes and
mutating commands are denied by the engine that understands shell syntax, not by a command allowlist, and the project's
tests and static checks stay allowed, `perm.ReadOnlyAllow`: `go test`, `go vet`, `pytest`, `node --test`, `node --check`,
`npm test`, `pnpm test`, `yarn test`, `cargo test`, `cargo check`, `make test`, and on the tests preset's terms, every file inside the workspace and no option
that writes the project's files or installs, `ruff check`, `ruff format --check`, `ruff format --diff`, `mypy`, `pyright`,
`tsc --noEmit`, `eslint` and `cargo clippy` (not `--fix`), `go build` (a named output only in `$TMPDIR`),
and `pnpm exec tsc --noEmit` and `pnpm exec eslint` on the same terms as `tsc` and `eslint` (a project's `lint` script is
not among them: it may take `--fix`); plan mode also lets a command write in the
session's scratch directory, `$TMPDIR`); the manager
uses the session's permissions and any explicit manager profile), and swarm
tools check the caller's role, which the harness puts in the call. The manager owns
assignments, revisions and scope changes. A pool leader can create and accept its
scoped children, set the scope of a child that nobody has claimed (inside the
pool's scope: when two of its children overlap it parts them), and assign existing
pool members. A pool member that is not
writing inside its own child task (planning, reconciliation) is judged under the
plan profile with the research and checks a read-only role keeps (web fetch and
search, the project's tests and static checks) and the team's own verification command (`swarm.verify`: each command of a plain `&&` chain, one ending in `{dirs}` with paths in the workspace after it and without a checker's writing options), so
that a member asked to check the combined result can run what judges it, and then by its own permissions,
so a pool never grants more than the session does. Without a permission engine (tests, embedding) read-only roles fall back
to a strict allowlist of one plain inspection command (no operators, redirections, substitutions, exec flags, or
paths outside the project).

| Tool | Actions | Notes |
|---|---|---|
| `task` | create, list, get, claim, update, block, resume, done, accept, reject, reopen, revise, resolve, fail, handover, deliver | Manager: create, accept, reject, reopen, revise, resolve, deliver and scope changes; pool leaders may create and accept the children of the pool they lead while it executes, and set the scope of one nobody has claimed (`update files`) (a refusal names the condition that failed: the leader, the phase or the role). Persistent pools refuse `fail` and fresh-worker `handover`; embedded callers retain them (`fail` needs a typed `reason`). See sections 4 and 6. |
| `mail` | send | one recipient; typed; section 5 |
| `note` | propose, `withdraw=<id>` | a bounded fact in the live view; older notes can be evicted, and an author takes back one of its own with `withdraw`. A field the tool does not have is refused, never dropped |
| `spawn` | role, task, optional `agent=` to reuse an idle worker, optional `solo=true` to give a top-level task to one member without the role's pool | Manager or pool leader assigning an existing member to its child; section 6 |
| `pool` | propose, agree, execute, reconcile, inspect, confirm, excuse | Leader or manager coordinates phases; every member acknowledges the current agreement and reconciled result; the manager excuses a member that cannot take part. `pool get` is read as `task get`, and so is a member's `pool inspect` before the pool reconciles (with a line saying nothing is combined yet); another unknown action is refused with the list of actions |
| `approve` | answer a delegated worker permission question | Manager only; explicit policy denials and escalations still apply |
| `wait` | until tasks change, mail arrives, or a timeout | sleeps at no request cost; reports what changed since the caller last looked |

A manager waiting on unfinished work with no running workers receives an error
with the task IDs and actions needed to advance them. So does a manager waiting
while no worker runs and every task of the board is settled (done or failed): no
task can change state, and the error says to start the work the objective still
needs or to end the turn. A wait that began while a worker ran ends this way when
the last worker goes idle, instead of sleeping to its timeout. Repeated identical
errors are bounded by the agent's repetition guard. Active-worker waits still
sleep; settled targets, pending mail, and unseen task changes are reported first.
An empty board (before the first task), a settled board whose accepted change
the docs keeper is about to take up, mail still with the mailman, and worker
waits remain available for future work or messages. `until`, like `task`'s
`deps`, takes a list of task IDs or one string of them (`"T3"`, `"T3, T4"`).
A sleep of a minute or more in the manager's shell (`sleep 1800; date`, counted
in line and along `&&` chains, not in loops or the background) is a wait: it is
refused with the same reason when a wait would be, and the stall sweep counts
the manager as waiting while it runs.

A file edit of the manager's own (`edit`, `write`, `apply_patch`) while
submissions wait for its decision carries a line naming them with their waits,
longest first (`T3 (6 min) and T2 (2 min) wait in review. A submission comes
before edits of your own: decide it, then go on; a worker's next task waits on
it.`). Each submission is named once, with the manager's next edit after it; a
later edit names them all again only when a new one has joined them. The
manager's own tasks in review are left out, and a shell command is not an edit.

On a team roster, the manager's first file edit in each top-level directory,
while a writer role (not docs, the tester or a read-only role) has a free slot
or an idle member, carries a line naming those roles: `Writer slots are free
(backend, frontend). Work in wordfreq/ bigger than a handoff is a task for one
of them (task create, then spawn), running beside the rest while you decide and
review; keep to yourself only what is smaller.` Nothing is refused.

A restored team's idle workers that hold an unfinished task show
`restored; waiting for T7 to restart`; the others are plainly idle and free for
new work. When a standing goal sends the manager of a team on, the continuation
names the workers that are idle and hold no open task (`3 of its 12 workers are
free (be-2, be-3, fe-1)`) and asks for what is missing to be split among them.

## 3. The board

Tasks: `id`, `kind` (work by default, or plan), `title`, `desc`, `status`, `owner`, `role`, `deps`, `files` (scope), `line` (latest one-line progress),
`result` (what the worker said, one line), `report` (a read-only worker's whole report, which the cut `result` line points to as `(whole report: task get T4, field report)`, up to 4000 characters and 40
lines, kept while the task is in review or done and shown by `task get` only), `evidence` (what the harness observed),
`agreement` (a proposed contract),
`agreements` (accepted prerequisite contracts inherited at assignment; a `task get` by anyone but the task's owner shows
each as a pointer, its size and the task whose `task get` holds the text), `attempts`, `rev`, `closure` (the typed reason
a done or failed task closed, below) and `blocked_on` (the task a blocked task waits for, when its owner named one).
Statuses: `todo -> doing -> review -> done`, with `blocked` and `failed` as side states.

* The board is an **immutable snapshot with a version**; every operation produces a new snapshot under a single
  writer, and an operation that changes nothing produces nothing (no version, no wake-up). Readers (the hot-view
  renderer, the inspector, `wait`) never block and never see torn state.
* **Transitions are a table; the manager can reopen accepted work for repair.**

  | Verb | From | To |
  |---|---|---|
  | claim / spawn (assign) | todo, unowned (or reserved for the claimer), dependencies done, scope free | doing |
  | spawn onto a pool member in a turn (reserve) | todo, unowned, or the leader's own child | todo, owned by the member |
  | block / resume | doing / blocked (owner; the manager may resume) | blocked / doing |
  | submit (the gate, section 4) | doing (owner) | review |
  | handover (section 6) | doing (owner, or the manager) | doing (a fresh worker) |
  | accept | review (a task already done is answered "nothing to accept", not refused) | done (`verified`, or `agreed` for a planning task); the owner of each task blocked on it is told by mail to resume, which refreshes an isolated worker's tree |
  | reject (send back) | review | doing (same owner) |
  | fail (with a reason) | todo, doing, blocked, review | failed |
  | reopen | failed | todo (the closure is cleared) |
  | requeue (the harness) | doing, blocked | todo, or failed (`exhausted`, or `verifier` after the gate's retries) after `MaxAttempts` |
  | retry in place (the harness, an automatic restart, section 10) | doing, whose worker's run failed | doing (same owner, new `rev`, the attempt counted; `board.op` `requeue`) |

  A task that goes back to `todo` (requeue, revise, reopen) leaves the result and evidence of the earlier submission
  off the board; the event log keeps them. Only a failed verification gate keeps its own evidence, which the next
  attempt repairs.

  Every assignment gets a new `rev`; the harness settles a finished run only against the `rev` it started with, so a run
  that ends late can never undo a newer assignment (a reject, a reuse). Nor is that newer assignment left with an idle
  owner: when a run ends cleanly while its worker holds a task in doing at a `rev` the run did not start with, and no
  mail is waiting to start the next run (the ending run read the reject itself and stopped without `done`), the harness
  writes the worker one message, so the next run starts, takes the task at its current `rev`, and settles it.
* Ownership is one compare-and-set on the board: a worker's own `claim` and the manager's `spawn` for the same task
  cannot both succeed, and scope overlap is checked in the same critical section.
* Agent status is **derived by the harness** from observed events (running, waiting, idle, done, failed; current task;
  context size; cost). A model cannot claim to be "done" or "idle". The line shows the *kind* of tool in use ("running a
  command"), never its arguments.
* **Closures are typed.** A done or failed task carries exactly one reason from a closed set, and no other task
  carries one; a reason that refers to a task or an agent always names it:

  | Closure | Status | Set by | Target |
  |---|---|---|---|
  | `verified` | done | accept of an implementation task (verifier or merge record) | |
  | `agreed` | done | accept of a planning task | |
  | `blocked_on(T)` | failed | manager: it cannot proceed until another task does | task |
  | `superseded(T)` | failed | manager: another task replaces it | task |
  | `canceled` | failed | manager: no longer needed | |
  | `denied` | failed | manager: the work is refused | |
  | `verifier` | failed | manager, or the harness when verification keeps failing | |
  | `exhausted` | failed | the harness: workers kept stopping until `MaxAttempts` | |
  | `handed_off(A)` | (assignment only) | a handover: the assignment moved to agent A; the task stays doing | agent |

  `task fail` without a valid `reason` (and `target` for `blocked_on` and `superseded`; the task must exist and be
  another one) is refused with the list of reasons and changes nothing. `task block` takes an optional `target`, the
  task it waits for. The closure is in `task get`, the task list, the live view and every `board.op` for the task.
* **A create does not duplicate open work.** A create (by the manager, a pool leader, or a spawn that creates its task)
  is refused when a task under the same parent (or at the top level, for no parent) that is neither done nor failed has
  the same title after lowercasing and collapsing whitespace; the match is exact, not fuzzy. The refusal names that
  task and says to use it (`task get id=…`). The check runs inside the board's critical section, so many identical
  creates issued in parallel in one model response leave one task.
* Operations are events (`board.op`, section 11), so state can be rebuilt from the log.
* Notes are *proposals*: eligible for the bounded hot view, where each shows its id. Automatic folding into the shared
  layer is not implemented (section 9), so a note stays until newer notes evict it or its author withdraws it; an
  author at its limit is told its notes' ids and to withdraw one or fold facts together. Agreements use task
  dependencies instead.
* **What agents write is kept as written.** The board's bounds are ceilings for memory only (100000 tasks, 1000
  dependencies and 1000 scope entries per task, 16384 characters for a note, a status line, a result or an
  assumption, 1000 distinct assumptions per submission, 1048576 characters for a description or a report). Only input over a ceiling is refused (a note, with where to put the detail instead) or cut
  (a report to its first 1048576 characters and an assumption to its first 16384, each ending in an ellipsis; blank
  and repeated assumptions are dropped and those past the thousandth are not kept). What every agent's
  prompt carries is bounded by how it is shown instead: a title over 160 characters shows its opening, a list of tasks
  shows the first 400 characters of a line, result or evidence with a pointer to `task get`, which shows the task whole,
  a note over 400 characters shows its opening with a pointer to `note read=<id>`, and 48 pending notes are shown (8
  per author, the oldest evicted). Errors, refusal reasons and commands in tool results are shown whole, up to the
  same 16384-character ceiling. 8 alerts, which expire after 2
  minutes and are cleared when the conflict ends.

## 4. Task lifecycle and harness-owned "done"

```
create (manager)            todo
claim / spawn               doing   (owner set, dependencies and scope checked, leases acquired lazily on write)
worker: done(text)          --> the HARNESS runs the gate:
                                 1. evidence: files the harness saw the agent edit, commands it ran and their exit codes
                                    (a test piped into another command has no exit status of its own: its output's last line is kept)
                                 2. verifier: the configured command (--verify "go test {dirs}") in the agent's workdir
                              pass  -> review (result = the model's text; evidence = what the harness observed)
                              fail  -> doing (the verifier output is returned to the worker for up to two repair retries)
worker stops without done   the same gate runs on its behalf; on failure the worker is sent back to work with the
                            output (twice at most), then the task returns to todo and the manager is told once;
                            a read-only worker whose last answer had no text is first asked for its report (twice
                            at most), since that report is all the manager decides on
manager: accept             done    (re-runs the verifier when configured; a task cannot become done without a pass;
                                     an implementation task whose harness evidence reports no edited file, in a
                                     shared or an isolated run, is refused unless its isolated merge carried a change
                                     or the manager says why none was needed; see below for the tasks not held to it)
manager: reject / reopen    review -> doing with feedback (or todo when the worker is gone); reopen also failed -> todo
manager: fail               failed  (with a typed reason, section 3; its worker, if running, is stopped)
```

Explicit `done` calls and implicit stops share a budget of three failed test
gates per attempt. On the third failure the worker stops, the task returns to
`todo` (or becomes `failed` after `MaxAttempts`), and the manager receives the
command, exit status, and bounded verifier output. Failure counts and evidence
are recorded on the board and survive replay and interruption. A passing
submission or a counted failed attempt resets the repair count. Infrastructure
errors and cancellation do not consume this budget.

Task verification retains up to 256 KiB of raw output from the beginning and end
of the log, with an omission marker when the middle is discarded. Worker feedback
and manager notices summarize that capture and include its retained end.
Task and integration verification share command isolation and environment
scrubbing; credential-like variables and inherited `GIT_*` settings are removed from verifier
environments. Platform limits are listed in [Security](SECURITY.md).

**In an isolated run** (section 14) the gate has a third step. After the evidence and the verifier (run in the worker's
own tree) the harness commits the tree and submits it to the merge queue, which merges it onto the integration tip and
verifies the *merged* result. The task reaches review only when that succeeded (`merged`, or `empty`: nothing to merge),
and `accept` requires that merge record instead of re-running the verifier in a checkout that does not have the work yet.

**What the run leaves in the project.** Agent ids (`fe-1`), board task ids (`T12`) and team mail exist for one run; the
project's history and files are read by people who never saw it. The commit that records a task uses the message the
worker passes as `commit` in `task done` (the project's convention, Conventional Commits when it has none) unless that
message names a team member or a board task; otherwise its subject is the task's title and its body the worker's
result without the sentences that name the team or the board. The task id and, for commits authored by the person,
the agent id ride along only as `Sleipnir-Task:` and `Sleipnir-Agent:` trailers, which the web blame reads. Merge,
handover and salvage commits name the work, never the agent. Before the merge, `done` scans the lines the change adds
(lockfiles excepted) for team member ids and unambiguous board references (`task T12`, `[T12]`) and sends the worker
back once per assignment with each `path:line`; the next `done` goes through, so a reference the worker keeps on
purpose never holds the task. `task deliver` refuses a commit message that names the team or the board.

**The manager's own stop.** The manager's final answer is a stop like any other, and the harness decides whether the
run may end (`swarm.Config.HoldManager`, set for every session that is not interactive: `run`, `swarm`, RL rollouts).
While workers are running, or tasks are in review, doing, blocked or todo, a final answer is vetoed with one short
harness-written reason that lists ids only (`Not finished: running: be-1 (T3), te-1 (T4); in review: T2; not started:
T5. Use wait, accept or reject submissions, and fail tasks you abandon, then give your final answer.`: sorted,
deterministic, at most about 400 characters, the lists shrink before the instruction is cut; a task that waits for an
unfinished dependency is listed apart, as `waiting for dependencies: T5 (after T3)`). A worker that is running
but holds nothing on the board (it handed its task in, the manager accepted it, and it is writing its closing message)
is not unfinished work: the guard waits for it, at most 20 seconds in all, before it decides, instead of spending a veto
and a manager request on it; a worker that outlasts the wait does not hold the answer either (the manager can do
nothing about it), and the run's result still names it. The user's own Stop hooks run
first and either may veto. The agent loop bounds vetoes per run (three), so a manager that will not settle its board is
released: the run ends, its result is followed by a `[harness] Unfinished when the manager stopped: ...` line, and the
person gets a notice (`swarm.hold` and `swarm.unfinished` events). A run that was cancelled, whose budget is spent, or
whose swarm is shut down is never held (those paths end before, or without, consulting the guard).

**Verifying a task on its own work.** `--verify` is one command for every task. In an isolated run a worker's tree holds only its
own changes. A repository-wide command (`go test ./...`) may fail on dependencies that other tasks have not yet merged.
Use scoped verification when independent tasks can be checked separately. `{dirs}` in the command stands for the
directories the task's scope covers (`go test {dirs}` becomes
`go test ./p01 ./p05`; a task with no scope gets the directories its tree has changed (`git status`), and `./...` when there are none; so does one whose scope reaches the top of the repository), for the worker's
gate and for the merge queue's check alike, so each task is verified on its own directories and the merged result on the same
ones. Only plain relative paths are ever inserted (the scope is text a model wrote), and a command without the token is run as it
is. A worker in an isolated tree whose command has no `{dirs}` is told, when it fails, that its tree holds only its own changes
and that failures in files it did not touch may be another task's work: it should block the task and tell the manager instead of
editing them.

Verification results and merge records apply only to the assignment and scope
that produced them. If the manager changes scope while a gate runs, its old
result cannot submit the task, accept it, or spend a verification retry. An
implicitly stopped worker receives a request to finish and verify the current
scope. In isolation, changing scope after submission requires rejection and
resubmission before acceptance can use a new matching merge record.

**Accepting work in which nothing changed.** In a shared or an isolated run, an implementation task whose harness
evidence reports no edited file reached review without work: a worker that stops without `done` is submitted by the gate
as it is. `accept` refuses it and says what was seen, unless, in an isolated run, its merge for the current assignment
carried a change (edits made by commands, which the evidence does not see). The manager rejects it with what is missing,
or, when the task needs no change, accepts it with text that starts `nothing to change:` followed by why; the text is
appended to the result. Planning tasks, pool results (their children carry the work), documentation, tasks of read-only
roles and submissions that carry an agreement are not held to it, and `resolve` closes a task that is no longer needed
without accepting it. Only evidence the harness recorded is judged: every submission through the gate carries it, and a
task an embedder submitted on the board directly, with none, is not refused for it. In a shared tree, work done only by
shell commands is accepted with the `nothing to change:` text.

Evidence is per task. An edit counts for the task the agent is working on (the one it last claimed or was started on),
or, when the edited file is in the scope of exactly one other task it is doing, for that task (a pool task's scope does
not count: its work is its children's); commands count for the task it is working on. A worker that moves to another task
starts that task's record (the event log keeps every call), and one that edits task A, keeps A in doing and claims task B
submits B with B's evidence alone. An agent always keeps the records of the tasks it holds (doing, blocked or in review)
and otherwise those of its last 16 tasks, so a worker that comes back to a task it no longer held (requeued, then
restarted on it) finds the record as it left it only while that record is kept. When it is not, or when another worker
takes the task, the submission shows only what was done since; if that is nothing, `accept` refuses it as above even
though the earlier work is in the tree, and the manager accepts it with `nothing to change:` and the earlier work as the
reason, or rejects it.

Rules for implementation tasks: a task never leaves `doing` for review without the gate; `accept` cannot bypass the verifier, and a verifier
that could not run (error, timeout) is reported as such and is never a pass (nor a failed test); verification is
bounded (a deadline covering scope discovery, queue wait, and execution, and at most `MaxVerifies` runs at once, two by default). A verifier
that ignores cancellation retains its slot until it exits, but cannot hold the caller past the deadline; later callers
can time out waiting for a slot. Output received after the deadline is never a verdict. The evidence attached to a result
is what the harness observed (edited files, the last test command and its exit
status), never what the worker wrote about itself. A test counts only if the program run is a test runner (`echo "go
test ok"` is not one), its status is the command's own (a test piped into `tail` or followed by another command is
reported as masked, with the last line its output printed, or the status the line printed for the test itself when it
echoes it, as in `npm test; echo "exit=$?"` or, for a piped test, `make test | tail; echo "EXIT=${PIPESTATUS[0]}"`, labelled as the line's own and never counted as a pass), and the status comes from the tool's structured result (`Meta.exit_code`), so truncated output
can never turn a failing test into a passing one. Dependencies are enforced on claim **and** on spawn.

### Shared agreements before dependent work

Agents share project context, not conversation histories. For parallel work that
depends on common decisions, the manager creates a task with `kind="plan"` and
assigns it to the role it names: the architect, else a scout or a reviewer. While a planning task is its owner's current
task, the owner changes no file (it keeps a read-only role's reading, research and checks): the agreement is the
deliverable and the harness merges nothing from it, so a file the plan needs (a contract, a schema, shared types) is a work
task of its own, which the architect can take. A planning task holds no writer slot and takes part in no scope overlap. Its owner
gathers input from affected roles and submits a concise contract through
`task(action="done", id="T1", text="contract ready", agreement="...")`.
The contract names interfaces, shared components or abstractions, conventions,
ownership, acceptance criteria, and reference files. Decisions within one role
must also be consistent with contracts used by other roles.

The manager reads the full proposal with `task(action="get", id="T1")`, resolves
objections, and accepts it. Planning tasks require a nonempty agreement and a
read-only owner; they do not run the code verifier, so an existing build failure
cannot block agreement on its repair. A planner that stops without submitting
receives at most two reminders, then its task is requeued or failed under the
attempt limit. Implementation tasks
declare `deps=["T1"]`; neither spawn nor claim can start them before acceptance.
Foundation tasks can sit between planning and implementation. Accepted agreements
are inherited transitively, deduplicated, and copied into protected assignment
context for new, reused, and claiming workers. They survive private compaction
and event-log recovery; they do not depend on the live note buffer. Task data
cannot grant permissions or override user instructions.

An agreement is not refused for its length (a planning task may not write files, so its agreement must have room for a
real contract); 1 MiB is a ceiling for memory only, and combined inherited agreements 16 MiB. The board keeps every
agreement whole. What a dependent's assignment card carries is bounded instead: the opening of each agreement up to
24,000 bytes, cut at a line break, and 48,000 bytes for all of them, with a line saying how much more there is and that
`task get` on the task that made it shows all of it; agreements past that bound are named on one line (the first 200 ids and a count), with `task get` on the assigned task, which lists every inherited agreement whole. A task description is kept whole up to the same 1 MiB ceiling; its
owner's card carries the first 16,000 characters and points to `task get` for the rest. Tasks assigned to one worker,
including blocked work and worktree instructions, must fit 200,000 bytes of assignment text. Compaction preserves
harness assignments up to a fixed 100,000-byte bound, independently of token
estimator calibration. Human instruction token limits remain separate.

Accepted contracts are immutable within an assignment revision. A changed design uses
`task revise` on the existing planning task and reopens affected work. The manager arranges review and resolves design
conflicts; the harness enforces dependency order and context delivery, not the
semantic quality of an agreement. Small independent tasks can proceed directly.
Final review checks the assembled result against the agreement, including
integration tests and rendered inspection where relevant.

### Rigor per task

`task create` takes `rigor` for a top-level work task, so the manager asks for
planning in one word instead of building the chain by hand:

| `rigor` | Tasks the harness creates | The work task |
|---|---|---|
| (none) | the work task | as before |
| `plan` | `Plan: <title>` (kind plan) for the architect, else the scout, else a read-only role the team can staff | depends on the plan and inherits its agreement |
| `reviewed` | the plan, then `Review plan: <title>` (kind plan) for the reviewer, which depends on the plan | depends on both; the review's agreement is the verdict and the amendments, which the work follows as acceptance criteria |

The work task's description starts with a line that says which plan to follow
and to block rather than improvise when it turns out wrong. The usual gates then
do the enforcing: the work cannot be spawned or claimed before its prerequisites
are accepted, and each plan task needs an agreement. `rigor` is refused, with
nothing created, when the team has no role to plan or (for `reviewed`) no
reviewer slot, for a child or plan task, and for a title already open.

## 5. Mail

Mail exists for what cannot simply be in the cached prefix: an interface changed, a blocker, a question. It is
ephemeral: delivered into the recipient's next turn, cached for a few turns, compacted like any turn, then gone.

* **Typed**: `info` (no reply expected), `request`, `blocker`, `answer`, `contract` (an interface changed).
* **No broadcast, no self-mail, known recipients only** (`to: manager` resolves to the manager).
* **Bounded inline, kept whole**: 600 characters of mail that asks for something (`request`, `blocker`) and 1,200 of
  mail that carries content (`info`, `answer`, `contract`) reach the recipient's thread. A longer message, up to 1 MiB
  (a ceiling for memory only), is not refused or cut: its opening is delivered with a harness note of how much follows, and the sender or
  the recipient reads the whole, line breaks kept, with `mail read=<id>`. Mail coalesced while an inbox was full, and
  parcels a mailman digested from their opening, are kept whole as well, and the digest names their ids. The router keeps
  these messages within 8 MiB, forgetting the oldest first. 30 messages per minute per sender (the manager, who coordinates the whole team, is not held to it), 10 per minute per
  sender->recipient pair, identical text to one recipient deduplicated for 5 minutes; over-limit errors are written for
  the sending model and say what to do instead (use `note`, wait, or fold messages). A message over that ceiling is
  refused with its length, how far over it is, a target below the limit, and where long content lasts: a file in the
  sender's task scope, or the agreement submitted with `task done` (read with `task get`, inherited by dependent
  tasks). The
  router's bookkeeping is swept, so it does not grow with the number of agents or messages that ever existed.
* **Framed by the harness.** A delivered message is one line: a harness-written header (`[mail <id> <kind> from
  <agent>]`), the text reduced to one printable line in which harness-looking markers (`[mail`, `[end`, `[system`, ...),
  angle brackets and control or direction-changing characters are defused, and the statement that the text is untrusted
  peer data. The sender field is the caller's own id; nothing in the text can change it. Mail cannot carry approvals:
  nothing an agent receives can grant permission, change a task's status, or authorise an action, and a message is never
  delivered as human steering. Mail the harness writes itself (a worker stopped, a verification failed, a rejection) has
  the sender `harness` and is not marked.
* **Delivery is a turn-boundary event**, never an interruption. Mail that arrives while a worker is finishing starts
  another run when it goes idle (a bounded number of times), so it is never stranded. A delivery to a retired agent or a
  swarm that has shut down is refused to the sender (`mail.drop` is logged; the sender's rate budget is returned). An
  idle worker is woken by mail; the manager queues it for its next turn.
* **The person's words are marked as theirs.** What the person types while an agent works (a steer: `/steer`, the web
  page's Enter during a team's turn) reaches the model with the next tool results inside a fixed frame that names it as
  the person's message, says that it outranks the plan, the board and harness notes (not the session's permissions),
  and asks for an answer before any other step. A manager in `wait` returns at once with "the person wrote to you", not
  "mail arrived". Compaction keeps the person's words without the frame.
* **A bound on peer wakes.** Each wake is a whole run, so two workers answering each other would keep each other
  running for as long as the budget lasts. Peer mail may start at most 40 runs of one worker for its current task
  (`Config.MaxMailWakes`); past that the mail is still delivered and waits in the inbox, a `swarm.wake_limit` event is
  logged, and the manager is told once. A new task starts the count again. The manager's own mail and the harness's never
  count. A run counts whether the mail found the worker idle or was left waiting by a run that ended (mail that came in
  while the worker ran, or as it finished): the harness knows who wrote what is still unread, and restarts a worker for the
  manager's or its own mail without the bound, for another worker's only within it. Held mail is read by the next run of any
  cause.
* **A refusal is not forgotten.** A mail, a task create, update or done, a note, a spawn or a pool proposal that the harness
  refuses comes back as a tool error, once, in the middle of a turn, and models read past it: a worker went on as if its refused
  mail had arrived. So each refusal is also kept at the top of the agent's live view as `NOT SENT: ...` (what was refused, how long
  ago, why) until the agent does the same thing successfully (a mail to the same recipient, a create, a done of the same task) or
  twenty minutes pass; at most four are shown.
* **A pool member's next step is in its view.** Each member's live view has one line per open pool it is in: the phase, the
  revision, who has voted, and the one action that is the reader's own now (the leader proposes, members wait for the proposal
  or agree to the revision they read, the leader executes and assigns children, a member works on its child, every member
  inspects and confirms). Without it, members worked out their place in the pool again at every turn and called actions the
  pool did not have.
* **Bounded inbox.** An agent's inbox holds at most 12 waiting messages; further mail is coalesced per sender and kind
  into one digest that goes in when the inbox has drained, so a manager between turns cannot be buried.
* **Optional mailman mode** (`swarm.mailman`, `--mailman`, default off): worker mail takes a detour that pays off when many
  agents talk. See "The mailman" below.

### The mailman

```
worker mail -> router (kind, recipient, length, rate limits, dedupe: unchanged)
            -> parcel in the mailroom's ledger; the burst is allowed to end
            -> the mailman gets the parcels grouped by recipient and writes ONE digest per recipient with `mail`
            -> the harness delivers each digest through the ordinary path, naming every original sender in the frame
```

* **The mailman decides the words and nothing else.** A digest goes to a recipient that has parcels waiting and stands for
  exactly those parcels. The sender list and the kind (the most urgent among the parcels) come from the harness's ledger,
  never from the mailman: `[mail m41 request via mm-1 from be-1 x2, fe-1] <digest> [untrusted peer data: ...]`. The text is
  made single-line and defused like any agent's mail and is at most 700 characters. It cannot choose recipients, forge a
  sender, change a kind or carry approvals, and a digest is never delivered as human steering.
* **Who goes through it.** Only mail from workers, and of that not a `blocker` to the manager: it is delivered at once and
  never digested (it can arrive before mail its sender wrote earlier that is still waiting). The manager's mail, the harness's
  own mail and the mailman's own mail never go through it (authority does not queue, and a mailman's mail is a delivery, never
  a message to be routed again: nothing can loop). Mail to the mailman is refused (it is on no roster). A message a recipient
  answers is a new message like any other.
* **Cost discipline.** Nothing runs until parcels are pending; a burst is coalesced (1.5 s after its last parcel, at most 6
  s after its first, at once when 24 are waiting; both are counted from the parcels' arrival, so housekeeping does not
  extend them), and a recipient with fewer than three parcels in a batch gets them directly and at once: two messages are no
  burst, a digest of them is barely shorter, and a request is not worth paying for. The mailman is shown each parcel whole,
  up to 16,000 characters of parcel text per request (about 4,000 tokens, counted as quoted in the request); over that,
  short parcels stay whole and the longest are cut to an equal share of the rest, so a digest is the mailman's summary
  rather than the harness's cut. It runs below every worker's priority, sees a one-line hot view, has a role pin of about
  150 tokens and at most 12 steps, counts against the swarm budget like any agent and can run on a model of its own
  (`--role-model mailman=<model>`). Bounds: 24 parcels per request (a configured bound is capped at 66, so each parcel is
  shown at least 240 characters), 200 in the ledger (beyond that mail is delivered directly), one digest per recipient per
  request.
* **A missing mailman costs delay, never mail.** If it is stuck or absent (it could not start, its model failed twice in a row
  and is given up on for a minute, the swarm budget is spent, the swarm is stopping) or a parcel has waited longer than the bound
  (30 s), the harness delivers the parcels directly, exactly as the router would have without a mailman: original sender, kind
  and text, one message each. A parcel whose recipient has been retired is reported to its sender by harness mail, as the router
  would have.
* **Restricted at run time, like every role.** The tool list is the same for every agent; the mailman is refused every swarm
  tool but `mail` (by the tools) and every other tool (the permission requester refuses fs, shell, web and MCP calls, and the
  engine holds the role to the plan profile).
* **The log** keeps the DAG: `mail.send` for each original message (as always) and for each digest, `mail.route` (a parcel was
  taken), `mail.batch` (the mailman was asked about a batch), `mail.digest` (recipient, the original message ids it stands for,
  senders, the frame the recipient saw), `mail.direct` (parcels delivered directly, and why), `mail.mailman` (given up on, or
  back; the person is told when it is given up on). The digest events and the mailman's own model requests are the mailman
  training data: parcels in, digest out.

## 6. Spawning and reuse

`spawn(role, task)` creates a worker on a task card (title, acceptance, scope). The worker needs no briefing: G0-G2
come from the provider's cache. Reusing an idle worker (`spawn ... agent=be-1`) is preferred for follow-up work in the
same area: its notes, spine and thread are warm. **A reused worker always receives the new task card** (and its scope) **as a task
turn** (`core.OriginTask`, a brief plus a `kv.Task` block that holds the card), never silently continues an old one. A task turn is
the harness's, not the person's: compaction never pins it into the worker's `instructions`, and when the turn is folded away the
card replaces the `assignment` section of the worker's notes, so the notes describe the task it has now (an isolated writer's card
keeps its isolation note). A fresh worker's kickoff is a task turn without a card: its notes have held the card since the spawn.

Spawn is one decision under one lock: the agent and writer limits, who owns the task, its dependencies and scope
overlap are checked and applied together, so concurrent spawns, reuses and self-claims cannot exceed a limit or give two
agents one task. A refused spawn leaves nothing behind (no task, no agent, no consumed id). A new worker is registered
(visible to the roster and to mail) only when it is built and assigned.

### Handing a task over

Configured persistent teams refuse fresh-worker handovers: revise the existing task
and reuse its pool. The following compatibility path is available only to library
and training callers that do not enable `Config.PersistentPools`.

`task(action="handover", id="T3", text="...")` moves a doing task to a fresh worker of the same role. Its owner may
call it (a worker whose context has degraded; it must write the summary: what is done, what is left, what it learned),
and so may the manager, for any worker (one that stalled, section 10; the summary is then optional). The harness:

1. stops the owner's run if the manager asked (and waits for it, at most `StuckGrace`), and takes the task out of
   that run, so the run's end cannot requeue it;
2. records the work: in an isolated run it commits the owner's tree and makes the successor's tree at that commit
   (its branch descends from the owner's, so the merge queue of section 14 merges both, scope-checked as one
   submission); in a shared tree the files stay where they are and the owner's recorded edits and last test are noted;
3. writes the successor's assignment: the task card, then a recap (files changed, the commit, attempts and failed
   verifications so far, the last progress line, and the summary framed as another agent's data), all in its private
   notes;
4. moves the task in one board operation (`assign`, with `from` and `assignment_closure: handed_off(successor)`): the
   task stays doing, gets a new `rev`, and keeps its attempts, verification count and agreements;
5. starts the successor, and retires the owner once it holds nothing else (at once, or when its own run ends).

The board operation is the commit point. A failure before it (the tree cannot be committed, the successor cannot be
made, the board changed) removes the successor's agent and tree and leaves the task with its owner; the error says so.
A manager's handover stops the owner's run first: if the handover then fails, the owner is told to carry on with the task and
starts again, and if the run has not ended within the stop grace, the task returns to the board when it does.
A repeated request after it succeeded reports the same successor and changes nothing. In a resumable isolated run the
successor is announced (`agent.prepare`) before its tree exists, so a session that stops after the commit point resumes
it with its tree, as an interrupted spawn is resumed; the recap is not rebuilt then (the resumed worker gets the task
card and the recovery note). `swarm.handover` events record each attempt (`begin`, then `done` or `abort`). A
handover replaces one worker with another and does not consult the agent limit.

Limits, all enforced in code:

| Limit | Default | Why |
|---|---|---|
| workers (running or idle) | `--swarm N` (8 on the command line; config `swarm.max_workers` is the ceiling; 24 for a library caller that sets none) | registration budget; the manager and the mailman are not workers and are not counted |
| writer admission in the shared tree | the team's workers, at least 4 | Checked when spawning or reassigning writers; counts running non-manager workers whose roles may write. Read-only roles are exempt from this check but remain subject to the worker limit. Mail wakeups bypass admission; a running writer woken by mail is counted by later spawn checks. Isolated worktrees bypass the writer admission limit. Scopes and write leases separately constrain file access. |
| swarm budget (USD) | 50 (`swarm.budget_usd`; `--budget-usd`; 0 in your own file or `SLEIPNIR_SWARM_BUDGET_USD=0` removes it) | a stop is an outcome, not a crash. The swarm budget is a ledger over running *and* retired agents; once spent, no request is admitted and running workers are stopped (their tasks return to todo, without counting as an attempt). Its last 10% is kept for finishing the work in hand: from there no new worker run starts (spawn, queued start, handover, automatic restart, retry), each running worker is asked once to commit what works and hand it in, and the manager is told to decide what was handed in and report (`swarm.budget_low`). It is on by default because a swarm can spend many times what one agent does, and a cap that is off is one nobody remembers to set; only you can raise it (a repository's file cannot). The run's header line shows it, and the stop message says how to raise it. A cost that is not a number counts as spent, so a hostile or broken endpoint cannot slip under the limit |
| per-agent budget (USD) | unlimited | `Config.AgentBudgetUSD`, for library users; no configuration key sets it |
| steps per assignment | windows of 60-150 by role, then another while the worker made at least 3 new edits in the last; without them, a few steps to wrap up (hand the task over, or in a persistent pool record where it stands with `task update`, or mark it done) and a stop. The manager and the mailman keep a fixed ceiling, as does every role with `FixedSteps` (RL rollouts, `sleipnir run --max-steps`) | runaway guard that does not stop a worker in the middle of its work; the repetition guard and the budgets end a run that has gone wrong |
| attempts per task | unlimited for configured pools; 3 for embedded callers | configured pools repair the existing task until accepted, cancelled or budget-limited |
| automatic restarts of a worker whose run failed | 2 in a row on the same work, after 5 s and 10 s; without persistent pools, only while the task keeps an attempt for the manager | a failed run does not leave its worker idle on its work until the manager notices (section 10) |
| idle retire | disabled for configured pools; 15 min for embedded callers | persistent members retain their conversations; embedded callers may reclaim idle slots |

## 7. Workspace safety

Layered, cheapest first:

1. **Scopes.** Each task declares the paths it touches (`files`): directories (`src/api`: the directory and everything
   under it), files, and globs (`api/**`, `web/*.tsx`, `src/{a,b}/**`; `**` spans directories, `*` does not), relative to
   the repository root. Overlapping scopes between active *writer* tasks (doing or blocked) are refused at spawn and
   claim, comparing normalised patterns (`src//a`, `./src/a`, `src/../src/a`, absolute paths, case and `\` variants are
   the same directory; `src/a` and `src/ab` are not); read-only roles and reviewers neither take part nor are blocked
   (a reviewer's scope names the work it reviews, `**` for the merged result; its own writes stay held to that scope
   and to the per-file leases). Two scopes
   overlap when some path could lie in both, with `**` aligned as in matching: `**/*.md` overlaps `docs/**` and
   `web/*` (`web/README.md`), not `*.md` with `web/**`, nor `**/*.md` with `**/*.go`. Two globs in one segment
   count as overlapping unless both are `*` and a suffix (`*.md`, `*_test.go`) and neither suffix ends the other.
   A path without a glob also covers what is below it (a directory), unless it names a regular file in the tree:
   `**/*.md` and the file `web/package.json` are disjoint, and a path that does not exist yet keeps the directory
   reading. Scopes are
   **enforced at write time** by the lease guard: an edit outside the scope of the writer's task is rejected with a
   message naming the scope, and raises an alert in the manager's view that names the agent, the task and the file
   (repository paths only, sanitised; one alert per agent, the newest refusal), so the manager can widen the scope
   without first asking which file it was. A worker cannot widen its own scope (only the manager can,
   through `task update files`; a pool's leader can set the scope of a child of its pool nobody has claimed). An agent with no task, or whose task declares no scope, is not restricted.
   A write to the session's scratch directory (`$TMPDIR`), or to the system's temporary directory (`/tmp`) outside the
   workspace, is no edit of the project: no scope, ownership or tree check refuses it and it takes no lease; the permission
   engine judges it by the session's mode. An isolated writer without a tree (a read-only role) still writes nothing.
2. **Write leases** with a TTL and conflict alerts (visible in the hot view of the agents involved; the alert names the
   agents and, in a shared tree, the file's path in the project, cut and cleaned as the scope alert's is; it goes away
   when the lease is released or expires). A manager's lease gives way to a worker's write; a worker's lease holds against everyone.
3. **Content-hash staleness** on every edit: an edit is accepted only if the file is what the agent last read, whichever
   agent changed it since. Correct even if a lease were stolen. A refused edit of a text file of up to 48 KiB carries the
   file's current content, line-numbered, and counts as the read, so the agent makes the change again against it at once.
   A shell command whose output shows a text file of up to 48 KiB whole, byte for byte as it is now (`cat a.go b.go`), counts
   as the read of it too, and so does `cat -n`; a part of it (`head`, clipped output) does not.
4. **Checkpoints** before every write; `/rewind` restores per file, per agent, or everything.
5. **Isolation (optional)**: `swarm.isolation: "worktree"` gives each writer its own git worktree and integrates finished
   trees through a serial, verifying **merge queue**: three-way merge onto the integration tip, structured conflict
   report (files, hunks) returned to the worker whose work conflicted, verify command after each merge, rollback on
   failure. In that mode leases become advisory and the merge queue settles overlaps; section 14 is the whole design.
6. **Role gates**: reviewers and scouts cannot write; the engine denies it.
7. **Role-owned paths** (optional; an RL task's `team.owns`, `swarm.Deps.Owners`): a path owned by roles is written only
   by agents of those roles. The lease guard refuses another agent's write, the manager's included, before scope and
   leases are considered, with a message naming the owning role and how to hand the work to it, a fixed-text alert and
   a `lease` event of action `owner`. In a shared tree the writes a shell command is known to make (a redirection,
   `cp`/`mv`'s destination, `rm`'s operand, `sed -i`'s file, `tee`) are held to the same ownership and task-scope rules
   by the permission engine (`Engine.SetWriteCheck`, `Leases.ShellWriteCheck`), in every mode and without a lease; the
   repository's `.git` directory, the scratch directory and the creation of a directory that leads to the scope
   (`mkdir -p` of a parent) are not checked. What a program writes by itself (a build, a script, an unlisted
   program's operand) is not seen: worktree isolation is the mode that holds every write to the scope. In an isolated
   run the merge queue also refuses a submission that changed a path another role owns, whichever tool changed it,
   and the worker is told to revert those files.
   Scopes are relative to the project root (the repository root, or the session's directory when it is in no
   repository). A refused write names the root and the file's path relative to it, and a `task create` or `spawn`
   whose scope names a directory missing under the root but present under one of the root's own directories says
   which scope would hold it. A catch-up pass whose change lies in a project of its own below the root (a directory
   holding `.git`, `go.mod`, `package.json` or another project marker) is also scoped to that project's `README.md`.

## 8. The hot view and the governor

The **hot view** is the always-fresh part of each agent's prompt: its own status and task, alerts (lease conflicts,
scope violations, stuck workers), related tasks and teammates, pending shared notes. It is personalised, deterministic
and token-capped (900 tokens for workers, 2200 for the manager), it is the only per-request uncached text in the
system, and it costs the same whatever the age of the session: it lists at most 14 tasks (40 for the manager, most
relevant first, at most 3 failed), 30 teammates (64 for the manager), the 8 newest notes and 6 alerts, and selects what
fits the budget in one pass.

Every teammate is accounted for in every view: on a line of its own (role, state, task, activity), or on one line at the
end of the team section that counts the teammates without a line and names the most relevant of them
(`+3 not shown: rv-3, rv-4, sc-1`), so nobody reads a teammate's absence from the view as its absence from the team. That
line names at most 64 teammates and fewer when the budget needs it (down to the count alone); the rest are counted
(`and 6 more`). Relevance decides who gets a line, whose line the budget drops first and who is named first. For a worker
the most relevant are the manager, the members and leader of its pools and the owners of their subtasks, the owners of
the tasks its own depend on or that depend on its own, of its task's parent and children, and of tasks blocked on its
own; then the workers of its role; then everyone else. For the manager they are the workers that wait on it (a task in
review or blocked), then those at work on a task, then idle ones; under budget pressure its teammate lines go before its
task lines, and those teammates are named instead.

How the hot view reaches the model depends on the provider (`docs/CACHE-DESIGN.md`, HotMode): inline at the tail
(default), or, where the provider binds thinking blocks to the exact prefix, as a persisted frozen message
(turn-scoped system messages where the provider has them, otherwise appended only when it changes) so history stays
append-only.

The **warm gate** coordinates requests over a presumed cold prefix, keyed by shared layers, routing shard, and role
layer. The first request is the primer; followers normally wait for response progress or completion, with priority and
timeout exceptions. The gate does not confirm a server cache write. Reuse depends on server routing and cache placement;
independent slots or replicas may still need cold prefills. The **governor** admits requests by priority (manager > workers > background compaction, first come
first served within a priority, with aging so background work is never starved) within the requests-per-minute budget,
honours `Retry-After` up to a ceiling (60 s: an endpoint cannot freeze the swarm), and adapts multiplicatively on 429s
and additively on success; one burst of simultaneous 429s counts as one rate-limit episode. What an endpoint answers is kept
per lane, a model on its endpoint: a 429 pauses and slows that model's requests only, and a waiter whose lane is paused or full
does not hold up the waiters behind it of other models (with one swarm-wide pause, one overloaded model held every member of a
30-worker team, whatever model it ran on). `swarm.model_concurrency` caps the requests in flight to one model; the in-flight cap
of the whole swarm (`swarm.max_concurrent_requests`) defaults to the team's size and four more (manager, mailman, judge,
compaction), and never below 24, so a large team does not queue for slots its endpoints could serve.

## 9. Compaction and epochs across agents

Each agent compacts privately (thread -> spine, notes, masking). Promotion
proposals enter the bounded live note buffer as unverified facts. Automatic
folding of these proposals into shared (G1) context is not implemented; role notes reach later sessions' role
(G2) context through the project memory below.
The embedding API can explicitly replace shared context through `SetShared`;
these updates are serialized and invalidate the affected prefix for every agent.
A worker built during an update receives the newest layer before running.

### Project memory by role

A team session keeps what each worker role learned in a project for the agents of that role in its later sessions
(`internal/lore`). Knowledge climbs a ladder of maturity, and its stage is in the file:

| Stage | How it gets there | Where it lives |
|---|---|---|
| field note | an agent calls `note` with `scope: role` | the live board, for this session only |
| insight | the manager accepts a task of the note's author (or of a member of its pool); the same text saved again in a later session counts one more confirmation (`[insight ×N]`) | `~/.sleipnir/lore/<project>-<hash>/<role>.md` |
| canon | a person marks the line `[canon]` in that file; the harness never promotes to canon | the same file |

At the start of a team session each worker role's file is read once and appended to its role pin (G2) inside a
`<role-lore>` block: canon first, then insights by confirmations, within about 1,500 tokens, framed as data saved by
the harness that may be wrong and that the user's instructions and the code override. Writes during the session do
not change any pin, so the role layer keeps its bytes for the session. A file holds at most 40 items; when it is full
the least confirmed insight, the oldest first, is dropped, and canon is never dropped. Items are single lines of at most
300 characters with control, format and bidirectional characters removed and angle brackets replaced. The file is
plain Markdown: delete a wrong line, reorder lines, or mark one `[canon]` by hand. `--no-memory` neither reads nor
writes it. Each read and save is logged (`lore.load`, `lore.save`).

Compactor patches cannot rewrite harness-owned `instructions` or `assignment`
notes. Accepted prerequisite agreements travel with the assignment. A newly
claimed task is appended at a safe turn boundary and preserved when folded,
without becoming a user instruction. Text in tool output is never promoted as
an instruction.

## 10. Failure handling

| Failure | Behaviour |
|---|---|
| worker stops (crash, panic, provider error, step limit, repetition guard) | the attempt is counted, leases are released and the processes its shell commands left running are ended (as at the end of every run); a worker that holds work is restarted on it by the harness (automatic restarts, below), and otherwise, or past the restarts' bound, its task returns to `todo` (or `failed` after 3 attempts); the manager is told in one line either way; a panic anywhere on the worker's goroutines is contained (the process, the manager and the other workers carry on) |
| worker spends its own budget (`Config.AgentBudgetUSD`) | as a stop above, but never restarted automatically |
| cancelled from outside (Ctrl-C, shutdown, the manager cancelled) | workers are stopped with it; their tasks return to `todo`, no attempt is counted, no notice is sent; an automatic restart that was waiting is called off |
| stuck worker | watchdog: no model or tool event for 10 minutes -> alert; at 20 minutes the run is cancelled (attempt counted) and settled as a stop, so a worker that holds work is restarted on it; a run that ignores the cancel for 30 more seconds is abandoned: the worker is retired and its goroutine left to finish alone. A worker that is waiting for the person to answer a question (an approval prompt, `Swarm.Asking`) is stopped the same way, but the alert and the manager's line name the question, because nobody is at fault in the worker, and it is not restarted (it would ask again) |
| provider outage / 429 / 5xx | retry with backoff inside the request: six attempts, and then, for an endpoint that answered with a status of 500 or more or with 429, more of them every half minute until five minutes have passed since the request first failed (a worker that said nothing for ten is not stuck: each notice counts as a sign of life); the governor slows the whole swarm. Only then does the run end, as a stop with an attempt counted (first row) |
| swarm budget 90% spent | no new worker run starts, running workers are asked once to hand in, the manager is told once to decide and report |
| swarm budget spent | no request is admitted, running workers are stopped, the manager is told once |
| manager finishes | a batch run holds it until the board is settled (section 4); when the bound is reached the run ends and names what was left. In an interactive session workers legitimately outlive the turn and finished work wakes the manager (section 13) |
| shutdown | agents are cancelled and awaited for at most 10 s; nothing new starts afterwards |
| verifier flaky or broken | infra errors (could not run, timed out) are reported as such and never fail a task nor count as a pass; `--verify-repeats N` (on `rl tasks check` and `rl rollout`) requires unanimity |
| forged or hostile mail | defused and framed as data; never grants anything |
| a team that stops making progress | the stall sweep below names it and tells the agent that can act |

### Automatic restarts

A worker whose run fails while it holds work is restarted on that work by the harness, so it is neither left idle with its
task nor shown as failed while nothing would change that until the manager acts. The work it holds is a task in `doing`,
the pool task it leads, or, when it holds no task, its place in an open pool (a member that waits for its pool's next phase).

* **Which stops.** A crash, a provider error, the step limit, the repetition guard, responses cut off by the output limit,
  and the watchdog's stop of a worker that showed no sign of life. Never a run that was interrupted (a shutdown, the person,
  the manager's revise or `fail`), a stop of the harness that is no failure (a handover, a merge that could not run), a run that
  spent its own budget or the swarm's, a watchdog stop of a worker that was waiting for the person's answer (a restart would
  ask again), a step-limit stop under `FixedSteps` (the limit is a ceiling on the assignment there), a worker that is to be
  retired, or one that holds nothing.
* **The work stays the worker's.** A task it holds stays in `doing` with the same owner and a new `rev`, its failed attempt
  counted in place (the `retry in place` transition, section 3); nobody else can claim it in the meantime. A pool task it
  leads is unchanged.
* **Bounded.** At most 2 restarts in a row of one worker on the same work, the first after 5 seconds and the second after
  10 (the supervisor starts a restart on its first pass after that time). A run that ends on its own starts a new row. Without
  persistent pools a task is restarted on only while the restarted run, if it failed too, would leave the task an attempt for
  the manager to give to another worker (`MaxAttempts`; with the default of 3, one restart). Past the bound the stop is settled
  as before: the task returns to `todo` (in a persistent pool the repair pass restarts its last owner on it), a pool leader's
  stop asks the manager to resume the pool, and the worker shows as failed.
* **What each side is told.** The manager gets one line per stop: that the worker stopped, why, that the harness restarts it
  (restart n of 2) and what it keeps, so that it does not reassign the work or start another worker for it; past the bound,
  the usual line ends by saying how many restarts were made. The restarted run starts with harness mail that says why the
  last run stopped, what the worker still holds, and what to do differently: after the step limit, that the run has a fresh
  step allowance and should make the next concrete change or record where the task stands; after the repetition guard, to
  take a different approach; after the watchdog, not to run a hanging command the same way again.
* **What the interfaces show.** The run's `agent.end` says it failed (the feed records the stop); the worker's state that
  follows is `idle`, line `restarting: <why>`, until the restarted run starts, so neither interface shows it as stuck. A worker
  whose failed run is not restarted keeps the `failed` state. The manager's stop guard and its `wait` count a worker whose
  restart is waiting as one at work.
* **Called off.** An interrupt of the team or a spent swarm budget calls off the restarts that wait: the tasks they kept go
  back to `todo` (their attempt was counted when the run failed) and the worker shows as failed. A restart whose work has left
  the worker meanwhile (reassigned, handed over, revised, failed, or a pool that closed) starts nothing, and the worker shows
  as `idle`: what it held is in other hands or closed, so it is free.

`swarm.restart` events record each restart: `scheduled` (n, max, tasks, pool, why), `start`, `dropped` (reason) and
`exhausted` (the bound stopped one more).

### Named stalls

The watchdog catches a worker that shows no sign of life; the repetition guard catches a model repeating one failing
call. The stall sweep, on every supervisor tick, catches a team that is busy but not advancing. It reads the board,
the roster and per-agent turn counters (a turn is one model response), never model text, so the same state gives the
same findings; `idle_capacity`, `review_overrun` and `task_overrun` alone also read the clock (how long workers have been idle, how long a review and the work it reviews ran, how long a worker has held its task):

| Kind | Holds when | Told |
|---|---|---|
| `claimed_no_progress` | a running worker owns a doing task and has taken `StallTurns` turns without a progress call: a successful call of a tool that is neither read-only nor a coordination tool (an edit, a test run, a command that may change files), or task `update`, `block`, `done`, `resume`, `claim` or `handover`. A shell command that only reads and prints is not one: every command of the line is on the permission engine's read-only allowlist (`cat`, `sed -n`, `grep`, `find` without `-exec`, `git log`, `cd`, `echo`), no assignment steers what runs, and no redirection writes a file (`perm.ReadsOnly`); a test or check run (`go test`, `npm test`, `pytest`, `go vet`) is progress. A new assignment restarts the count. A reviewer's review (not a planning task) is reading, so it is held to `review_overrun` instead | the worker |
| `manager_waiting_on_idle` | the manager's wait was refused (section 2) because no worker runs and work remains, and its latest coordination call is still `wait` | the manager, by the refusal itself |
| `orphaned_task` | a doing or blocked task, or a todo task reserved for an agent, is owned by an agent that is not on the team, on two consecutive sweeps (a spawn in progress is not one) | the manager |
| `blocked_cycle` | blocked tasks' `blocked_on` targets lead back to themselves; one finding per cycle, named by its lowest task id | the manager |
| `review_starved` | a task has waited in review for `StallTurns` manager turns, or for 5 minutes, without the manager naming it in a task call | the manager |
| `review_overrun` | a running reviewer's task (not a planning task) has run, since its assignment began, longer than the work it reviews took to build: the longest of the merges no accepted review covers yet (each from the first run that held its task to its submission: the wait for the manager's decision is not build time), and at least 10 minutes. A pooled review's parent is not held to it: each part is a review task of its own, held to the bound, and the parent's time is theirs plus the reconcile. The bound follows the work, so a review of a day's work may take hours and a review of a fix may not | the reviewer (write the report with what it has: findings so far, what was checked and found fine, what was not reached) |
| `task_overrun` | a running worker that is not a reviewer has held its current assignment (a doing task that is not a pool's) for longer than `TaskTimeout` (default 90 minutes), from when the assignment began and not counting the time the task waited blocked (from its block to its resume) nor, across a resume, the time the team was not running (from the previous run's last board op), whatever it does meanwhile: a worker that keeps editing or re-running tests on a task it will not finish is busy by every other measure | the worker (finish with what works and name what is left, hand the task over, or block it on what it waits for) |
| `idle_capacity` | in a configured team, the manager waits while at least one worker runs, a task is still open, and at least half of the workers, and two or more, have been idle for 15 minutes owning no open task (none reserved, in progress, blocked or in review), and the workers at work are not all read-only roles, on docs tasks, or finishing a turn with no open task (then the team waits for a verdict on finished work, and idle writers are expected); once raised it holds while that is so, whether the manager is still waiting or not | the manager (who is free, once, and at most once in 30 minutes however often the finding clears and is raised again; it decides whether the objective needs more than the open tasks) |

`StallTurns` is `swarm.Config.StallTurns` (default 12; negative turns the two turn-based kinds off). A finding is
raised once while its condition holds: a `swarm.stall` event (`action: raise`) and one harness mail ("Stall check: ...",
ids and counts only) that says what would end it. The mail is dropped unread when its finding no longer holds by the time
its recipient takes it: a sweep cleared it, it was raised again (the new raise has its own mail), or its task was decided
while the mail waited for the recipient's next turn. A full inbox keeps such mail whole instead of folding it into the
digest, so it is still checked when it is taken. `idle_capacity` is the exception: the manager gets at most one mail
about it, first nudge or escalation diagnosis, in 30 minutes, so a raise inside that period is logged without a mail. When the condition no longer holds the finding clears itself
(`action: clear`); it can be raised again only after that. The sweep recovers nothing on its own: it names the
condition and the agent that can act (by handing a task over, failing it with a reason, resuming one side of a
cycle, or reviewing), with one exception below. `Swarm.Stalls` lists the findings that hold, `Swarm.StallCounts` how many of each kind were
raised; `sleipnir friction` reports them under `swarm.stall`.

The manager is the team's diagnosis owner. Every finding in the table that still holds ten minutes after it was raised
(whoever it was first sent to was told, and nothing changed) is escalated to the manager once: a `swarm.stall` event (`action: escalate`, with `held_s`)
and a "Stall diagnosis" message that carries what the harness knows about it: the task's status, owner, attempts,
failed verifications and `blocked_on`, its last progress line quoted as the agent's words, the agent's state, who was
told, and the decisions that end that kind of stall (in a team of persistent pools, without a handover). A finding that
clears and is raised later starts a new clock. Until a diagnosis reaches a running manager whole (not coalesced into a full inbox) nothing counts as escalated:
a finding that is due waits, and the first sweep after the manager starts (or after a failed delivery) sends it.

A finding about a worker's own run (`claimed_no_progress`, `review_overrun`, `task_overrun`) that still holds `StallStop`
(default 20 minutes; negative turns it off) after it was escalated is ended by the harness: the worker's run is cancelled with
the reason "stopped by the harness: KIND on TASK held for N minutes", its tasks go back to `todo` with the attempt counted (a
task stopped `MaxAttempts` times fails), the harness does not restart the worker on them on its own, and the manager is told
in one line. The diagnosis says so ahead of time. A `swarm.stall` event with `action: stop` (and `held_s`) and an
`agent.stop` event (`by: harness`) record it; each finding stops its worker once. A run that ignores the cancellation is
abandoned after `StuckGrace`, as a run the watchdog cancelled is. So no worker's task runs past roughly
`TaskTimeout` + 10 minutes + `StallStop` (two hours by default) without the person or the manager choosing that.

The person can stop a worker at any time: `/agents stop ID` in either interface, or ■ Stop in a working agent's drawer
of the web interface (`Swarm.StopAgent`). It settles the run the same way, with the reason "stopped by the person" and an
`agent.stop` event with `by: person`.

The person can also stop the whole team (`Swarm.StopAll`): `/agents stop all` in either interface, ■ Stop all or Stop the run
in the web interface (`POST /api/sessions/{id}/stop`), or a message that does nothing but ask for it ("stop", "stop all your
agents", "STOP ALL TASKS": `swarm.StopRequest`, which leaves steering such as "stop the agents from writing tests", a negation
or the stop of one named agent to the manager). The stop does not depend on the manager: its turn ends, every running worker is
stopped without an attempt counted, the restarts that wait and the queued spawns are called off, every open task (`todo`,
`doing`, `review`, `blocked`) is failed with the closure `canceled` and the note "stopped by the person", and the docs pass and
the review gate let go of the work merged before the stop. Until the person's next goal, nothing starts: a worker run of any
kind is refused, as are an automatic manager run, `spawn` (`ErrStopped`) and the task actions that start or reopen work; the
stop guard does not veto the manager's answer, and a standing goal pauses ("you stopped the team"). A `swarm.stop` event
records the stop (`phase: stopped`, with `workers`, `canceled`, `queued`, `turn`) and its end (`phase: lifted`), and the manager
gets one harness note with what was stopped and the person's words.

Workers receive mail queued during a failed run when they restart, before their
next model request. New mail received during the failed run can trigger one
restart, subject to the existing peer-mail wake limit. Previously unread mail
does not trigger repeated failed runs; cancellation and explicit harness stops
do not restart workers this way. Error notices also cover failures after task
submission, while submitted work and newer task assignments remain intact.

## 11. Observability

Every operation is an event: `agent.spawn` and `agent.assign` (a reused worker), `agent.state` (status changes),
`agent.end`, `agent.panic`, `board.op`, `mail.send`/`mail.deliver`/`mail.drop`, `lease` (acquire, conflict, scope,
owner, overlap, release), `governor` (rate-limit episodes), `swarm.budget_low` (the budget's reserve reached), `swarm.budget`, `swarm.hold`/`swarm.unfinished` (the manager's stop guard), `swarm.stop` (the person stopped the team),
`swarm.wake`/`swarm.wake.paused` (waking an idle manager), `swarm.wake_limit` (peer mail stopped waking a worker),
`swarm.stall` (a named stall raised or cleared, section 10), `swarm.restart` (an automatic restart of a worker whose run
failed: `scheduled`, `start`, `dropped`, `exhausted`; section 10), `swarm.handover` (a handover's `begin`, `done` or `abort`,
section 6), `mail.route`/`mail.batch`/`mail.digest`/`mail.direct`/`mail.mailman` (mailman
mode, section 5), `workspace.create`/`remove`/`prune`/`commit`/`reset` and
`merge.queued`/`merged`/`conflict`/`verify_failed`/`rolled_back`/`rejected`/`fast_forward` (worktree isolation; the
workspace layer emits them), `task.merge` (one submission's outcome, per task) and `swarm.integration` (the result reaching
the checkout, or not), compaction and cache events. A `board.op` names its operation
(`create`, `claim`, `assign`, `reserve`, `update`, `scope`, `finish`, `block`, `resume`, `requeue`, `agent`, `agent-remove`,
`note`, `notes-take`, `alert`, `alert-clear`, `alert-expire`), the new version, and its operands (the task's status,
owner, line, result, evidence, attempts, rev, scope, closure and blocked_on, plus title, description, role and
dependencies at creation; for a handover's `assign`, the predecessor `from` and the `assignment_closure`; an agent's
whole status; a note's text and scope), and events keep the order of the versions. `sleipnir inspect` shows the live board,
per-agent context and hit ratio, mail and lease activity, and compaction timelines; the same log is the RL training
corpus (`docs/TRAINING-DATA.md`), where the swarm's DAG (spawn, mail, compaction edges) is preserved.

## 12. Not implemented, and known gaps

**Where the implementation differs from the design that section 5 first described.**

* The mailman does not pick recipients. The first description had it "deduplicate, digest bursts and pick recipients"; it
  writes digests only. A recipient is whoever the sender named, so a manipulated mailman can reword and omit, but cannot
  redirect mail or deliver to an agent the parcels were not for.
* Mail to the manager is routed through it like any worker's mail (only mail *from* the manager and the harness bypasses), so a
  worker's blocker reaches the manager after the quiet period and a mailman round, not at once; a lone message is delivered after
  the quiet period without a round. The delay is bounded (6 s to gather, 30 s at most) and is the price of digests.
* The mailman is one agent for the session, made on first use, with a thread of its own that the ordinary compaction keeps in
  check; it is not one agent per batch.
* The timings and bounds (quiet period, batch size, ledger size, digest length, the bound) are `swarm.Config` fields with
  defaults; only the switch is a configuration key.
* Its model is `--role-model mailman=<model>`, else `models.roles.mailman` in the configuration, else the session's.

**Resuming a board.** `ReplayBoard` rebuilds tasks (closures included), the roster and pending notes exactly from the
`board.op` events (a test holds it to that). Resuming a team session (`internal/session`) replays the log with it at
startup and restores configured teams through `Swarm.RestoreTeam`: workers return
idle with their conversations and reserved tasks, and isolated workers reconnect
their private trees (section 14). Unconfigured embedded sessions use `Board.Restore`. Alerts and stall findings are
transient and are not rebuilt; the sweep finds a stall again if it still holds.

**Not implemented.**

* Automatic recovery from a named stall: the sweep names it and nudges the agent that can act; it does not hand over,
  requeue or fail anything itself.
* On a cold prefix a higher-priority follower (the manager) can wait behind a worker-priority primer, because the warm
  gate is entered before the governor; the fix belongs in the agent's request path or the gate.
* Embedded callers without persistent pools retain the bounded stop-veto behavior.
  Configured teams continue the same manager context while work remains.
* Worktree isolation (section 14) has residual gaps of its own, listed there.

## 13. The manager between turns (interactive sessions)

In `sleipnir chat --swarm N` a person talks to the manager between turns and workers outlive a turn: the session sets
`Interactive`, so the manager is not held, the swarm runs for the life of the session (not of one turn's context: the chat
loop cancels that when a turn ends; Ctrl-C still cancels the turn and, through `RunManager`, its workers), and
`swarm.Config.WakeManager` is on. When the manager is idle and something happens that it has not seen (a worker finished,
failed or stopped, a task reached review, mail arrived for it), the swarm starts one manager run:

* **Coalesced.** A burst of events starts one run: the timer restarts on each event (1.5 s quiet, at most 10 s after the
  first). What counts as news is the board compared with the one the manager's newest request showed it, so nothing it
  already saw wakes it, and an event with nothing behind it starts no run.
* **Never concurrent, never after the end.** No run starts while the manager is running (it sees the board itself; mail that
  lands after its last drain wakes it when the run ends), after `Shutdown`, or once the swarm budget is spent
  (`--budget-usd` still applies to the wake run like any other).
* **Bounded.** At most 8 automatic runs between two human inputs (`RunManager`, or steering sent with `Session.Send`); the
  person is told once when the bound is reached (`swarm.wake.paused`) and the count starts again when they write.
* **Stopped by the person, started again by the person.** Ctrl-C or Esc on a turn stops the workers and puts their tasks back to todo, and
  that is the one change of the board the manager is not woken for: no automatic run starts until the person writes again (it did, a
  second and a half later, and the team went back to work in a chat that had just been stopped). And a goal the person types while the
  manager is in a run the harness started (a wake) ends that run, leaving the workers alone, and has the manager: it is not answered
  "the manager is already running".
* **Harness-written and inert.** The note (`While you were idle: T1 is in review (be-1); T2 failed; mail is waiting for you.
  Check the board, ...`) holds ids and status words only, never text an agent wrote. It arrives as harness mail, not as a user
  turn: a user turn would be folded by compaction into the manager's `instructions` as something the person asked for, once
  per wake. It is shown to the person through the session sink (level `wake`) and logged (`swarm.wake`).

## 14. Worktree isolation

`swarm.isolation` is `"none"` (the default; `"shared"` is the same thing under its older name) or `"worktree"`.
`sleipnir run|swarm|chat --isolation none|worktree` overrides it for one session, `SLEIPNIR_SWARM_ISOLATION` sets it from the
environment, `sleipnir config` prints the effective value and the layer that set it, and `--commit` (worktree only) changes what
the end of the run does (below). A project's config file may turn isolation on (it only reduces risk) but nothing in the
configuration can choose where the trees go. Isolation applies to swarms: a single agent asked for it in so many words is an
error, one under a configuration that isolates swarms just runs.

**Preconditions, refused up front with the reason** (before a model is contacted): a git repository with a work tree whose root
is the project root, at least one commit, git on the path; with `--commit`, a clean checkout on a branch. Nothing is created in
the repository.

**Trees.** Every *writer* gets `<state>/worktrees/<session id>/<agent>` on branch `sleipnir/<session id>/<agent>`,
created at the integration tip when the worker is spawned (`internal/workspace`). `<state>` is the data directory
(`$SLEIPNIR_HOME`, else `~/.sleipnir`). These trees retain unfinished work between runs and go when their session is deleted
(`sessions prune`, a delete in the page, or the storage cleanup of `docs/STORAGE.md`), which commits their edits onto their
branches first. The rest of the data directory is protected (every write there asks); a session's own trees are its agents'
workspace and are left out of that protection, while the project's own rules (`Edit(./.sleipnir/**)` and the like) hold inside
each tree. Sessions of earlier versions keep their trees in `<cache>/sleipnir/worktrees`, `<cache>` being the platform's per-user
cache directory (`$XDG_CACHE_HOME`, or `~/.cache`, on Unix), until they are deleted; they resume from there.
The trees start from what the person sees now, *uncommitted edits included* (a
snapshot commit that no branch of theirs points at), and the result is applied on top of exactly that. A session started in
a subdirectory keeps its writers in the same subdirectory of their trees. The manager
also has a writable private tree; direct edits pass verification and the merge queue
before publication or completion. Reviewers and scouts read the shared checkout,
which holds a task's work after it is applied, or inspect merged work with
`git show <commit>` (the commit is in the task's evidence).
Read-only workers' live context names the integration branch and directs them to
read it with `git show`, `git ls-tree` or `git diff`. Resuming their tasks does not
refresh the original checkout; review does not wait for that checkout to change.

**Nothing in the prompt names a tree.** The tools print paths relative to the working directory, which are the project's
paths, and the isolation card (`Isolation: your working directory is a private git worktree ...`, which says what the
harness will do with the work) is appended to the worker's private assignment note, never to a shared layer. The card says
that the harness does the version control (it commits and merges a writer's work when it calls task done), that a worker does
not fetch, pull, merge, rebase, cherry-pick or commit, that teammates' accepted work is in its tree at its next task, and
names the session's integration branch for reading merged work at any time (`git show sleipnir/<session>/_integration:<path>`,
and `git log`, `git diff`, `git ls-tree` of it), which needs no approval. The branch name is the same for every worker of a
session and appears in private writer notes and read-only workers' live context. The bytes of
G0, G1 and G2 do not change; private notes and the uncached live tail carry the isolation guidance.

**Confinement is enforced, not conventional.** The permission engine confines every writer to its own tree
(`perm.Engine.Confine`): whatever it reads or writes inside the workspace (the checkout, another agent's tree) outside its
own is a hard deny that no rule and no mode (bypass included) lifts, judged on resolved paths and covering shell commands as
well as the file tools. And every rule that is relative to the workspace (`Edit(./.sleipnir/**)`, `Deny(Read(./secrets/**))`,
a floating `Allow`) applies inside each tree as it does in the checkout (`perm.Config.TreeParents`): the work reaches the
checkout by a merge, so a rule that guarded only the checkout would guard nothing. The lease guard still enforces task scopes.
The one exception is a read of a file git does not track in the checkout (`perm.Config.Ignored`, answered by
`git ls-files --error-unmatch`): a tree is made from the commits, so such a file (a data set, assets, a local input, a research
run's brief written after the trees) may exist nowhere else, and reading it is allowed; writing it is not. A refusal names the path's place (the checkout, another agent's tree), says why, and for a project file names
the same file in the agent's own tree. Policy refusals count toward the repetition guard in every run, so an agent that respells a
refused path is told to stop at the third and stopped at the tenth.

**Leases become advisory.** Nobody can block anybody, so the writer cap and the scope-overlap refusal are lifted. Two writers
touching the same repository-relative path raise the usual alert, which names the agents and never the file, and warns of a
merge conflict. A scope still says which files a task may touch, and the merge queue enforces it on the commit, against the
files other work in flight claims: a file outside the task's scope that no other task held by another agent and doing or blocked
names in its scope (nor a pool parent the agent is not a member of) is written and merged with the task. A shared test helper, a
`.gitignore` or a module file that many tasks need and none owns was refused to each of them in turn, and every refusal cost a
mail to the manager and a scope change; in a tree of its own such a file can collide with nobody but textually, and the queue
settles that as a conflict. A file that work in flight does claim is refused as before, at the write and at the merge. A dependency
lockfile that a build tool regenerates (`Cargo.lock`, `package-lock.json`, `npm-shrinkwrap.json`, `pnpm-lock.yaml`,
`yarn.lock`, `bun.lockb`, `go.sum`, `poetry.lock`, `uv.lock`, `Gemfile.lock`, `composer.lock`, at any depth) does not count
against either the task's own scope or a pool parent's scope: a documentation task that ran `cargo` still merges with the `Cargo.lock` the run rewrote. The lockfile is
merged like any other file, so a conflicting change comes back as a conflict, and a path another role owns is still refused.

**The manager is told** in its private notes (never a shared layer) that writers work in private worktrees, that the checkout does
not show their work until the run ends, that the harness then applies the result (never something to ask the user to merge), and that
a task's evidence names its merge: without it a real manager told the user the verified work lived on the integration branch and
had to be merged by hand.

**`done` continues into the queue** (section 4). The harness commits the tree and submits it; the queue is serial, merges onto
the integration tip and runs the verifier (`--verify`) on the merged result, and moves the integration branch only if it passes.

**Submissions that wait are verified together.** The queue is serial and the verifier dominates its time, so verifying each
submission on its own caps a team at one merge per verification, however many writers it has: a 30-worker team with a
three-minute verifier landed about twenty tasks an hour and its workers waited in the queue. When several submissions are waiting
as the queue's turn comes, up to `swarm.merge_batch` (8) of them, in arrival order, are merged onto the tip one after another and
the combined result is verified once. A pass lands them all (each keeps its own merge commit, and the branch moves once, to the
verified tip); a failure leaves the tip as it was and splits the batch in halves that are tried again in order, down to a single
submission, which is judged exactly as without batching. So a bad submission is still sent back with the verifier's output, and the
good ones land without it. Submissions are batched when their verify commands are the same, or when `{dirs}` expands to different
directories for each: the batch then runs the command over the union of their scopes (a submission of a task with no scope is not
combined that way). Nothing a batch that was split did is counted or logged; its parts are. `merge.batch` records each batch: its
tasks, how many merged, and whether it passed or was split.

The harness's commit of a worker's tree (at `done`, at a handover, and when `sessions prune` salvages edits) records every
change except untracked files inside a dependency store: a directory named `node_modules`, `bower_components`, `.next`,
`.turbo`, `.parcel-cache`, `.venv`, `venv`, `__pycache__`, `.pytest_cache`, `.mypy_cache` or `.gradle`, at any depth
(`gitx.DependencyStores`), and new untracked files that a build wrote (a native executable or compiled object: ELF,
Mach-O, a Java class, or a PE with an executable's name or mode), which stay in the tree untracked. The signature is a heuristic: it cannot tell a build's output from a binary fixture the task means to add, so such a
fixture is kept by staging it (`git add`); a staged or tracked file is committed as usual. An `npm install` or a virtual environment in a project whose `.gitignore` does not cover it stays in
the worker's tree while that tree exists and never reaches the integration branch (`sessions prune` deletes the tree after
salvaging, so the store goes with it); those files are not held to the size and nested-repository checks
either. Files the project already tracks inside such a directory are committed as usual, and generic names a project may use
for its own output (`build`, `dist`, `target`, `bin`, `vendor`) are not treated as stores. A commit a worker makes itself with
`git commit` records what it staged.

| Outcome | What happens |
|---|---|
| `merged` | the task proceeds to review (its evidence names the integration commit) |
| `empty` | nothing to merge (no changes): reported as such, and the task proceeds |
| `conflict` | back to the worker with the conflicting files and hunks; the integration tip is merged into its tree, so the markers are in its files (`ours` is its own version) |
| `verify_failed` | back to the worker with the verifier's output; its tree now holds the merged state, so the failure reproduces there |
| `rejected` | back to the worker with the reason: outside its scope, an oversized file, a nested repository, unresolved markers |
| could not run | the merge or the verifier failed to give a verdict (git error, timeout): reported as an infrastructure problem, never as a failed test. A `done` call is answered with the error and the worker retries or blocks; a worker that stopped without calling `done` has its task sent to review marked NOT MERGED, which `accept` refuses |

A bounce is rework like any other: after `MaxAttempts` (3) the task returns to `todo`, the worker is stopped and the manager is
told once. A worker sees other agents' work only when it is merged: a new worker starts from the integration tip, and a reused
worker, a resumed task and a bounced worker have their tree brought up to it. Every successful isolated `task claim` refreshes
the checkout, including a repeated claim while the same task is already doing. If the manager resumes a still-active worker,
the refresh is deferred to that worker's next `task claim`, including a claim of the same task. The worker receives a notice
to claim and re-read before continuing; its checkout is not changed underneath an active tool call. Nothing else crosses between trees, and there is
no new tool: a worker that needs merged work blocks its task and says what it needs, as before. The one exception is a
handover (section 6): the owner's tree is committed on its own branch and the successor's tree starts at that commit, so
unmerged work moves with the task. It reaches the integration branch only through the successor's `done`, like any
other work; the owner's tree is removed when it retires, since its commits are on the successor's branch.

**The end of the run.** When the manager stops (each turn of a chat session, the end of a batch run) the harness applies what
has been merged to the person's checkout, incrementally (`swarm.integration`; the person is told at level `integrate`):

* by default as **uncommitted changes** (a patch onto the working tree), exactly what a shared-tree run leaves behind, recorded
  in the checkpoint store first so `/rewind` undoes it;
* with `--commit` as **commits on the current branch** (a fast-forward to the integration tip; it needs a clean checkout, and
  fails without changing anything if the branch moved).

If applying fails (the person edited the same files meanwhile) nothing is changed, the integration branch stays, and the
report says which branch and the one command that gets the result (`git diff --binary <base> <branch> | git apply --3way`, or
`git merge <branch>` with `--commit`). `Session.Finish` ends the run (also called by `Close`): it stops the swarm, applies what
remains and closes the temporary integration tree. Worker trees and the original base
and integration references remain available for `--resume`. The CLI prints the report
(`integration: ...`, and under `"integration"` in `--json`).

**Pushing progress.** With `swarm.push_progress` (default false: it publishes the work) every move of the integration branch is pushed, in the
background, to the checkout's push remote (the branch's push remote, else `origin`) as the branch
`sleipnir/<topic>-<session suffix>`, named at the first push after what the work is (a slug of the standing goal's
objective, else of the first merged commit's subject; `sleipnir/<session>/_integration` when neither gives one) and
the last six characters of the session id, so verified work survives the loss of the machine long before the run ends. Pushes run
one at a time and coalesce to the newest tip; they use the person's own git credentials, never prompt, skip `pre-push`
hooks, and never write any branch but that one. The first push and a push that recovers are announced at level `delivery`;
a failure is announced once (level `warn`) and retried after the next merge; every attempt is logged (`swarm.progress_push`).
A resumed session pushes its tip at start. Without a push remote nothing is pushed. A team that started from a snapshot of
uncommitted work pushes nothing during the run when that snapshot added a file whose name says it holds credentials (`.env`,
a private key, `.npmrc`): the pushed history would carry it. The person is told once (level `warn`), and the work is applied
to the checkout at the end as usual.

**Recovery.** A stopped or killed session keeps its worker trees, including uncommitted
edits. Startup cleanup skips namespaces with a `sleipnir/<session>/_resume` recovery
reference, as well as trees whose owners are alive or cannot be verified as stopped.
Resume restores workers as idle and reserves their unfinished tasks. It uses the original
base and applies only changes beyond the recorded integration position. An interrupted
application is reconciled against recorded before/after contents; ambiguous edits are
preserved and reported. [Session recovery](EXTENDING.md#6-sessions-list-resume-continue)

`sleipnir sessions prune` previews removal without changing anything. With `--yes`, it
locks each selected session, salvages worker edits into commits, removes its cache trees
and history, and keeps branches containing unique work. A live session is never removed
based solely on the age of its log. Legacy tree namespaces without recovery references
retain the startup salvage behavior.

**Costs.** One checkout per writer (disk and the time of `git worktree add`, paid at spawn), one verifier run per merge (in the
integration tree, serial), and a worker that finishes second can be sent back. In exchange the writer cap and the scope-overlap
refusal are gone, and a shared tree's races cannot happen.

**Residual gaps.**

* Work is merged before it is reviewed, and there is no revert: a task the manager then rejects, reopens or fails keeps its
  merged work on the integration branch (a rejected task's worker resubmits on top of it). The manager sees the merge in the
  task's evidence and can have a worker undo it.
* Reviewers and scouts read the person's checkout, which lacks unapplied merged work until the manager stops; they can read a
  task's work with `git show` on the commit its evidence names.
* The verifier that runs on merges is the `--verify` command. Without one the queue only serialises and detects conflicts. In a
  chat session `--verify` is now accepted (it was not before).
* A project whose root is not the repository's root (a `.sleipnir/` directory in a subdirectory of a larger repository) cannot
  be isolated; run from the repository root.
* Trees are made with `git worktree`: submodules are not initialised in them and ignored files (build output, `node_modules`,
  `.env`) are absent, so a verifier that needs them fails in the tree until the worker makes them; a project that cannot be
  built from a clean checkout is a poor fit.
* A worker that links a dependency store into its tree instead of installing it (`ln -s ../app/node_modules`) would test
  against the code the link reaches: a workspace package or an editable install in the main checkout, not its own edits. The
  gate therefore does not run the verifier in a tree where a dependency store (`gitx.DependencyStores`, up to four levels
  deep) is a symlink resolving outside the tree; it fails the run with the links it found and asks for an install inside the
  checkout (`workspace.EscapingStores`).
* Symlink-heavy or very large repositories pay the checkout cost per writer; there is no sparse checkout by scope yet.
* The inspector does not show trees or the queue yet (the events are in the log).
