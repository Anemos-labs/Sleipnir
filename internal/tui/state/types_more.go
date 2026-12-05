package state

import "time"

// Governor is the request governor and the endpoint's rate limits.
type Governor struct {
	// Episodes counts rate-limit episodes the governor reported (governor events: one burst of 429s is one episode);
	// RatePerMin is the request rate it allowed after the last one, PauseUntil when admission resumes, Inflight and Queued what it held then.
	Episodes   int       `json:"episodes,omitempty"`
	RatePerMin float64   `json:"rate_per_min,omitempty"`
	PauseUntil time.Time `json:"pause_until,omitzero"`
	LastAt     time.Time `json:"last_at,omitzero"`
	Inflight   int       `json:"inflight,omitempty"`
	Queued     int       `json:"queued,omitempty"`
	// RPM is how many model requests were sent in the last 60 seconds before the snapshot's now.
	RPM int `json:"rpm"`
	// RateLimited counts rate-limit answers (model.error retries of kind rate_limit), Retries every repeated attempt.
	RateLimited int `json:"rate_limited,omitempty"`
	Retries     int `json:"retries,omitempty"`
}

// Who decided a permission question, as perm.decide's "by" says (internal/perm Audit.By).
const (
	// PermByUser: a person answered (the terminal prompter, a hook, the dialog of the UI).
	PermByUser = "user"
	// PermByNoOne: the engine had to ask and there was no one to ask (a batch run, a rollout): the request was refused.
	PermByNoOne = "no one"
	// PermByPolicy: a rule settled it without a question: a deny rule, a built-in protection or the mode (a refusal, never an allow).
	PermByPolicy = "policy"
	// PermByCanceled: the run was cancelled while the question waited, which is not an answer.
	PermByCanceled = "canceled"
)

// PermAsk is a permission question, as perm.ask records it: the permission engine could not settle a tool call by its rules and
// had to put a question. The log gives a question no id; the State tells it from another by Seq, and pairs it with its answer by
// who asked, the tool, the command and the paths (they are the same in the perm.decide).
type PermAsk struct {
	Seq uint64    `json:"seq"`
	T   time.Time `json:"t,omitzero"`
	// Agent is who asked: the agent whose tool call is held at the question. Role is the role it runs in, where the log says.
	Agent string `json:"agent,omitempty"`
	Role  string `json:"role,omitempty"`
	// Tool is what it wants to use ("bash", "write"), Command the shell command line of a bash call (the producer cuts it at 400
	// characters, this type at 200) and Paths the files the call touches (at most MaxPermPaths; shown relative to the project when
	// under it).
	Tool    string   `json:"tool,omitempty"`
	Command string   `json:"command,omitempty"`
	Paths   []string `json:"paths,omitempty"`
	// Reason is why the engine asked ("reads /etc/hosts outside the workspace": a sentence of its own, not of the model's).
	Reason string `json:"reason,omitempty"`
	// Summary is the line a dialog shows first: the tool and what it is to act on, the command or the paths.
	Summary string `json:"summary"`
}

// PermDecision is a permission question that has been settled, or a request that was refused without one.
type PermDecision struct {
	// Ask is what was asked. Asked is false when the State saw no perm.ask for it: a refusal by policy, which is never put as a
	// question, or an answer whose question came before the part of the log that was read; Ask is then what the perm.decide itself
	// says (Seq and T are zero).
	Ask   PermAsk `json:"ask"`
	Asked bool    `json:"asked"`
	Seq   uint64  `json:"seq"`
	// T is when it was settled, WaitedMs how long a question waited for its answer (event time), zero when it was not asked.
	T        time.Time `json:"t,omitzero"`
	WaitedMs int64     `json:"waited_ms,omitempty"`
	// Allow is the answer; a decision that does not say it is a refusal.
	Allow bool `json:"allow"`
	// By is who decided (PermByUser, PermByNoOne, PermByPolicy, PermByCanceled) and Remember how long the answer is kept as a rule:
	// "session", "project", or empty for this once.
	By       string `json:"by,omitempty"`
	Remember string `json:"remember,omitempty"`
	// Reason is why it was decided so: the rule, the protection or the mode that settled it, or what the person said.
	Reason string `json:"reason,omitempty"`
}

// Perms is the state of the permission dialog: the questions waiting, the last few answers and the counts.
type Perms struct {
	// Pending are the questions nobody has answered yet, oldest first (at most MaxPending); Recent the last PermLog settled
	// ones, oldest first. A question stops being pending when its answer comes, when its agent's run ends or is cancelled, and when
	// the session ends.
	Pending []PermAsk      `json:"pending,omitempty"`
	Recent  []PermDecision `json:"recent,omitempty"`
	// Asked counts perm.ask events, Allowed and Denied the decisions by their answer, and ByUser, ByNoOne, ByPolicy and Canceled
	// by who made them (a decision by someone else counts in Allowed or Denied only).
	Asked    int `json:"asked,omitempty"`
	Allowed  int `json:"allowed,omitempty"`
	Denied   int `json:"denied,omitempty"`
	ByUser   int `json:"by_user,omitempty"`
	ByNoOne  int `json:"by_no_one,omitempty"`
	ByPolicy int `json:"by_policy,omitempty"`
	Canceled int `json:"canceled,omitempty"`
	// Abandoned counts the questions that never got their answer in the log: their agent's run ended or was cancelled first, or the
	// session ended (or a log was read from the middle).
	Abandoned int `json:"abandoned,omitempty"`
}

