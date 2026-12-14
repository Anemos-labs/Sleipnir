package wire

import "encoding/json"

// Error is the body of every non-2xx response (the shape of web.Error, plus an optional Detail) and the error type the route
// packages return: Status is the HTTP status, Msg one sentence a person can read (it is shown in a toast; never a path outside
// the project, never a secret), Code a stable identifier (docs/WEB-API.md lists them), Detail optional structured data (a trust
// challenge, the scope and reasons of a confirmation, the plan that changed).
type Error struct {
	Status int    `json:"-"`
	Msg    string `json:"error"`
	Code   string `json:"code"`
	Detail any    `json:"detail,omitempty"`
}

// Error implements the error interface.
func (e *Error) Error() string { return e.Code + ": " + e.Msg }

// Frame is one message of the page's stream before it is handed to the hub: Type is the SSE event name (docs/WEB-API.md lists the
// frames), Tab the tab it belongs to ("" for global frames), Data its JSON body. Critical frames are never dropped for a slow page;
// Coalescable frames with the same Type and Key replace each other in a slow page's queue (web.Event has the same flags).
type Frame struct {
	Type        string
	Tab         string
	Data        any
	Critical    bool
	Coalescable bool
	Key         string
}

// EvFrame is the data of an "ev" frame: one event of the tab (its Base carries the kind and the sequence number).
type EvFrame struct {
	Tab string          `json:"tab"`
	Ev  json.RawMessage `json:"ev"`
}

// MetaFrame is the data of a "meta" frame: the fields of the tab's meta that changed.
type MetaFrame struct {
	Tab   string    `json:"tab"`
	Patch MetaPatch `json:"patch"`
}

// RosterFrame is the data of a "roster" frame: the agents of the tab, replacing the earlier list.
type RosterFrame struct {
	Tab    string        `json:"tab"`
	Roster []RosterEntry `json:"roster"`
}

// TabFrame is the data of a "tab" frame: Op is add, update (a rename, a new generation, a new session id) or remove.
type TabFrame struct {
	Op  string     `json:"op"`
	Tab TabSummary `json:"tab"`
}

// ReasonFrame is the data of the "bye" frame: why the server is stopping.
type ReasonFrame struct {
	Reason string `json:"reason"`
}

// ResetFrame is the data of a "reset" frame: the tab started generation Gen (a restart), so its sequence numbers start again and the
// page fetches its snapshot.
type ResetFrame struct {
	Tab string `json:"tab"`
	Gen uint64 `json:"gen"`
}

// Hello is the body of GET /api/hello, which a page reads before it opens the stream. Boot identifies the run of the server (a page
// that finds another Boot after a lost connection starts over), Now is the server's clock in epoch milliseconds, Tabs the live
// sessions in strip order and Active the id of the one in front. Version is the program's version.
type Hello struct {
	Boot    string       `json:"boot"`
	Now     int64        `json:"now"`
	Tabs    []TabSummary `json:"tabs"`
	Server  ServerInfo   `json:"server"`
	Limits  Limits       `json:"limits"`
	UI      UIInfo       `json:"ui"`
	Active  string       `json:"active,omitempty"`
	Version string       `json:"version"`
	// StreamAfter is the hub's last event id of the page topic when the hello was made: the page opens the stream with
	// ?after=StreamAfter and loses nothing between the hello and the stream.
	StreamAfter uint64 `json:"streamAfter"`
}

// ServerInfo describes the server: its listening address as the page shows it (the Host of the request), whether it is bound to
// loopback (true for the server the command starts), and the program version: Version as the build names it, Label as a top bar
// shows it ("v0.2.28") and Build the full description (version, commit, toolchain and platform) a tooltip shows.
type ServerInfo struct {
	Addr     string `json:"addr"`
	Loopback bool   `json:"loopback"`
	Version  string `json:"version"`
	Label    string `json:"label,omitempty"`
	Build    string `json:"build,omitempty"`
}

// Limits are the limits the page respects: the largest request body in bytes, the largest message in bytes, the longest goal in
// characters, and how many questions of one tab may be open at once.
type Limits struct {
	MaxBody      int `json:"maxBody"`
	MaxMessage   int `json:"maxMessage"`
	MaxGoal      int `json:"maxGoal"`
	MaxQuestions int `json:"maxQuestions"`
}

// UIInfo identifies the embedded UI build.
type UIInfo struct {
	Version string `json:"version"`
}

// Toast is the data of a "toast" frame: a notice that is not a row of a session, shown for the tab (Tab, or any when empty) in the
// tone Kind. The page handles it; the server sends none at present.
type Toast struct {
	Tab  string `json:"tab,omitempty"`
	Text string `json:"text"`
	Kind string `json:"kind,omitempty"`
}

// Ping is the data of a "ping" frame: each tab's session time now, in seconds.
type Ping struct {
	Now map[string]float64 `json:"now"`
}

