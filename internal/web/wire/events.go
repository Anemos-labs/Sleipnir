// Package wire holds the JSON shapes of `sleipnir web`: the events of a session that the page's reducer consumes, the frames of
// the page's event stream, and the request and response bodies of the HTTP API (docs/WEB-API.md lists the routes and the stream that
// carry them). It imports nothing from the harness, so every package of the web interface can depend on it.
//
// Field names are the json tags. An optional field that has no value is omitted, never sent as null, unless its comment says that
// null is meaningful. Times are seconds unless a name ends in Ms or At (epoch milliseconds). Text that came from a model, a tool, a
// file or a tool server is sent as a plain string, sanitized for display (terminal controls, bidirectional and invisible characters
// removed), masked where it looks like a secret and cut to the caps noted on the fields; no event carries markup, and the page
// escapes every string it shows.
package wire

import "encoding/json"

// Base is the head every event carries. T is the session time in seconds (three decimals, never negative, non-decreasing in Seq
// order within a tab), K the kind, Seq the sequence number of the event in the tab's journal (it starts at 1 in each generation of the
// tab, rises by one per event and is absent from the synthetic events of a keyframe) and, for history events of an earlier run whose
// time was clamped to zero, At the real time in epoch milliseconds.
type Base struct {
	T   float64 `json:"t"`
	K   string  `json:"k"`
	Seq uint64  `json:"seq,omitempty"`
	At  int64   `json:"at,omitempty"`
}

// base gives access to the head of any event type.
func (b *Base) base() *Base { return b }

// Event is one event of a session: a flat JSON object whose head is Base and whose other fields depend on the kind. Only the types
// of this package implement it. The events of one tab are delivered in Seq order and never cross tabs.
type Event interface{ base() *Base }

// Stamp sets the kind from the event's type, the time and the sequence number, and returns the event.
func Stamp(e Event, t float64, seq uint64) Event {
	b := e.base()
	b.K, b.T, b.Seq = KindOf(e), t, seq
	return e
}

// HeadOf returns a copy of the event's head.
func HeadOf(e Event) Base { return *e.base() }

// KindOf names the kind of an event by its type ("" for an unknown type).
func KindOf(e Event) string {
	switch e.(type) {
	case *Say:
		return "say"
	case *Sys:
		return "sys"
	case *Tool:
		return "tool"
	case *State:
		return "state"
	case *Plan:
		return "plan"
	case *Verdict:
		return "verdict"
	case *Req:
		return "req"
	case *Use:
		return "use"
	case *Warm:
		return "warm"
	case *Gov:
		return "gov"
	case *Ckpt:
		return "ckpt"
	case *Ask:
		return "ask"
	case *Answer:
		return "answer"
	case *Break:
		return "break"
	case *Compact:
		return "compact"
	case *Stream:
		return "stream"
	case *Diff:
		return "diff"
	case *Goal:
		return "goal"
	case *Final:
		return "final"
	case *Steer:
		return "steer"
	case *Interrupt:
		return "interrupt"
	case *Refuse:
		return "refuse"
	case *More:
		return "more"
	case *Turn:
		return "turn"
	case *Layers:
		return "layers"
	case *Agent:
		return "agent"
	}
	return ""
}

