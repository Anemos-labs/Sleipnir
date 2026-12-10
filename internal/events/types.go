package events

// Event type names. The names are the stable contract between producers, the
// dashboard, the offline simulator and the training-data exporters; payload
// structs live next to the producer that owns them.
const (
	// Session lifecycle.
	TypeLogOpen      = "log.open"
	TypeSessionStart = "session.start"
	TypeSessionEnd   = "session.end"

	// Agents.
	TypeAgentSpawn = "agent.spawn"
	TypeAgentState = "agent.state"
	TypeAgentEnd   = "agent.end"
	// TypeAgentStuck: the repetition guard told an agent it was repeating one failing call
	// (phase "nudge") or ended its run for it (phase "stop"). A nudge names the guard that
	// wrote it: "repeat" (the repetition guard) or "tests" (the test-weakening guard). The
	// run loop's own notes use it too, with their note: an answer sent back (phases "plan",
	// "verify", "leak", "loop" — the last for an answer that said the same thing over and
	// over) and the wrap-up before the step limit ends a run ("steps").
	TypeAgentStuck = "agent.stuck"
	// TypeAgentCancel: a run ended because its context was cancelled (a person's Ctrl-C, a harness deadline or
	// budget). Payload: phase (what it was doing: "model", "tools" or "between"), cause ("canceled" or "deadline"), steps.
	TypeAgentCancel = "agent.cancel"
	// TypeAgentSnapshot references a blob with everything needed to resume an
	// agent (thread, notes, spine, counters); TypeAgentRestore records a resume.
	TypeAgentSnapshot = "agent.snapshot"
	TypeAgentRestore  = "agent.restore"
	// TypeSessionSavepoint marks a durable resume point of a long run (session.Savepoint): every agent's recoverable
	// snapshot was written just before it, and the log up to and including it is what a resume keeps. Payload: n,
	// consistent (false when writes did not pause in time; nothing was captured), agents (agent id -> snapshot blob).
	TypeSessionSavepoint = "session.savepoint"
	// TypeModelSwitch records /model: the single agent moved to another model, keeping its thread.
	TypeModelSwitch = "model.switch"

	// Transcript. turn.append is the canonical record of every turn an agent's
	// thread ever contained, including turns later compacted out of the prompt.
	TypeTurnAppend = "turn.append"

	// Model traffic. model.request stores a recipe (layer hashes + turn range +
	// hot block hash), not the whole prompt; model.response the outcome.
	TypeModelRequest  = "model.request"
	TypeModelResponse = "model.response"
	TypeModelError    = "model.error"
	// TypeModelRecover says that the endpoint answers a request again that had failed and was being repeated (model.error with an
	// attempt): the first piece of its response arrived. Payload: req, attempts (how many failed), down_ms.
	TypeModelRecover = "model.recover"

	// Tools and permissions.
	TypeToolCall   = "tool.call"
	TypeToolResult = "tool.result"
	// TypeToolJob is emitted when a background shell job starts and when it ends
	// (status, duration, exit code); the payload is shell.JobEvent.
	TypeToolJob = "tool.job"
	// perm.ask is written when the permission engine has to put a question, perm.decide when one is answered or a request
	// is refused outright (plain allows are not recorded). Both carry tool, reason, command (clipped), paths (at most five),
	// role; perm.decide adds allow, by ("user", "no one" when nobody could be asked, "policy" for a deny rule or a
	// built-in protection, "canceled") and remember.
	TypePermAsk    = "perm.ask"
	TypePermDecide = "perm.decide"

	// TypePermState is the permission mode and the allow rules a person has given so far (/allow, "don't ask again"), written when a turn ends and
	// they have changed, and when the mode or a rule changes between turns: a resumed session reads the last one, so that --continue goes on
	// under the rules it had.
	TypePermState = "perm.state"

	// Cache engine.
	TypeLayerCommit   = "layer.commit"
	TypeCachePlan     = "cache.plan"
	TypeCacheAnomaly  = "cache.anomaly"
	TypeCompactPlan   = "compact.plan"
	TypeCompactPatch  = "compact.patch"
	TypeCompactCommit = "compact.commit"
	TypeCompactReject = "compact.reject"
	TypeRecall        = "recall"

	// Worktrees of child agents. internal/workspace emits these (its Event* constants are the same strings).
	TypeWorkspaceCreate = "workspace.create"
	TypeWorkspaceRemove = "workspace.remove"
	TypeWorkspacePrune  = "workspace.prune"
	TypeWorkspaceCommit = "workspace.commit"
	TypeWorkspaceReset  = "workspace.reset"

	// Humans.
	TypeUserInput = "user.input"
	TypeUserSteer = "user.steer"

	// Outcome signals used as training labels.
	TypeOutcome = "outcome"
	// TypeRLOutage: a rollout's policy endpoint went down (phase "start": the first failure that was an outage, its kind, status
	// and class) or answered again (phase "end": how long it was down). The rollout's wall clock stops in between. Both carry
	// active_ms and paused_ms, the clock's two totals at that moment.
	TypeRLOutage = "rl.outage"
	// TypeRLFork: the log of a branch of a long rollout (rl branch) starts here. Everything before it is a copy of the trunk's
	// log up to one of its savepoints; the branch continues from that savepoint. Payload: parent (the trunk's sample),
	// savepoint, sibling and siblings (this branch's number and how many branches the point has), horizon_ms (0: the rest
	// of the budget).
	TypeRLFork = "rl.fork"
)