// TabSummary is a live tab as lists show it. ID is the tab's id and SID the id of the session it hosts, which names its directory
// among the recorded sessions. Gen counts the generations of the tab (each restart starts one), CreatedAt is epoch milliseconds and
// Order the position in the strip. Headless marks a session in which nobody is expected to answer questions: its questions are
// refused after --ask-timeout, or it follows a session that another process runs.
type TabSummary struct {
	ID        string `json:"id"`
	SID       string `json:"sid"`
	Name      string `json:"name"`
	Cwd       string `json:"cwd"`
	Gen       uint64 `json:"gen"`
	Headless  bool   `json:"headless,omitempty"`
	CreatedAt int64  `json:"createdAt"`
	Order     int    `json:"order"`
	// Pinned says the tab's session is pinned: the server tries to open it again, in a tab of its own, each time it starts (one that
	// needs a confirmation is left to the person).
	Pinned bool `json:"pinned,omitempty"`
	// Run is research, scan or pentest once such a run started in the tab (the first one: the sidebar marks the session with it).
	Run string `json:"run,omitempty"`
	// Model and Mode are, for the tab of a session another process runs (a watched one), the model and the permission mode its log
	// says it runs with; meta frames bring their changes. A tab the page runs has them in its meta.
	Model string `json:"model,omitempty"`
	Mode  string `json:"mode,omitempty"`
}

// RosterEntry is one agent of a tab: the main agent (ID "main", Depth 0, no Parent) or a child agent of the agent tree. The roster
// lists them in tree order: the main agent first, then each agent's children in the order they were started, each followed by its
// own children (depth first). ID is the agent's id (a child's is made from its name or its kind of work, unique in the session),
// Parent the agent that started it and Depth how far below the main agent it is (1 for a child of the main agent). Name is the short
// name its parent gave it, Work its kind of work (plan, code, test, review, research or docs), Model the model it runs on (for an
// external agent, "acp:" and its name, with External set) and Isolation where it works: worktree (a git worktree of its own, merged
// back into its parent's directory), shared (its parent's directory) or readonly. Spawn is the session time at which it started. What
// an agent is doing is in its State events, how its work goes in its Agent events, and what it costs in its Use events.
type RosterEntry struct {
	ID        string  `json:"id"`
	Parent    string  `json:"parent,omitempty"`
	Depth     int     `json:"depth"`
	Name      string  `json:"name,omitempty"`
	Work      string  `json:"work,omitempty"`
	Model     string  `json:"model"`
	Isolation string  `json:"isolation,omitempty"`
	External  bool    `json:"external,omitempty"`
	Spawn     float64 `json:"spawn"`
}

// Rule is a permission rule with its origin as the Permissions page shows it. Effect is allow, deny or ask; Origin says where the rule
// comes from (a configuration layer, a built-in protection, a flag or the session), File the file that holds it and Fixed that it
// cannot be removed from the page.
type Rule struct {
	Effect string `json:"effect"`
	Rule   string `json:"rule"`
	Origin string `json:"origin"`
	File   string `json:"file,omitempty"`
	Note   string `json:"note,omitempty"`
	Fixed  bool   `json:"fixed,omitempty"`
}

// QueuedLine is a message typed while a turn runs, waiting for the next turn. Kind says what it is: "message" (a line for the agent,
// which can be sent now as a steer, edited or dropped), "command" (a slash line, which can be edited or dropped) or "action" (something
// the session does for the page, such as a goal change, which stays).
type QueuedLine struct {
	ID   string `json:"id"`
	Text string `json:"text"`
	Kind string `json:"kind,omitempty"`
}

// QueuedDrop is the answer to dropping a queued line or sending it now: the line as it was queued, so the page can put its text back
// in the message box, Steered when it went to the running turn as a steer, and Started when it started its own turn at once (false:
// it waits in the queue — retained because its delivery switches change the session's standing state, or the tab took work meanwhile).
type QueuedDrop struct {
	ID      string `json:"id"`
	Text    string `json:"text"`
	Kind    string `json:"kind"`
	Steered bool   `json:"steered,omitempty"`
	Started bool   `json:"started,omitempty"`
}

// MetaPatch is a change to a tab's meta, the settings and state of the session that the page shows (its directory, model, mode,
// effort, budget, delegation policy, launch flags, rules, goal, queued lines and whether a turn runs); only set fields are sent. Pointers
// distinguish "unset" from zero, and a pointer to an empty slice or map sends an empty value (the last rule removed, the queue
// drained). Launch is the `sleipnir chat` command line that starts the same session again (staged flags included), StartedAt (epoch
// milliseconds) the moment this run began, which the session time of its events counts from, and ResumedFrom the recorded session
// that it continues.
type MetaPatch struct {
	Cwd    *string  `json:"cwd,omitempty"`
	Model  *string  `json:"model,omitempty"`
	Mode   *string  `json:"mode,omitempty"`
	Effort *string  `json:"effort,omitempty"`
	Budget *float64 `json:"budget,omitempty"`
	// Agents is the session's delegation policy: the models its agents may start children on and the caps of its agent tree.
	Agents       *AgentPolicy `json:"agents,omitempty"`
	TrustProject *bool        `json:"trustProject,omitempty"`
	NoMcp        *bool        `json:"noMcp,omitempty"`
	// Git is the session's git mode (local, fork, github): what its agents may publish to a code host.
	Git *string `json:"git,omitempty"`
	// NextGit is the git mode the session takes when it starts again: the one staged for its next start (PATCH .../launch), else the
	// one it runs with.
	NextGit *string `json:"nextGit,omitempty"`
	// NoMemory says the session was started without the global memory (--no-memory).
	NoMemory *bool `json:"noMemory,omitempty"`
	// CompactAt is the share of each model's context window, in percent, at which the session's compaction starts as it was asked for
	// (--compact-at); 0 leaves it to the configuration.
	CompactAt *int `json:"compactAt,omitempty"`
	// Sandbox is where the session's commands run (--sandbox: docker or docker=IMAGE; "" on the host), and SandboxNetwork whether
	// they may use the network there (--sandbox-network).
	Sandbox        *string `json:"sandbox,omitempty"`
	SandboxNetwork *bool   `json:"sandboxNetwork,omitempty"`
	// Frontier is the session's frontier help: whether its agents may ask a frontier agent, what it sees and how many questions.
	Frontier *AgentFrontier `json:"frontier,omitempty"`
	// RoleModels are the models of the session's service roles (compactor, judge, fallback, embedder, reranker, vision) by role, and
	// "default" for the session's own model.
	RoleModels  *map[string]string `json:"roleModels,omitempty"`
	Rules       *[]Rule            `json:"rules,omitempty"`
	GoalText    *string            `json:"goalText,omitempty"`
	Launch      *string            `json:"launch,omitempty"`
	StartedAt   *int64             `json:"startedAt,omitempty"`
	Headless    *bool              `json:"headless,omitempty"`
	SessionDir  *string            `json:"sessionDir,omitempty"`
	AskTimeout  *string            `json:"askTimeout,omitempty"`
	ResumedFrom *RecordedSession   `json:"resumedFrom,omitempty"`
	Queued      *[]QueuedLine      `json:"queued,omitempty"`
	Running     *bool              `json:"running,omitempty"`
	// AutoFix and AutoMerge are the person's standing delivery state (the composer's switches): what the session's next objective
	// is authorized with when a message carries no switches of its own.
	AutoFix   *bool `json:"autoFix,omitempty"`
	AutoMerge *bool `json:"autoMerge,omitempty"`
	// Jobs are the background jobs the session's agents started (dev servers, watchers), oldest first, with the local addresses
	// their output named, then the strays their finished commands left running (Job.Kind "stray"): what /jobs lists.
	Jobs *[]Job `json:"jobs,omitempty"`
}