// Say is a transcript message of the conversation with the main agent: the person's (Who "you"), the main agent's ("main"), a
// harness status line ("sys") or a message of another session of the server to this one's agent ("peer": Peer is that session's id,
// PeerName its name, and Reply marks its answer to a message of this one's). A child agent's prose is never a Say: it is a Stream
// that names the child. Text is at most 16 KiB; a longer message of a producer that sets Mid continues in More events that name it,
// and a peer message is clipped at 16 KiB with none. Stream is true while the message is still being written: the page types it out
// at Rate characters per second. Glyph is the one character that heads a status line, Plan marks a status line that announces a goal
// plan, and Mid the id of the message ("m" and the Seq of the event that opened it). Point, on a person's message that started a
// turn, is where it sits in the session's log: the sequence number of the first event that belongs to it, which Rewind and Fork
// name (0: the message cannot be rewound to, such as an instruction given with an answer).
type Say struct {
	Base
	Who    string `json:"who"`
	Text   string `json:"text"`
	Glyph  string `json:"glyph,omitempty"`
	Plan   bool   `json:"plan,omitempty"`
	Stream bool   `json:"stream"`
	Rate   int    `json:"rate,omitempty"`
	Mid    string `json:"mid,omitempty"`
	// Open names the settings page the line offers to open ("providers" or "models"), for a notice about a missing key or model.
	Open     string `json:"open,omitempty"`
	Peer     string `json:"peer,omitempty"`
	PeerName string `json:"peerName,omitempty"`
	Reply    bool   `json:"reply,omitempty"`
	Point    uint64 `json:"point,omitempty"`
	// Origin marks the line that says what the conversation is a fork or a rewind of, where it goes on from.
	Origin bool `json:"origin,omitempty"`
	// Carried and CarriedList are, on the origin line of a fork, what the log it copied had spent up to the point it starts from (billed,
	// and what a subscription plan covered at the API list price): the session's figures include it, and a total over several sessions
	// counts it once, in the session that spent it. CarriedFrom is the id of the session whose log was copied: a total subtracts what was
	// carried only while a session it counts still runs that log, since a source that was rewound or closed no longer counts it.
	Carried     float64 `json:"carried,omitempty"`
	CarriedList float64 `json:"carriedList,omitempty"`
	CarriedFrom string  `json:"carriedFrom,omitempty"`
	// Continues is, on the origin line of a rewind, the id of the session the rewound one goes on from: a fork of that session still has
	// its source on the page, so a total keeps subtracting what the fork carried.
	Continues string `json:"continues,omitempty"`
}

// Sys is a system line in a channel: a notice, a child agent's start, end or merge, an acknowledgment of a person's action. Ch is the
// channel (main, or the id of the agent whose own notice it is), Glyph the mark that heads the line, Text the line (at most 300
// characters) and Ag the agent it is about.
type Sys struct {
	Base
	Ch    string `json:"ch"`
	Glyph string `json:"glyph"`
	Text  string `json:"text"`
	Ag    string `json:"ag,omitempty"`
	// Open names the settings page the line offers to open ("providers" or "models"), for a notice about a missing key or model.
	Open string `json:"open,omitempty"`
	// More are the notices the rate limit held back, oldest first, on the line that counts them ("N more notices"): at most 100,
	// and past that a last line that says how many more the session's log keeps.
	More []SysLine `json:"more,omitempty"`
}

// SysLine is a notice that a Sys line counts: its mark, its text and the agent it is about, as its own line would have them.
type SysLine struct {
	Glyph string `json:"glyph"`
	Text  string `json:"text"`
	Ag    string `json:"ag,omitempty"`
}

// Tool is a tool call of an agent (ID: main, or a child agent, whose card shows it). Name is the tool's display name: Bash,
// Read, Write, Edit (also for a patch), Glob, Grep, Ls, WebFetch, WebSearch, Plan, Agent (the delegation tool), Notes, Recall, Skill,
// or server.tool for a tool server's tool. Arg is a one-line argument (the command, the path, the pattern; for Agent the action and
// the child; at most 160 characters) and Out a one-line result (at most 200). OK is false for a call that failed; Refused, with Reason
// (at most 300 characters), marks a call that the permission engine refused. File, Add and Del describe a write, an edit or a patch:
// the project-relative path (the first file of a patch) and the lines added and removed. TID is the harness's own id of the call
// (opaque). Running is true on the row of a call that has started and not finished (a live session's sink shows it at once; a
// replayed log only has ended rows, which carry no running): the page shows its name and argument with a running mark and no output,
// and the call's end updates the same row (by TID) in place. Mem is set when the call changed the agents' notes (the memory tool
// saved or removed one): "added" or "removed"; the Memory item of the left bar counts it.
type Tool struct {
	Base
	ID      string `json:"id"`
	Name    string `json:"name"`
	Arg     string `json:"arg"`
	Out     string `json:"out"`
	OK      bool   `json:"ok"`
	Refused bool   `json:"refused,omitempty"`
	Reason  string `json:"reason,omitempty"`
	File    string `json:"file,omitempty"`
	Add     int    `json:"add,omitempty"`
	Del     int    `json:"del,omitempty"`
	TID     string `json:"tid,omitempty"`
	Running bool   `json:"running,omitempty"`
	Mem     string `json:"mem,omitempty"`
	// Images are the pictures the call returned (a read image, a browser screenshot), by their blob reference: the page shows each
	// from GET /api/sessions/{id}/images/{ref}. At most maxToolImages.
	Images []string `json:"images,omitempty"`
}

