# GitHub delivery

Each objective can independently enable **Auto-fix CI** (failed checks and review findings) and **Auto-merge**,
the two switches under the web page's message box. Delivery publishes, so it needs full GitHub access, the `github` git mode
(`--git github` or `permissions.git`; see [Configuration](CONFIGURATION.md)); in the default `local` mode (Off) and in `fork`
mode (Fork only) the switches are off with `Needs full GitHub access` beside them, the objective runs without delivery, and
`/delivery fix`, `merge` or `both` is refused with the flag that allows it. The terminal equivalents are `--auto-fix`, `--auto-merge`
and `/delivery fix|merge|both|off`. These choices apply to messages and standing goals, including `/goal TEXT`, and stand until
they are changed: a message that carries no switches of its own runs with them.
`gh` must be installed and authenticated for the repository.

Every push, pull request, comment and review delivery makes passes the publish guard ([Configuration](CONFIGURATION.md), `permissions.git`):
commit messages, PR titles and bodies, replies, branch names and the added lines of pushed commits may not carry the person's
messages, their home path or login name, their other email addresses, session or agent ids, or Sleipnir trailers, and pushed commits
may not add harness records or ignored files. The delivery prompts ask for timeless, impersonal text; a refusal names what to
reword.

Windows delivery is currently unsupported: the existing Windows hard path
protection classifies PR URL arguments as unsupported streams/device paths and
refuses them even in bypass mode. Delivery on Windows requires addressing that
URL/path classification first; do not disable permission protections to work
around it.

PR discovery requires a working branch with an intended Git push remote and exactly
one push URL. Configure the branch's upstream/push remote (for example with
`git push --set-upstream origin HEAD`); the controller resolves that push URL with
`gh` and refuses unknown or ambiguous repository identity. A discovered PR must
match that head repository and the local checkout commit, not just the branch name.
The intended base is the target repository's default branch unless configured with
`git config branch.<name>.gh-merge-base <base-branch>` (replace the placeholders
with the working branch and desired base). This is also the setting used by
`gh pr create` for a nondefault base. Discovery normally searches the checkout's
current branch. For work in a separate Git worktree, the implementation or opening
response can end with `{"delivery_worktree":"branch-name","head":"full commit SHA"}`.
Keep the worktree checked out until discovery. Git must confirm the exact branch
and commit, and the PR must match both. A handoff cannot replace a pinned PR.
When discovery finds no open PR it names the branch it searched and asks for
a PR up to three times before pausing. Discovery refuses multiple open PRs matching
the branch rather than selecting one arbitrarily. The controller pins the PR URL,
head repository and base branch and rechecks the repository/base identity on later
snapshots. To change that binding, configure the intended push remote/base and
start delivery for a new objective; `/delivery resume` retains the saved binding.