// Job is a background job of a session: its id (job_1), the agent that started it, its command and optional description (first lines, clipped), its
// state (running, exited or killed) with the exit status once it has ended, the epoch milliseconds it started at, and the local
// addresses (http://localhost:5173/) its output named, at most four.
type Job struct {
	ID          string   `json:"id"`
	Agent       string   `json:"agent"`
	Command     string   `json:"command"`
	Description string   `json:"description,omitempty"`
	Status      string   `json:"status"`
	Exit        *int     `json:"exit,omitempty"`
	Started     int64    `json:"started"`
	URLs        []string `json:"urls,omitempty"`
	// Kind is "stray" for a process group an agent's finished command left running (a server started with "server &" inside an
	// ordinary command, or what a background job left once it ended): its ID is "p" and the group id, its Status is "running",
	// and Procs lists its live processes. Empty for a background job.
	Kind  string    `json:"kind,omitempty"`
	Procs []JobProc `json:"procs,omitempty"`
}

// ToolDetail is one tool call read whole from the session's log (GET /api/sessions/{id}/tools/{agent}/{tid}): what a tool row
// (Tool), which shows a line of each, leaves out. Tool is the tool's name as the harness knows it (bash), Name as the rows show it
// (Bash); Arg is the whole command, path or pattern the row shows clipped; Input the whole arguments as indented JSON. Output is
// the whole result the agent was shown, or its complete text when the agent was shown a shortened one (Full); Cut counts the
// bytes left out of the middle of a very long one, Chars the length of the complete result. HasOutput is false when the log
// holds no result text yet; Running while the call has no result. At is the epoch milliseconds the call started at.
type ToolDetail struct {
	Agent string `json:"agent"`
	TID   string `json:"tid"`
	Tool  string `json:"tool"`
	Name  string `json:"name"`
	Arg   string `json:"arg"`
	Input string `json:"input"`
	// InputCut says Input was cut to translate.DetailMaxInput bytes: it is not the whole of the arguments (nor, then, JSON).
	InputCut  bool   `json:"inputCut,omitempty"`
	Output    string `json:"output"`
	HasOutput bool   `json:"hasOutput"`
	Full      bool   `json:"full,omitempty"`
	Cut       int    `json:"cut,omitempty"`
	Chars     int    `json:"chars,omitempty"`
	Error     bool   `json:"error,omitempty"`
	Refused   bool   `json:"refused,omitempty"`
	Running   bool   `json:"running,omitempty"`
	Ms        int64  `json:"ms,omitempty"`
	At        int64  `json:"at,omitempty"`
}

// JobProc is one live process of a stray (Job.Kind "stray"): its pid and its command line, clipped.
type JobProc struct {
	PID int    `json:"pid"`
	Cmd string `json:"cmd"`
}

// TabSnapshot is the full state of a tab for a late joiner. Gen is the tab's generation, Seq the sequence number of the last event
// included and Now the session time in seconds at which the snapshot was made. Keyframe is a short set of events, stamped with the time
// of the first retained event, that stands for what the tab's journal no longer holds (each agent's token table and request ratios,
// its layers and state, the tasks, the plan, the goal and the checkpoints); Events are the retained journal events in Seq order, so
// that a page's log is Keyframe followed by Events. Hist lists the lines the person sent (for the arrow keys) and Questions the open
// questions. The journal keeps the newest 50,000 events or 32 MiB of JSON.
type TabSnapshot struct {
	Tab       TabSummary        `json:"tab"`
	Gen       uint64            `json:"gen"`
	Seq       uint64            `json:"seq"`
	Now       float64           `json:"now"`
	Meta      MetaPatch         `json:"meta"`
	Roster    []RosterEntry     `json:"roster"`
	Keyframe  []json.RawMessage `json:"keyframe"`
	Events    []json.RawMessage `json:"events"`
	Hist      []string          `json:"hist"`
	Questions []Question        `json:"questions"`
}