// State is what an agent is doing now. S is one of idle, think, tool, edit, wait, ask, done or stuck; Doing is a one-line account of
// it (at most 120 characters): the running tool and its argument, what it waits for, or, for a child agent between turns, its last
// line (what its last turn reported or failed with). It is the "last line" of an agent's card.
type State struct {
	Base
	ID    string `json:"id"`
	S     string `json:"s"`
	Doing string `json:"doing"`
}

// Agent is a child agent's life in the agent tree, sent whole (it replaces the last Agent event of the same ID) each time any of its
// fields changes: at its start, when a turn is queued, starts or ends, when its worktree is made and when it is merged or closed. The
// roster says who the agent is (its parent, depth, name, kind of work, model, isolation); this says how its work goes. The main agent
// has no Agent event.
//
// S is its state: queued (waiting for a free slot under the session's caps), running (a turn runs), idle (its last turn ended well;
// it may be sent another), failed (its last turn failed), cancelled (stopped by its parent) or closed (gone). Turns counts the turns
// it was given; Stop is why the last finished turn stopped, Error what it failed with (at most 300 characters) and Report its report
// to its parent (at most 2,000 characters). Brief and Prompt are what its parent told it at its start: its standing role and the
// first thing to do (at most 300 and 600 characters). Worktree is the project-relative or absolute directory of its own git worktree
// and Commit the commit it was cut from, for a worktree child. Merge is the outcome of the last merge of its worktree into its
// parent's directory; absent when none was recorded.
type Agent struct {
	Base
	ID       string      `json:"id"`
	S        string      `json:"s"`
	Turns    int         `json:"turns,omitempty"`
	Stop     string      `json:"stop,omitempty"`
	Error    string      `json:"error,omitempty"`
	Report   string      `json:"report,omitempty"`
	Brief    string      `json:"brief,omitempty"`
	Prompt   string      `json:"prompt,omitempty"`
	Worktree string      `json:"worktree,omitempty"`
	Commit   string      `json:"commit,omitempty"`
	Merge    *AgentMerge `json:"merge,omitempty"`
}

// AgentMerge is the outcome of merging a child's worktree into its parent's directory: Into names the parent, At is the session time
// of the merge, Applied the files written (at most 64; Files counts them all) and Conflicts the files both sides changed differently,
// left for the parent to resolve (at most 64; Conflicted counts them all). Error, when set, says why the merge did not happen.
type AgentMerge struct {
	Into       string   `json:"into,omitempty"`
	At         float64  `json:"at"`
	Applied    []string `json:"applied,omitempty"`
	Files      int      `json:"files"`
	Conflicts  []string `json:"conflicts,omitempty"`
	Conflicted int      `json:"conflicted,omitempty"`
	Error      string   `json:"error,omitempty"`
}

