// Package traj turns a recorded run (an event log plus its content-addressed
// blobs) into a canonical rl.Episode: who did what, in which exact prompt, with
// which completion, token ids and outcome.
//
// It is the first stage of the RL data pipeline (docs/TRAINING-DATA.md). It reads
// what internal/agent, internal/session and internal/tree already log and derives everything else,
// so the same code serves rollouts against a policy and ordinary interactive
// sessions.
//
//	run, _ := traj.Open("runs/r001/task-7/0")     // events.jsonl + blobs/ (+ task.json)
//	if bad := run.Verify(); len(bad) > 0 { ... }  // replay check
//	ep, _ := run.Episode(traj.Options{TaskID: "task-7", Sample: 0, Policy: rl.PolicyRef{Model: "my-policy"}})
//	prompt, _ := run.Prompt(ep.Agents[0].Steps[3].Prompt.Req) // the exact model-visible prompt
//
// # Fidelity
//
// A prompt is never re-rendered. Every model.request carries a manifest of blob
// hashes, delta-encoded against the agent's previous request, and a wire hash of
// the model-visible prompt. [Run.Prompt] rebuilds the prompt from the manifest
// chain and refuses to return one whose parts do not hash to the recorded wire
// hash. [Run.Verify] does that for every request, and also checks that every
// completion blob is an assistant turn and every token trace parses. An episode
// built from a log that fails the check is flagged replay_mismatch and exporters
// drop it.
//
// # Steps, segments, edges
//
// Each model.request with a matching model.response (by req id; the log
// interleaves responses of concurrent calls) is a step. A request that never got
// a response (error, kill, cancel) is dropped and counted in
// Signals["request_errors"]. Step.Kind is the request kind (main, compactor, ...)
// and Step.Role the request's role, so a compactor fork of a "worker" agent
// trains the role "compactor".
//
// A segment is a maximal run of one agent's main steps whose prompts are
// append-only extensions of each other. The manifest chain decides where a
// segment ends (message hash lists are compared; no blob is read). Events only
// label why: "resume" (agent.restore in between: a resumed session restored the
// agent from a snapshot and re-rendered its prompt), "compact" (compact.commit or
// an agent layer.commit in between), "epoch" (a shared-epoch or shared-sync
// layer.commit), "strip" (any other rebase: thinking strip, a changed tool list,
// a changed system block, a model swap). A hot tail (the live block with the
// agent's open children, appended to the last message of a request and replaced on the next) is
// not a rebase: message-level continuity is judged on the persistent messages.
// Side calls (compactor and the like) are forks of the agent's current prompt and
// take the current segment.
//
// A branch's log (rl branch) starts with a copy of its trunk's up to a savepoint
// and an rl.fork event: steps whose request comes before that event are marked
// Inherited (and not trainable), and the episode carries Fork. A branch of a
// branch has a fork event per generation; the last one is the branch's own.
//
// Token traces are kept when they are individually consistent. Whether one
// segment's traces chain into a single sequence (the strict prefix property
// P[i+1] = P[i] ++ C[i] ++ observation) is checked and counted in
// Signals["token_prefix_breaks"]; see [Options.StrictTokens] for the stricter
// reading. Ids are never repaired, re-tokenised or invented.
//
// Agents are the root (the agent the task was given to) and the child agents of
// agent.spawn events, in order of first appearance; a child's Status comes from its
// latest agent.state that ended a turn (idle: done, failed: error, cancelled: killed).
//
// Edges: spawn (parent's last main step before agent.spawn -> child agent, Ref the
// child's name), compact (the compactor call behind a
// compact.commit -> the first main step after it, Ref "<agent>#<n>", Fallback when
// a mechanical patch replaced the call's). A compact.commit names its compactor request (req), and
// the edge starts at exactly that call; an empty req (a mask or emergency
// compaction) or a request without a response gives no edge. Logs written before
// commits named their request are linked by a heuristic: the latest compactor call
// before the commit that no other commit took or names, and none for a commit whose
// reason marks a mask or emergency compaction.
//
// # Signals
//
// Signals are counts and durations the reward package turns into terms. All of
// them are derived from the log alone; where the log lacks a field the
// derivation falls back to a documented heuristic, marked (h).
//
//	requests               model.request events + retry attempts (model.error with an attempt field): every provider call
//	request_errors         requests with no usable step (no response, unreadable completion)
//	request_retries        retry attempts among requests
//	steps                  kept main-kind steps, all agents
//	critical_path_steps    longest chain of main steps: same-agent order and spawn edges; agents run concurrently
//	compactions            compact.commit events
//	compact_rejects        compact.reject events (rejected patch or mechanical fallback)
//	cache_anomalies        cache.anomaly events
//	tool_errors            tool results that are errors (tool.result error flag or tool_result is_error)
//	invalid_tool_calls     tool calls whose arguments were unusable: tool_use flagged Invalid, or a result classified
//	                       unknown_tool / invalid_input (h)
//	stale_writes           results classified stale: "changed since you last read it", "has not been read by you yet" (h)
//	recalls                tool calls to recall
//	verifier_runs          bash calls that ran the task's checks: the task's verifier command, or a common test runner (h)
//	reads_after_compaction reads of a path that the agent read before a compaction folded that read away, with no edit
//	                       of it in between; needs the commit's keep_from and the turn ids
//	duplicate_work         identical (tool, arguments) calls by different agents (coordination tools excluded) plus,
//	                       per file, each agent beyond the first that successfully edited it (h)
//	spawns                 agent.spawn events that have a parent
//	spawn_no_result        child agents with no main step, or whose last turn failed, or whose file edits all failed (h, coarse)
//	token_prefix_breaks    consecutive main steps in a segment whose token traces violate the strict prefix property
//	tool_calls             tool calls of kept main steps, all agents
//	stuck_warnings         agent.stuck nudges of the repetition guard (guard "repeat"; a log without the guard field is
//	                       read by the note's wording (h)); test-weakening nudges and other phases are not counted
//	stuck_stops            agent.stuck events of phase stop: runs the repetition guard ended
//	repeated_reads         successful reads of the same part of a file (path and range) that the same agent already read,
//	                       with no successful write of the file in between (friction.ReadCounter); a change made through
//	                       the shell is not seen (h)
//	final_answer_chars     characters of the root agent's last main step when it is a clean finish; 0 otherwise
//
// Tool error kinds are heuristic because tool.result carries no error kind. A
// tool that puts meta["error_kind"] (stale, unknown_tool, invalid_input) in its
// result makes the derivation exact.
//
// # Outcome, cost, flags
//
// outcome events become verdicts (the last verifier verdict is the result;
// review and human verdicts are kept in order); Claimed is derived from the root
// agent's last step ("done" for a final answer, "gave_up" for a cut-off call); Labels count
// perm.decide refusals ("perm_denied:n") and user.steer messages ("user_steer:n").
// Cost sums usage over every response (compactor calls included) and
// cost_usd; WallMs spans first to last event. Flags: infra_error (an outcome of
// kind infra failed), truncated (no session.end and the root agent neither ended
// nor finished with a final answer), replay_mismatch (Verify found a problem that
// touches exported data), weak_label (no verifier outcome), token_mismatch (a
// token trace was present but inconsistent, or StrictTokens found a chain break),
// looped (the repetition guard ended a
// run: stuck_stops > 0; a soft flag, never a reason to drop the episode).
//
// # Determinism
//
// Episodes are pure functions of the log and the options: agents are ordered by
// first appearance, edges by log position, maps are keyed and sorted, and no
// timestamp is embedded in derived text.
package traj