// OpenQuestion is a question with the tab it belongs to (the inbox of every session): T0 is the session time at which it was asked.
type OpenQuestion struct {
	Tab string   `json:"tab"`
	Q   Question `json:"q"`
	T0  float64  `json:"t0"`
}

// NewSessionRequest is the New session dialog: every chat flag it shows, plus a name and a first goal. Cwd is an absolute path of a
// folder on the server's machine: one of the projects the server lists, or any other folder that exists (or that CreateDir makes),
// which raises what the request needs confirmed. CreateDir makes the last part of Cwd when it does not exist yet (its parent must,
// unless CreateParents asks for the folders above it to be made too);
// GitInit makes an empty folder, or the one CreateDir makes, a git repository with an empty first commit. Neither is a chat flag.
// Rules are --allow rules, Budget is in US dollars (0 is no limit; absent leaves it to the server's configuration), RoleModels maps a
// service role (compactor, judge, fallback, embedder, reranker, vision) to the model it runs on, and Agents is the delegation policy
// of the session (absent: the configuration's agents section).
type NewSessionRequest struct {
	Name          string   `json:"name,omitempty"`
	Cwd           string   `json:"cwd"`
	CreateDir     bool     `json:"createDir,omitempty"`
	CreateParents bool     `json:"createParents,omitempty"`
	GitInit       bool     `json:"gitInit,omitempty"`
	Model         string   `json:"model,omitempty"`
	Mode          string   `json:"mode,omitempty"`
	Budget        *float64 `json:"budget,omitempty"`
	Rules         []string `json:"rules,omitempty"`
	TrustProject  bool     `json:"trustProject"`
	NoMcp         bool     `json:"noMcp,omitempty"`
	// NoMemory starts the session without the global memory (--no-memory).
	NoMemory bool `json:"noMemory,omitempty"`
	// Sandbox runs the session's commands in a container (--sandbox: docker or docker=IMAGE; "" runs them on the host), and
	// SandboxNetwork lets them use the network there (--sandbox-network).
	Sandbox        string            `json:"sandbox,omitempty"`
	SandboxNetwork bool              `json:"sandboxNetwork,omitempty"`
	GoalText       string            `json:"goalText,omitempty"`
	Effort         string            `json:"effort,omitempty"`
	RoleModels     map[string]string `json:"roleModels,omitempty"`
	// Agents is the session's delegation policy; nil takes the configuration's agents section.
	Agents *AgentPolicy `json:"agents,omitempty"`
	// Frontier, when set and enabled, turns frontier help on for the session (--frontier and its --frontier-* flags); nil leaves it to
	// the configuration's agents.frontier.
	Frontier *AgentFrontier `json:"frontier,omitempty"`
	// CompactAt is the percentage of each model's context window at which agents' compaction starts, 10 to 90 (--compact-at);
	// nil or 0 leaves it to the configuration (cache.compact_at_percent, else 25).
	CompactAt *int `json:"compactAt,omitempty"`
	// Git is what the session may publish to a code host (--git: local, fork or github); "" leaves it to the configuration's
	// permissions.git, else local.
	Git string `json:"git,omitempty"`
}

// ResumeRequest resumes a recorded session ("latest" or a session id) in a new tab.
type ResumeRequest struct {
	From string `json:"from"`
	Name string `json:"name,omitempty"`
	Cwd  string `json:"cwd,omitempty"`
}

// RestartRequest is the restart family: Kind new, clear, restart or model; Fresh starts the chat empty. RoleModels sets the models
// of service roles for the new run.
type RestartRequest struct {
	Kind       string            `json:"kind"`
	Model      string            `json:"model,omitempty"`
	RoleModels map[string]string `json:"roleModels,omitempty"`
	Fresh      bool              `json:"fresh"`
	Flags      []string          `json:"flags,omitempty"`
}

// RewindRequest names a person's message by its Point (wire.Say) in the session's log, read in the tab's generation Gen. What is
// "plan" (what a rewind there would do: RewindPlan), "conversation" (the tab continues from the conversation as it was before the
// message: a resume of a copy of the log up to that point, or an empty chat before the first finished turn; the session it leaves
// stays recorded) or "fork" (a new tab continues from that point, and this one runs on; Point 0 forks the whole session, its log as
// it is now). The files are put back by the workspace's restore of the checkpoint the plan names.
type RewindRequest struct {
	Point uint64 `json:"point"`
	Gen   uint64 `json:"gen"`
	What  string `json:"what"`
}

// RewindPlan says what a rewind to a message does: Ckpt is the checkpoint whose restore puts the files back as they were before it
// ("" when no file changed since); Fresh is true when the conversation before it is empty (the message started the first turn).
type RewindPlan struct {
	Ckpt  string `json:"ckpt"`
	Fresh bool   `json:"fresh"`
}

// MessageRequest is a line sent from the composer: Text is what reaches the agent, Display what the transcript shows (the line as
// typed, when it differs), ClientID makes a repeated request return the first answer. AutoFix and AutoMerge carry the state of the
// composer's switches when the page sends from them (a pointer to a bool: present, either true or false, so unchecking a switch turns
// delivery off for the message); a send that names neither leaves the session's delivery as it is.
type MessageRequest struct {
	AutoFix   *bool  `json:"autoFix,omitempty"`
	AutoMerge *bool  `json:"autoMerge,omitempty"`
	Text      string `json:"text"`
	Display   string `json:"display,omitempty"`
	ClientID  string `json:"clientId,omitempty"`
}