// Plan replaces the goal plan: the steps (at most 160 characters each) and, in St, their states (pending, act, done) in the same order.
type Plan struct {
	Base
	Steps []string `json:"steps"`
	St    []string `json:"st"`
	// Eff is each step's effort estimate in hours (0: none) and Mile the goal milestone each serves ("": none); both are left out of
	// a plan whose steps have none.
	Eff  []float64 `json:"eff,omitempty"`
	Mile []string  `json:"mile,omitempty"`
}

// Verdict is the goal judge's verdict as one line. Kind is checking (the judge is reading the evidence of a turn), continue, done or
// blocked; Left lists what is still missing (at most 8 items of 160 characters).
type Verdict struct {
	Base
	Text string   `json:"text"`
	Kind string   `json:"kind,omitempty"`
	Left []string `json:"left,omitempty"`
}

// Req is one answered main request of an agent (ID): Ratio is the exact share of the prompt that was read from the cache (0 to 1,
// cache read over input plus cache read plus cache write), P the prompt tokens and O the output tokens. Hist marks a request of the
// agent's earlier history in a keyframe: it adds to the ratio series and the request count, not to the token counters.
type Req struct {
	Base
	ID    string  `json:"id"`
	Ratio float64 `json:"ratio"`
	P     int64   `json:"p,omitempty"`
	O     int64   `json:"o,omitempty"`
	Hist  bool    `json:"hist,omitempty"`
}

// Use sets an agent's absolute token table, reported cost and estimated saving. Rd is the tokens read from the cache, Un the prompt
// tokens that were not (input plus cache write), Out the output tokens and Wr the tokens written to the cache; Cost is the cost in US
// dollars that the provider reported, compactor calls included, and Saved the estimated saving from cache reads in US dollars. The
// values replace the agent's table; they are not increments.
type Use struct {
	Base
	ID    string  `json:"id"`
	Rd    int64   `json:"rd"`
	Un    int64   `json:"un"`
	Out   int64   `json:"out"`
	Wr    int64   `json:"wr"`
	Cost  float64 `json:"cost"`
	Saved float64 `json:"saved"`
}

// Warm says the shared prefix was refreshed at T (the start of the request that refreshed it) and stays warm for TTL seconds.
type Warm struct {
	Base
	TTL int `json:"ttl,omitempty"`
}

// Gov is the governor gauge: the requests per minute and the rate limits (R429) and retries counted so far.
type Gov struct {
	Base
	RPM     int `json:"rpm"`
	R429    int `json:"r429"`
	Retries int `json:"retries"`
}

// Ckpt announces or updates a checkpoint (the same CID updates in place). CID is the checkpoint's id, "c" and its number in at least
// two digits; TS the time of day (hh:mm:ss, server local time); Files the number of files it holds and Note its label. Skipped marks a
// checkpoint in which no file was touched, Safety one that the web interface took before a restore. Agents are the agents that wrote
// in it, Add and Del the lines added and removed.
type Ckpt struct {
	Base
	CID     string   `json:"cid"`
	TS      string   `json:"ts"`
	Files   int      `json:"files"`
	Note    string   `json:"note"`
	Skipped bool     `json:"skipped,omitempty"`
	Safety  bool     `json:"safety,omitempty"`
	Agents  []string `json:"agents,omitempty"`
	Add     int      `json:"add,omitempty"`
	Del     int      `json:"del,omitempty"`
}

// Question is an approval question as the page shows it. ID is "q_" and 26 lowercase base32 characters; Agent names who asks (main, or a child agent).
// Cmd is the command of a shell request, else the summary of the request; Cwd the directory it runs in, relative to the project, with a
// trailing "/" ("." for the project itself); Why the reason the question was asked; Scope where the request applies (the directory,
// and the agent's own worktree when it has one). What names what a "don't ask again" would cover ("this command", "this change" or "this
// request" when nothing more) and Rule the rules it would add, joined by ", ". Kind is command, edit, read, web, trust, mcp or other,
// and Tool the harness tool that asks.
// OffersTests says that a fourth answer is offered, allowing the builds and tests of most projects for the session.
type Question struct {
	ID          string `json:"id"`
	Agent       string `json:"agent"`
	Cmd         string `json:"cmd"`
	Cwd         string `json:"cwd"`
	Why         string `json:"why"`
	Scope       string `json:"scope,omitempty"`
	What        string `json:"what"`
	Rule        string `json:"rule,omitempty"`
	Kind        string `json:"kind"`
	Tool        string `json:"tool,omitempty"`
	OffersTests bool   `json:"offersTests,omitempty"`
	// Path is the file an edit, write or patch asks to change, relative to the project, and Change the unified diff of that change
	// (at most 256 KiB, cut with a note when longer): the page shows what the person is asked to allow.
	Path   string `json:"path,omitempty"`
	Change string `json:"change,omitempty"`
}