// FeedKind classifies a feed line, so that a renderer can colour it without parsing its text.
type FeedKind string

// The kinds of feed line.
const (
	FeedTool    FeedKind = "tool"    // a tool result
	FeedToolErr FeedKind = "toolerr" // a tool that failed
	FeedError   FeedKind = "error"   // a model request that failed for good, a panic, a timeout
	FeedRetry   FeedKind = "retry"   // an attempt repeated after a retryable failure
	FeedStuck   FeedKind = "stuck"
	FeedCompact FeedKind = "compact"
	FeedCache   FeedKind = "cache" // a cache anomaly
	FeedEpoch   FeedKind = "epoch"
	FeedSpawn   FeedKind = "spawn" // a child agent was started
	FeedEnd     FeedKind = "end"   // a child agent's turn ended, or it was closed
	FeedMerge   FeedKind = "merge" // a child's worktree was merged into its parent's directory
	FeedPerm    FeedKind = "perm"
	FeedBudget  FeedKind = "budget"
	FeedInput   FeedKind = "input"   // something a person typed
	FeedSession FeedKind = "session" // the session began or ended
	FeedNote    FeedKind = "note"    // a notice the session logged
	FeedJob     FeedKind = "job"     // a background shell job
	FeedCancel  FeedKind = "cancel"  // a run that was cancelled
)

// The glyphs of the feed. Kind says what a line is; Glyph is the default picture for it, which a renderer that cannot draw it
// (plain mode, ASCII) replaces by its own.
const (
	GlyphOK      = "✓"
	GlyphFail    = "✗"
	GlyphWarn    = "⚠"
	GlyphCompact = "◆"
	GlyphSpawn   = "+"
	GlyphEnd     = "■"
	GlyphEpoch   = "↻"
	GlyphMerge   = "▸"
	GlyphInput   = "❯"
	GlyphInfo    = "·"
	GlyphAsk     = "?"
)

// FeedLine is one line of the live feed.
type FeedLine struct {
	Seq   uint64    `json:"seq"`
	T     time.Time `json:"t,omitzero"`
	Agent string    `json:"agent,omitempty"`
	Kind  FeedKind  `json:"kind"`
	Glyph string    `json:"glyph"`
	Text  string    `json:"text"`
	// Detail is the short tail of the line ("1.4 s"), "" when there is none.
	Detail string `json:"detail,omitempty"`
}

// TTLEntry is how long a cached prefix is expected to live: when it was last read or written, and its lifetime. There is one per
// prefix (the shared layers every rider reads) and one per agent (its whole prompt).
type TTLEntry struct {
	// Kind is "prefix" or "agent"; Key the prefix_key (12 characters) or the agent id.
	Kind string `json:"kind"`
	Key  string `json:"key"`
	// Agents are the riders of a prefix (at most MaxRiders), sorted.
	Agents []string `json:"agents,omitempty"`
	Model  string   `json:"model,omitempty"`
	Tokens int      `json:"tokens,omitempty"` // the size of the prefix where known: the shared and role layers, or the agent's prompt
	// Last is when the prefix was last read or written (the start of the request that did), How what that request reported:
	// "read" (cache read tokens), "write" (cache write tokens) or "sent" (it reported neither: the provider may not report cache usage).
	Last time.Time `json:"last,omitzero"`
	How  string    `json:"how,omitempty"`
	// TTLSeconds is the lifetime; Default is true when the events did not say and the default applies.
	TTLSeconds int  `json:"ttl_s"`
	Default    bool `json:"default,omitempty"`
}

// Expires is when the entry goes cold.
func (e TTLEntry) Expires() time.Time { return e.Last.Add(time.Duration(e.TTLSeconds) * time.Second) }

// Remaining is how long is left at now: zero once it has gone cold, the whole lifetime when now precedes Last (a clock that
// went backwards must not make a prefix look older than it is).
func (e TTLEntry) Remaining(now time.Time) time.Duration {
	ttl := time.Duration(e.TTLSeconds) * time.Second
	if e.Last.IsZero() || now.Before(e.Last) {
		return ttl
	}
	left := ttl - now.Sub(e.Last)
	if left < 0 {
		return 0
	}
	return left
}

// TTLStatus is an entry seen at a moment.
type TTLStatus struct {
	TTLEntry
	Remaining time.Duration `json:"remaining"`
	// Frac is the remaining fraction of the lifetime, in [0, 1].
	Frac float64 `json:"frac"`
	// Cold is true when the entry has expired.
	Cold bool `json:"cold,omitempty"`
}

// Prefix is a group of agents that share one prefix_key: the same model, tools, constitution, shared pin and role pin, so that
// one cached copy serves them all (the fan of docs/UX.md).
type Prefix struct {
	Key string `json:"key"`
	// SharedHash is the hash of the shared layer (G1), which every role shares.
	SharedHash string `json:"shared_hash,omitempty"`
	Role       string `json:"role,omitempty"`
	// Tokens is the size of the shared and role layers of the latest request with this key; the constitution and tools, which
	// every rider also shares, are not in it (the request does not size them).
	Tokens int `json:"tokens"`
	// Agents are the riders, sorted (at most MaxRiders); Riders the number of them.
	Agents   []string `json:"agents"`
	Riders   int      `json:"riders"`
	FirstSeq uint64   `json:"first_seq,omitempty"`
	LastSeq  uint64   `json:"last_seq,omitempty"`
}