// ImageUpload is the body of POST /api/sessions/{id}/images: a picture to attach to a message, in base64, with the name it
// is shown and mentioned by.
type ImageUpload struct {
	Name string `json:"name,omitempty"`
	Data string `json:"data"`
}

// ImageStored is the answer to an ImageUpload: the blob the picture is stored under, its type and size, and the token a
// message carries to attach it ([[image:REF|name]]). The page shows the picture from GET /api/sessions/{id}/images/{ref}.
type ImageStored struct {
	Ref   string `json:"ref"`
	Type  string `json:"type"`
	Bytes int    `json:"bytes"`
	Token string `json:"token"`
}

// SendResult says whether a message was delivered now or queued behind the running turn. Steered is a message sent while the goal's
// own turn runs: it went to that turn as a steer, and nothing waits (ID is empty).
type SendResult struct {
	Queued   bool   `json:"queued"`
	Position int    `json:"position,omitempty"`
	ID       string `json:"id"`
	Steered  bool   `json:"steered,omitempty"`
}

// CommandRequest is a slash line the page has no handler for (custom commands, skills, MCP prompts, /mcp reconnect) or that the
// server runs as the route it stands for (/mode, /allow, /model, /restart and the like).
type CommandRequest struct {
	Line string `json:"line"`
}

// CommandResult is what a slash line did: Output is its text (shown as a local card), Sent whether a prompt went to the agent.
type CommandResult struct {
	Output string `json:"output,omitempty"`
	Sent   bool   `json:"sent"`
	Title  string `json:"title,omitempty"`
}

// AnswerRequest answers a question.
type AnswerRequest struct {
	Choice int    `json:"choice"`
	Note   string `json:"note,omitempty"`
}

// AnswerResult says what an answer did: Rule is the allow rule a choice 2 added.
type AnswerResult struct {
	OK   bool   `json:"ok"`
	Rule string `json:"rule,omitempty"`
}

// GoalRequest sets, pauses, resumes or clears the standing goal.
type GoalRequest struct {
	AutoFix   bool   `json:"autoFix,omitempty"`
	AutoMerge bool   `json:"autoMerge,omitempty"`
	Action    string `json:"action"`
	Text      string `json:"text,omitempty"`
}

// ResearchRun is one deep research run of the project, for the Research view.
type ResearchRun struct {
	Slug     string `json:"slug"`
	Question string `json:"question"`
	Depth    string `json:"depth"`
	Mode     string `json:"mode"` // report, or kickoff: research before a goal
	Phase    string `json:"phase"`
	Created  string `json:"created"` // RFC 3339
	Built    bool   `json:"built"`   // a wiki of the run's current state was built
	Problems int    `json:"problems"`
	Sources  int    `json:"sources"`
	Domains  int    `json:"domains"`
	Findings int    `json:"findings"`
	Snippets int    `json:"snippets"`
	Pages    int    `json:"pages"`
	Planned  int    `json:"planned"`
	OpenGaps int    `json:"openGaps"`
	Active   bool   `json:"active"` // the run a goal drives now
	// NoFactCheck: the run's depth has no fact-check round (quick), so the view leaves that phase out.
	NoFactCheck bool `json:"noFactCheck,omitempty"`
}

// ResearchDepth is a depth a run can have, with what it asks for.
type ResearchDepth struct {
	ID      string `json:"id"`
	Title   string `json:"title"`
	About   string `json:"about"`
	Tracks  int    `json:"tracks"`
	Sources int    `json:"sources"`
	Pages   string `json:"pages"`
}

// ResearchRequest starts a research run (/research DEPTH QUESTION) or exports a run's wiki into a directory of the project.
type ResearchRequest struct {
	Action   string `json:"action"` // start or export
	Question string `json:"question,omitempty"`
	Depth    string `json:"depth,omitempty"`
	Slug     string `json:"slug,omitempty"`
	Dir      string `json:"dir,omitempty"`
}

// ScanRun is one deep scan of the project, for the Deep scan view.
type ScanRun struct {
	Slug    string `json:"slug"`
	Commit  string `json:"commit"`
	Depth   string `json:"depth"`
	Focus   string `json:"focus,omitempty"`
	Phase   string `json:"phase"`
	Created string `json:"created"` // RFC 3339
	Wanted  int    `json:"wanted"`  // the child agents the scan asks for at a time
	// Workers is the child agents of this session running now, on the scan the session works on now; 0 otherwise.
	Workers  int `json:"workers,omitempty"`
	Problems int `json:"problems"`
	Files    int `json:"files"`
	Funcs    int `json:"funcs"`
	Lines    int `json:"lines"`
	Shards   int `json:"shards"`
	Mapped   int `json:"mapped"`
	Hunted   int `json:"hunted"`
	// Seams counts where edges join two shards, SeamsDue those the hunt must check and SeamsChecked those checked.
	Seams        int `json:"seams,omitempty"`
	SeamsDue     int `json:"seamsDue,omitempty"`
	SeamsChecked int `json:"seamsChecked,omitempty"`
	Points       int `json:"points"`
	Edges        int `json:"edges"`
	Leads        int `json:"leads"`
	Open         int `json:"open"`
	Confirmed    int `json:"confirmed"`
	Unproven     int `json:"unproven"`
	Rejected     int `json:"rejected"`
	// BySeverity counts the findings: the confirmed leads and the unproven ones.
	BySeverity map[string]int `json:"bySeverity"`
	Active     bool           `json:"active"` // the scan the session works on now
	// Previous is the scan this one reruns, and Review is set when the scan reviews a change rather than the whole code.
	Previous string `json:"previous,omitempty"`
	Review   bool   `json:"review,omitempty"`
}