// Ask opens a question. It is delivered for every question, from any page, and is never dropped.
type Ask struct {
	Base
	Q Question `json:"q"`
}

// Answer closes a question: Choice 1 yes, 2 yes and remember for the session, 3 no, 4 yes and allow builds and tests for the session;
// Note is what the person told the agent with a no. By says who or what resolved it: you, timeout (--ask-timeout passed), canceled
// (the turn was interrupted), closed (the session ended) or nobody (no page had the interface open for --ask-grace); for any but you the
// choice is 3. Rule is the allow rule that choice 2 or 4 added.
type Answer struct {
	Base
	QID    string `json:"qid"`
	Choice int    `json:"choice"`
	Note   string `json:"note,omitempty"`
	By     string `json:"by"`
	Rule   string `json:"rule,omitempty"`
}

// Break is a cache anomaly of an agent (ID): Kind names it, Read is the tokens read from the cache, Expected the tokens that should
// have been, and Why the explanation of the kind (at most 200 characters). Layer is the layer of the prompt that changed ("" when none
// did: the endpoint's own miss), MissUSD what the miss cost at list price when the price is known. Quiet says that the terminal's chat
// would not say it without /verbose (state.BreakNotices: the endpoint's own miss that cost less than a cent, or one past the first
// three): the page leaves it out of the feed, the cards and the count, and keeps it in the Cache view.
// ImageTokens is the estimated cost of the prompt's images (0 when none): when present, the estimate is unreliable because the
// estimator counts images at a fixed 1500 tokens but the provider bills by actual dimensions.
type Break struct {
	Base
	ID          string  `json:"id"`
	Kind        string  `json:"kind"`
	Read        int     `json:"read"`
	Expected    int     `json:"expected"`
	Why         string  `json:"why"`
	Layer       string  `json:"layer,omitempty"`
	MissUSD     float64 `json:"missUsd,omitempty"`
	Quiet       bool    `json:"quiet,omitempty"`
	ImageTokens int     `json:"imageTokens,omitempty"`
}

// Compact is a compaction of an agent's thread: the tokens before (From) and after (To), and the signed change in percent.
type Compact struct {
	Base
	ID   string `json:"id"`
	From int    `json:"from"`
	To   int    `json:"to"`
	Pct  int    `json:"pct"`
	// Summary is the compactor's summary of what the folded turns did and where the work stands; absent when it wrote none.
	Summary string `json:"summary,omitempty"`
	// Step names the plan steps a step fold folded: done, their work checked; absent for any other compaction.
	Step string `json:"step,omitempty"`
}

// Stream opens a child agent's streamed prose (ID names the child; the page shows it in the child's card, as the child's
// transcript), or with Code a file being written by any agent, the main one included (File is its project-relative path and Text the
// whole content, up to 64 KiB, at once). Rate is the characters per second at which the page types it out, and Mid names the message
// that More events continue.
type Stream struct {
	Base
	ID   string `json:"id"`
	Text string `json:"text"`
	Rate int    `json:"rate"`
	Code bool   `json:"code,omitempty"`
	// Think marks the model's reasoning (of any agent, the main one included): the page shows it folded, on demand.
	Think bool   `json:"think,omitempty"`
	File  string `json:"file,omitempty"`
	Mid   string `json:"mid,omitempty"`
}