The agent the person talks to implements, verifies, commits, pushes and opens or
reuses the PR; child agents' changes reach its checkout through merges that never
commit, so the commit is its own. The controller polls GitHub without
model requests while checks are pending. Controller command results are stored
as durable evidence for standing-goal judgments. Auto-fix returns failed checks, conflicts,
unresolved review threads and changed review summaries (including CodeRabbit) to
the agent the person talks to. Failed checks include a direct job link when GitHub
supplies a github.com Actions job URL for the same repository. Delivery omits
query parameters and fragments. A cancelled Actions job stops blocking delivery
only when a later successful run of the same workflow passed that job by name.
Both runs must be pull request runs for the same head commit and branch. If GitHub
cannot confirm the replacement, delivery still reports the cancellation.
Findings are evidence to evaluate: valid findings are repaired;
inapplicable findings need an explanation before their threads are resolved.
If the only feedback is CodeRabbit's processing notice, delivery waits for the
notice to change or the CodeRabbit check or gate to finish before requesting a
review. A comment that quotes the notice alongside a finding goes to review
immediately. If no CodeRabbit check or gate appears, delivery waits only while other
checks are pending. Failed checks, conflicts and unresolved threads still take priority.
CodeRabbit's rate-limit notice alone does not trigger a model review. Delivery
still checks for new feedback and requires the configured GitHub checks to pass.
Delivery includes the author's GitHub login when available. It presents reviews
before comments and strips HTML markup. In review prompts, CodeRabbit Change Stack
links omit query parameters and fragments. A long body keeps its beginning and its end, where review bots list
findings outside the diff and nitpicks. Delivery also keeps both ends of long
inline comments and detects edits in the omitted middle of a fetched comment.
When the combined inline feedback exceeds 24,000 characters, the prompt keeps
the beginning and end and marks the omitted middle for inspection on GitHub.
The agent must explicitly clear review summaries; a blocked or missing verdict
prevents auto-merge even when GitHub reports no open review thread.
After an explicit blocker, delivery keeps checking GitHub but does not repeat
the same review, even with auto-fix enabled. A new head, changed review summary,
unresolved thread list or failed checks can trigger another assessment.
An empty `COMMENTED` review attached to an inline reply does not by itself
reopen a review. Delivery checks the thread separately.
Auto-fix applies the same rule to failed checks without review comments.
For an unchanged review with a missing or malformed verdict, delivery asks
once for a read-only correction without replaying the findings. A second
invalid response pauses delivery until `/delivery resume`.
A missing or malformed repair verdict blocks repeated repairs. Even a clear
verdict cannot override a failed check or an unresolved thread.
Conflicts are resolved by merging
the base into the working branch, without force-pushing.

Auto-merge uses a repository-supported merge method and the current head SHA. It
never uses administrator bypasses or changes branch protection. Pending checks,
requested changes, unresolved threads and merge conflicts prevent the merge request.
If GitHub drops the merge request, delivery pauses rather than silently requesting
another merge. It also pauses after 30 minutes of unchanged polling in one phase.
Check the PR, required checks and merge queue before using `/delivery resume`.
After GitHub confirms the merge, delivery reports `merged` with the remaining
step: base checks, a pending workflow named `release`, a 60-second quiet window
for chained workflows, or verification of the release, tag commit and published
artifacts. If GitHub lists no runs, delivery reports `merged, no workflows listed yet`
during the same quiet window. Verification still follows.
The controller supplies workflow results and checks the ten newest releases for published tags pointing to the
merge commit. It includes asset names and sizes for complete listings of up to
100 assets within the evidence size limit. A missing match or incomplete listing
is not evidence that publication was skipped. Completion requires an explicit
verification response naming the observed merge commit and concrete evidence;
missing or pending verification cannot complete delivery. An invalid verdict
gets one read-only correction for the same commit and workflow snapshot
unless the 30-minute timeout expires before the correction starts.
If that also fails, `/delivery resume` starts a fresh verification. A valid
pending verdict waits another quiet window. Polling and release verification
share a 30-minute timeout for the same merge commit and workflow results.
Another pending verdict does not restart the timer. If the verifier reports
that permissions block inspection, delivery stops with the refusal. Resume after
restoring access to check the release again. A changed workflow
snapshot invalidates the previous release verification. Repository requirements remain the
source of truth; GitHub can decline a merge after an earlier readiness snapshot.

Progress is checkpointed in the session's `delivery.json`. Closing a browser tab
does not stop the local server. Cancellation or a failed step pauses the workflow
and attempts to revoke any native auto-merge request it enabled. If GitHub is
unreachable, revocation cannot be guaranteed; the pending intent remains in the
checkpoint and the UI reports the error. `/delivery off` retries revocation and,
once it succeeds, drops the saved objective. A process restart does not silently
resume publishing: `/delivery resume`, followed by a message, continues the saved
objective with its saved choices. A message sent while an objective is paused and
unfinished runs without delivery, keeps the saved objective, and says so, while the
delivery state is the one that stood at the pause; a state chosen after the pause
(`/delivery fix`, a switch changed) starts a fresh objective instead.

Explicit permission denials, session budgets and cancellation still apply. The
feature does not start a detached terminal daemon, enable paid services, bypass
required reviews, or enable CodeRabbit's autonomous implementation features.