// ScanDepth is a depth a scan can have, with what it asks for.
type ScanDepth struct {
	ID         string `json:"id"`
	Title      string `json:"title"`
	About      string `json:"about"`
	ShardFuncs int    `json:"shardFuncs"`
	ShardLines int    `json:"shardLines"`
	Verifiers  int    `json:"verifiers"`
	Defender   bool   `json:"defender"`
	ProveFrom  string `json:"proveFrom,omitempty"`
}

// ScanRequest starts a scan (/scan DEPTH [DIR]), reruns one (/scan rerun SCAN), drafts or opens an issue for a finding, or sets
// the goal that fixes one.
type ScanRequest struct {
	Action string `json:"action"` // start, rerun, issue-draft, issue or fix
	Depth  string `json:"depth,omitempty"`
	Focus  string `json:"focus,omitempty"`
	Slug   string `json:"slug,omitempty"`
	Lead   string `json:"lead,omitempty"`
	// Title and Body are the issue as the person edited it (issue); Repo is the repository the draft named for it (owner/name),
	// where it is opened.
	Title string `json:"title,omitempty"`
	Body  string `json:"body,omitempty"`
	Repo  string `json:"repo,omitempty"`
	// AutoFix and AutoMerge carry a fix through its pull request (fix).
	AutoFix   bool `json:"autoFix,omitempty"`
	AutoMerge bool `json:"autoMerge,omitempty"`
	// Pull fast-forwards the project from its upstream before the rerun (rerun).
	Pull bool `json:"pull,omitempty"`
}

// ScanCloneRequest clones a repository for a scan: the clone is made with git's hooks and symbolic links off, and the scan is
// created in it, ready for a session started there.
type ScanCloneRequest struct {
	URL   string `json:"url"`
	Depth string `json:"depth,omitempty"`
	// Progress is an id the page chose (1 to 64 letters, digits and dashes) to follow the clone by, with GET
	// /api/scan/clone/progress?id=; empty follows nothing.
	Progress string `json:"progress,omitempty"`
}

// CloneProgress is how far a clone for a scan is: the phase (clone while git runs, inventory while the scan is created), git's
// last progress line, its share in percent (-1 when the line has none), the seconds since it started and whether the request has
// answered.
type CloneProgress struct {
	Phase   string `json:"phase"`
	Line    string `json:"line"`
	Percent int    `json:"percent"`
	Seconds int    `json:"seconds"`
	Done    bool   `json:"done,omitempty"`
}

// SandboxStatus says whether a session can have a sandbox on this machine (--sandbox docker): the docker command is installed
// and its engine answers. Why says what is missing when it cannot.
type SandboxStatus struct {
	Available bool   `json:"available"`
	Why       string `json:"why,omitempty"`
}

// ModeRequest sets the permission mode (default, accept-edits, plan, bypass or yolo); bypass and yolo need an X-Confirm id.
type ModeRequest struct {
	Mode string `json:"mode"`
}

// ModelRequest sets the model of the session's main agent (Role empty or "default") or of a service role (compactor, judge,
// fallback, embedder, reranker or vision). Roles applies several models at once (role → model, the session's own under "default"),
// so the page's Apply sends every pending change in one request: the session's model alone moves the session in place, beside service
// roles' models the session restarts once carrying them all. The models child agents may use are the delegation policy's (AgentPolicy).
type ModelRequest struct {
	Ref   string            `json:"ref,omitempty"`
	Role  string            `json:"role,omitempty"`
	Roles map[string]string `json:"roles,omitempty"` // several models to set together (role → model, the session's own under "default"); wins over Role/Ref when not empty
	// Now, for the main agent's model while a turn runs: the turn stops, the conversation moves, and the agent goes on with what it
	// was doing on the new model (the way out when the model's provider does not answer). It applies to the main agent's model (Ref
	// with an empty or "default" Role, or "default" in Roles); without it the change waits for the turn.
	Now bool `json:"now,omitempty"`
}

// EffortRequest sets the reasoning effort.
type EffortRequest struct {
	Level string `json:"level"`
}

// EffortResult is the level requested and the level the model applies.
type EffortResult struct {
	Requested string `json:"requested"`
	Applied   string `json:"applied"`
}

// BudgetRequest sets the budget in US dollars; Off removes it.
type BudgetRequest struct {
	USD float64 `json:"usd,omitempty"`
	Off bool    `json:"off,omitempty"`
}

// CompactRequest folds the thread now, keeping Focus in view.
type CompactRequest struct {
	Focus string `json:"focus,omitempty"`
}