// Diff says a write to File is complete when Done is true (the page stops the "being written" caret).
type Diff struct {
	Base
	File string `json:"file"`
	Done bool   `json:"done"`
}

// Goal is the standing goal's state: S is active, paused, met or cleared. Objective is the goal's text, Turns the continuation turns
// used out of Max (unbounded for Loop), Paused why it is paused and Reason the judge's last reason. Spec is the spec file the goal names, Rubric the project's
// rubric file the judge also holds it to, and Milestones the checkpoints the judge rules on one by one, with its last ruling.
type Goal struct {
	Base
	S          string          `json:"s"`
	Objective  string          `json:"objective,omitempty"`
	Loop       bool            `json:"loop,omitempty"`
	Turns      int             `json:"turns,omitempty"`
	Max        int             `json:"max,omitempty"`
	Paused     string          `json:"paused,omitempty"`
	Reason     string          `json:"reason,omitempty"`
	Spec       string          `json:"spec,omitempty"`
	Rubric     string          `json:"rubric,omitempty"`
	Milestones []GoalMilestone `json:"milestones,omitempty"`
}

// GoalMilestone is one milestone of a goal: its ID (M1, M2, ...), its text, whether the judge last found it met and the evidence it cited.
type GoalMilestone struct {
	ID       string `json:"id"`
	Text     string `json:"text"`
	Met      bool   `json:"met,omitempty"`
	Evidence string `json:"evidence,omitempty"`
}

// Final ends a turn of the agent the person talks to; it is sent with Turn "end". Spent is what the session had spent when the turn
// ended, as the terminal's line under the turn says it; a page draws the line from it, whenever it draws it (live, after a reload,
// or from a log whose figures it reads after the turns). Absent when nothing was spent yet.
type Final struct {
	Base
	Spent *Spent `json:"spent,omitempty"`
}

// Spent is a session's spend at a moment: Cost what was billed per token, List what the usage a subscription plan covered comes to
// at the API list price, and Plan whether such usage is in it.
type Spent struct {
	Cost float64 `json:"cost"`
	List float64 `json:"list,omitempty"`
	Plan bool    `json:"plan,omitempty"`
}

// Steer is guidance sent to an agent (To): the person's steer to the main agent, or the note that came with a no to that agent's
// question (which is sent Quiet, out of the feed).
type Steer struct {
	Base
	To    string `json:"to"`
	Text  string `json:"text"`
	Quiet bool   `json:"quiet,omitempty"`
}

// Interrupt records that the person interrupted the turn (ID "turn").
type Interrupt struct {
	Base
	ID string `json:"id"`
}

// Refuse is an action refused because nobody could be asked (a headless run, or no answer within --ask-timeout): the agent's call
// Name with its Arg and the Reason.
type Refuse struct {
	Base
	ID     string `json:"id"`
	Name   string `json:"name"`
	Arg    string `json:"arg"`
	Reason string `json:"reason"`
}

// More continues the message Mid: Text is appended to every entry that the message opened. The server merges the deltas of a message
// into one More per 100 ms. End closes the message (no more text); with Reset it marks a request that is being retried and the page
// leaves the text it shows as it is. A message is cut at 64 KiB.
type More struct {
	Base
	Mid   string `json:"mid"`
	Text  string `json:"text"`
	End   bool   `json:"end,omitempty"`
	Reset bool   `json:"reset,omitempty"`
}

// Turn marks the start or the end of a turn of the agent the person talks to: S is start or end.
type Turn struct {
	Base
	S string `json:"s"`
}

// Layers is an agent's latest prompt by layer G0..G5, in tokens (the hot tail of the conversation is counted in G5).
type Layers struct {
	Base
	ID   string `json:"id"`
	Toks [6]int `json:"toks"`
}

// Raw is a journal entry kept as encoded JSON (what the journal stores and replays).
type Raw = json.RawMessage