// LaunchPatch stages flags that apply when the session starts again. Agents stages a delegation policy for the next run, Git the
// git mode (--git: local, fork or github).
type LaunchPatch struct {
	NoMcp        *bool        `json:"noMcp,omitempty"`
	TrustProject *bool        `json:"trustProject,omitempty"`
	Agents       *AgentPolicy `json:"agents,omitempty"`
	Git          *string      `json:"git,omitempty"`
	// CompactAt is --compact-at (10 to 90; 0 the configuration's), NoMemory --no-memory, Sandbox --sandbox ("" the host, docker or
	// docker=IMAGE) and SandboxNetwork --sandbox-network.
	CompactAt      *int    `json:"compactAt,omitempty"`
	NoMemory       *bool   `json:"noMemory,omitempty"`
	Sandbox        *string `json:"sandbox,omitempty"`
	SandboxNetwork *bool   `json:"sandboxNetwork,omitempty"`
	// Frontier, FrontierAccess (question or read) and FrontierCalls are --frontier, --frontier-access and --frontier-calls: frontier
	// help for the session on top of what the configuration turns on.
	Frontier       *bool   `json:"frontier,omitempty"`
	FrontierAccess *string `json:"frontierAccess,omitempty"`
	FrontierCalls  *int    `json:"frontierCalls,omitempty"`
}

// RuleRequest adds (Effect allow, deny, ask) or removes a session rule; "tests" stands for the tests preset.
type RuleRequest struct {
	Effect string `json:"effect,omitempty"`
	Rule   string `json:"rule"`
	Origin string `json:"origin,omitempty"`
}

// RuleResult says how many rules were added or removed.
type RuleResult struct {
	Added   int `json:"added,omitempty"`
	Removed int `json:"removed,omitempty"`
}

// PermCheckRequest is the "Would it ask?" tester: Tool Bash, Edit or Read, Arg a command or a path.
type PermCheckRequest struct {
	Tool string `json:"tool"`
	Arg  string `json:"arg"`
}

// PermVerdict is the tester's answer: D allowed, ask or refused; Why names the rule or the mode; Cls ok, warm or err.
type PermVerdict struct {
	D   string `json:"d"`
	Why string `json:"why"`
	Cls string `json:"cls"`
}

// Project is a directory a new session may start in.
type Project struct {
	Dir     string `json:"dir"`
	Root    string `json:"root"`
	Name    string `json:"name"`
	Trust   string `json:"trust"`
	Files   int    `json:"files"`
	Default bool   `json:"default,omitempty"`
}

// DirListing answers GET /api/fs/dirs: the subfolders that complete a path being typed, and what the path typed is.
type DirListing struct {
	// Dir is the folder whose subfolders are listed and Prefix what a name has to start with (the unfinished last part of the path);
	// both are empty when the path could not be read as a path.
	Dir    string `json:"dir"`
	Prefix string `json:"prefix"`
	// Entries are the subfolders of Dir that start with Prefix, best first; More says there are others than those listed.
	Entries []DirEntry `json:"entries"`
	More    bool       `json:"more,omitempty"`
	// Home is the home folder (what a leading ~ stands for) and Sep the separator of paths on the server's machine.
	Home  string   `json:"home"`
	Sep   string   `json:"sep"`
	State DirState `json:"state"`
}

// DirEntry is a subfolder offered to complete a path: Repo says it holds a git repository, Link that it is a link to a folder.
type DirEntry struct {
	Name string `json:"name"`
	Path string `json:"path"`
	Repo bool   `json:"repo,omitempty"`
	Link bool   `json:"link,omitempty"`
}

// DirState is what a path typed names: Path is its absolute form (a leading ~ and a relative path resolved), Exists and Dir say
// whether there is a folder, Readable whether its entries can be listed, ParentOK whether its parent is a folder (so that it can be
// made), Known whether it is one of the server's projects, Empty whether the folder has nothing in it, Inaccessible that the server
// could not look at the path at all (it is there, as far as anyone can tell, and nothing can start in it). Git is "repo" for the top of
// a git repository, "inside" for a folder within another one (GitRoot), "bare" for a bare repository (a git directory with no work
// tree), "none" otherwise. Verify are the checks its files suggest.
type DirState struct {
	Path     string `json:"path"`
	Exists   bool   `json:"exists"`
	Dir      bool   `json:"dir"`
	Readable bool   `json:"readable"`
	ParentOK bool   `json:"parentOk"`
	Known    bool   `json:"known"`
	Empty    bool   `json:"empty"`
	// Inaccessible is a path that could not be looked at (permission, a link that loops): not a path to make or to take for absent.
	Inaccessible bool         `json:"inaccessible,omitempty"`
	Git          string       `json:"git"`
	GitRoot      string       `json:"gitRoot,omitempty"`
	Verify       []VerifyHint `json:"verify"`
	// Repo is what git says of the repository when the path is its root (Git "repo") or a bare repository (Git "bare"); absent when
	// git could not be asked in time.
	Repo *RepoState `json:"repo,omitempty"`
}

// RepoState is what a repository says about giving child agents worktrees in it: Bare (no work tree), HasCommits (a commit to cut the
// children's worktrees from), Branch (the checked-out branch; Detached when HEAD is on none), and Clean (nothing staged, modified or
// untracked).
type RepoState struct {
	Bare       bool   `json:"bare,omitempty"`
	HasCommits bool   `json:"hasCommits"`
	Branch     string `json:"branch,omitempty"`
	Detached   bool   `json:"detached,omitempty"`
	Clean      bool   `json:"clean"`
}

// VerifyHint is a command that checks a project of the kind a folder looks like (Cmd) and the file that says so (Why).
type VerifyHint struct {
	Cmd string `json:"cmd"`
	Why string `json:"why"`
}

// RecordedSession is a session directory on disk that no tab hosts, as the Sessions view and the Resume dialog read it.
type RecordedSession struct {
	ID    string `json:"id"`
	Name  string `json:"name,omitempty"`
	First string `json:"first"`
	Model string `json:"model"`
	// Provider is the provider the session ran on (session.start carries both): a resume that names the model alone would
	// route it to the default provider, so the page qualifies a bare id with this before it offers it.
	Provider    string  `json:"provider,omitempty"`
	Cost        float64 `json:"cost"`
	MB          float64 `json:"mb"`
	AgeS        float64 `json:"ageS"`
	Agents      int     `json:"agents"`
	Resumable   bool    `json:"resumable"`
	Dur         float64 `json:"dur"`
	Interrupted bool    `json:"interrupted,omitempty"`
	Cwd         string  `json:"cwd,omitempty"`
	LastWritten int64   `json:"lastWritten"`
	Locked      bool    `json:"locked,omitempty"`
	// List is what a subscription plan covered, at the API list price, and Plan says the session ran on one: a page shows Cost+List
	// marked as the plan's (session.Summary). A session whose last run wrote no session.end has the sum of that run's responses added.
	List float64 `json:"list,omitempty"`
	Plan bool    `json:"plan,omitempty"`
	// Pinned says the session is pinned: the server tries to reopen it when it starts (one that needs a confirmation is left to the
	// person).
	Pinned bool `json:"pinned,omitempty"`
	// Effort is the reasoning effort the session last ran with (session.Meta), "" when it ran with none: a resume reads it back
	// and runs the session as it last ran.
	Effort string `json:"effort,omitempty"`
}

// PruneRequest asks what `sessions prune` would delete, or deletes it (Apply: the route needs an X-Confirm id).
type PruneRequest struct {
	OlderThan string `json:"olderThan"`
	Keep      int    `json:"keep"`
	Apply     bool   `json:"apply,omitempty"`
}

// PrunePlan is the sessions a prune deletes and their size.
type PrunePlan struct {
	List    []RecordedSession `json:"list"`
	MB      float64           `json:"mb"`
	Applied bool              `json:"applied"`
	Error   string            `json:"error,omitempty"`
	Kept    []string          `json:"branchesKept,omitempty"`
}

// DeleteRecordedRequest deletes the named recorded sessions (the route needs a confirmation for exactly those ids).
type DeleteRecordedRequest struct {
	IDs []string `json:"ids"`
}

// ConfirmRequest is the body of POST /api/confirm (a built-in route of internal/web): the scope of the privileged action, which the
// refusal that asked for the confirmation names (docs/WEB-API.md lists the scopes).
type ConfirmRequest struct {
	Scope string `json:"scope"`
}

// ConfirmID is the answer of POST /api/confirm: a single-use id for the scope, sent back as the X-Confirm header.
type ConfirmID struct {
	ID        string `json:"id"`
	Scope     string `json:"scope"`
	ExpiresIn int    `json:"expires_in"`
}

// TrustChallenge is the Detail of a 409 trust_required: what the person is asked to trust, and the confirmation id (issued for
// Scope) that the repeated request sends as X-Confirm.
type TrustChallenge struct {
	Dir     string      `json:"dir"`
	Files   []TrustFile `json:"files"`
	Digest  string      `json:"digest"`
	Changed string      `json:"changed,omitempty"`
	Partial bool        `json:"partial,omitempty"`
	Confirm string      `json:"confirm"`
	Scope   string      `json:"scope"`
}

// TrustFile is one file of a project's footprint.
type TrustFile struct {
	Path  string `json:"path"`
	Kind  string `json:"kind"`
	Bytes int64  `json:"bytes"`
	Hash  string `json:"hash"`
}

// PentestRun is one penetration test of the project, for the Pentest view.
type PentestRun struct {
	Slug      string `json:"slug"`
	Target    string `json:"target"`
	Goal      string `json:"goal,omitempty"`
	Depth     string `json:"depth"`
	Phase     string `json:"phase"`
	Created   string `json:"created"` // RFC 3339
	Problems  int    `json:"problems"`
	Assets    int    `json:"assets"`
	InScope   int    `json:"inScope"`
	Intents   int    `json:"intents"`
	Open      int    `json:"open"`
	Facts     int    `json:"facts"`
	Findings  int    `json:"findings"`
	Confirmed int    `json:"confirmed"`
	Traffic   int    `json:"traffic"`
	// Covered is the covered share of the in-scope assets, -1 when nothing is in scope.
	Covered  float64        `json:"covered"`
	ByType   map[string]int `json:"byType,omitempty"`
	Severity map[string]int `json:"bySeverity,omitempty"`
	Active   bool           `json:"active"`
	// Proxy is the recording proxy's address while it runs, "" when it does not.
	Proxy string `json:"proxy,omitempty"`
}

// PentestDepth is a depth a run can have, with what it asks for.
type PentestDepth struct {
	ID         string `json:"id"`
	Title      string `json:"title"`
	About      string `json:"about"`
	Workers    int    `json:"workers"`
	Confirmers int    `json:"confirmers"`
	Reproduce  string `json:"reproduce,omitempty"`
}

// PentestRequest starts a run (/pentest DEPTH TARGET GOAL) or acts on one.
type PentestRequest struct {
	Action string `json:"action"` // start, close, report
	Target string `json:"target,omitempty"`
	Goal   string `json:"goal,omitempty"`
	Depth  string `json:"depth,omitempty"`
	Slug   string `json:"slug,omitempty"`
}
