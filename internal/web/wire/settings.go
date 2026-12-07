package wire

// The shapes in this file are the answers the Settings and Tools pages read: the model catalogue, providers, tool servers, skills,
// commands and hooks, configuration layers, permissions, trust, the schedule and the doctor. None carries a secret: a key is never
// returned, and environment and header values are withheld.

// ModelRow is one model of the catalogue. In, Out and Cached are US dollars per million tokens; nil means the price is unknown. Plan
// marks a ChatGPT plan's model: its prices are the API list prices of the same model, which the plan does not bill (catalog.Row).
type ModelRow struct {
	Ref        string   `json:"ref"`
	Provider   string   `json:"provider"`
	Ctx        int      `json:"ctx"`
	In         *float64 `json:"in"`
	Out        *float64 `json:"out"`
	Cached     *float64 `json:"cached"`
	Tools      bool     `json:"tools"`
	Reasoning  bool     `json:"reasoning"`
	Fav        bool     `json:"fav"`
	PriceKnown bool     `json:"priceKnown"`
	Plan       bool     `json:"plan,omitempty"`
}

// ModelsView is the catalogue with the favourites and the sources that could not be read.
type ModelsView struct {
	Models []ModelRow `json:"models"`
	Favs   []string   `json:"favs"`
	Errors []string   `json:"errors,omitempty"`
	// Suggested is the model a picker starts on when nothing chose one (its provider's suggested_model), "" when no listed model is.
	Suggested string `json:"suggested,omitempty"`
	// Roles are the session's service roles (compactor, judge, fallback, embedder, reranker, vision: models that serve the session
	// rather than an agent), RoleOrder their names in the order the page lists them, and RoleModels the model of each in the tab's
	// session (or the configuration's, with no tab), with "default" for the session's own model. The models child agents may run on
	// are the delegation policy's (AgentsView).
	Roles      []RoleInfo        `json:"roles"`
	RoleOrder  []string          `json:"roleOrder"`
	RoleModels map[string]string `json:"roleModels"`
	// Embedders are the embedding models of the providers that have a key, by reference: what the embedder role (the lesson
	// memory's search by meaning) can run on. The filter of Models does not narrow them.
	Embedders []string `json:"embedders"`
	// Rerankers are the reranking models of the providers that have a key, by reference: what the reranker role can run on. The
	// filter of Models does not narrow them.
	Rerankers []string `json:"rerankers"`
	// Vision are the chat models of the providers that have a key that take images (or whose catalogue does not say), by reference:
	// what the vision role, which describes pictures for text-only models, can run on. The filter of Models does not narrow them.
	Vision    []string `json:"vision"`
	Efforts   []string `json:"efforts"`
	FetchedAt int64    `json:"fetchedAt"`
	// Saved are the default models a new session reads, by role ("default" for models.default, then each service role of
	// RoleOrder), each with the file or variable it comes from. A model chosen for a running session is not among them.
	Saved map[string]SavedModel `json:"saved"`
	// SaveFile is the file a default chosen on the page is kept in: the user's own configuration, as the page shows paths.
	SaveFile string `json:"saveFile"`
	// MemorySemantic is memory.semantic as a new session reads it (roles, provider or off): whether the embedder and reranker
	// search memory, and whether the provider's catalogue fills a role left unset.
	MemorySemantic string `json:"memorySemantic"`
	// Images is how the models' pictures reach the agents as a new session reads them (cache.attached_images,
	// cache.describe_images), with where each comes from and whether the running session carries them already.
	Images ImagesView `json:"images"`
}

// SavedModel is the default model of a role as the configuration holds it, and where it comes from.
type SavedModel struct {
	// Key is the configuration key: models.default, or models.roles.ROLE.
	Key string `json:"key"`
	// Ref is the model, "" when no layer names one.
	Ref string `json:"ref,omitempty"`
	// From is the file (as the page shows paths) or "env:NAME" that set it, "" when nothing did; Layer is its kind (user, project,
	// local, env, overrides).
	From  string `json:"from,omitempty"`
	Layer string `json:"layer,omitempty"`
}

// DefaultRequest keeps Ref as the default model of Role in the user's configuration: "" (or "default") is models.default, a service
// role models.roles.ROLE.
type DefaultRequest struct {
	Ref  string `json:"ref"`
	Role string `json:"role,omitempty"`
}

// ImagesView is how the models' pictures reach the agents, as the configuration holds them: Attached is cache.attached_images (the
// most images one request carries, 0 the default of one, -1 none), Describe cache.describe_images (false retires a picture to a
// placeholder instead of a written description), each with the layer it comes from. Applied says the running session carries these
// values already ("" unknown); a change is kept for the sessions that start after it.
type ImagesView struct {
	Attached     int    `json:"attached"`
	Describe     bool   `json:"describe"`
	AttachedFrom string `json:"attachedFrom,omitempty"`
	DescribeFrom string `json:"describeFrom,omitempty"`
	Applied      string `json:"applied,omitempty"`
}

// ImagesRequest keeps the image-retention knobs in the user's configuration (cache.attached_images, cache.describe_images), so that
// the sessions that start after it read them. A field left nil is not changed.
type ImagesRequest struct {
	// Attached is cache.attached_images: -1 (none), 0 (the default, one) or a count up to 20.
	Attached *int `json:"attached,omitempty"`
	// Describe is cache.describe_images: false replaces a retired image by a placeholder, true (the default) by a description.
	Describe *bool `json:"describe,omitempty"`
}

// ImagesReply is the answer of POST /api/sessions/{id}/image-settings: the file written, the effective values the next start reads
// (where each comes from travels with GET /api/models' images, not here), Applied saying whether the running session carries them
// already, Note the warning that the file lost its comments, and Over naming a layer above the user's file that keeps a value the
// save could not take.
type ImagesReply struct {
	OK       bool   `json:"ok"`
	File     string `json:"file"`
	Attached int    `json:"attached"`
	Describe bool   `json:"describe"`
	Applied  string `json:"applied,omitempty"`
	Note     string `json:"note,omitempty"`
	Over     string `json:"over,omitempty"`
}

// DefaultReply is the answer of POST /api/models/default: the file written, the default the next start reads for the role, and Over,
// a sentence naming the layer that still outranks the file (a project's file, SLEIPNIR_MODEL), "" when the saved model is the one read.
type DefaultReply struct {
	OK    bool       `json:"ok"`
	Role  string     `json:"role"`
	File  string     `json:"file"`
	Saved SavedModel `json:"saved"`
	Over  string     `json:"over,omitempty"`
	// Note says that the change rewrote the configuration file without the comments it had.
	Note string `json:"note,omitempty"`
}

// RoleInfo is a service role: its name and what it is for.
type RoleInfo struct {
	Name string `json:"name"`
	Desc string `json:"desc"`
}

// FavRequest stars (On) or unstars a model.
type FavRequest struct {
	Ref string `json:"ref"`
	On  bool   `json:"on"`
}

// ProviderRow is a provider and whether a key is there; the key itself is never sent.
type ProviderRow struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Base        string `json:"base"`
	Key         string `json:"key"`
	Env         string `json:"env,omitempty"`
	State       string `json:"state"`
	Note        string `json:"note,omitempty"`
	Recommended bool   `json:"recommended,omitempty"`
	KeyWhere    string `json:"keyWhere,omitempty"`
	Dialect     string `json:"dialect,omitempty"`
	UsedBy      string `json:"usedBy,omitempty"`
	SignedIn    bool   `json:"signedIn,omitempty"`
	Who         string `json:"who,omitempty"`
}

// ProvidersView is the providers page.
type ProvidersView struct {
	Providers []ProviderRow `json:"providers"`
	Note      string        `json:"providerNote"`
}

// KeySaveRequest stores a provider key (write-only: it is never returned, logged or put in argv).
type KeySaveRequest struct {
	Provider string `json:"provider"`
	Key      string `json:"key"`
	Check    bool   `json:"check,omitempty"`
}

// SignInStart is the state of an asynchronous ChatGPT sign-in: the URL to open in this browser, and its id.
type SignInStart struct {
	ID  string `json:"id"`
	URL string `json:"url"`
}

// SignInState is the progress of a ChatGPT sign-in.
type SignInState struct {
	ID    string `json:"id"`
	State string `json:"state"`
	Who   string `json:"who,omitempty"`
	Error string `json:"error,omitempty"`
}

// MCPServer is a tool server as the MCP page shows it.
type MCPServer struct {
	Name      string   `json:"name"`
	Origin    string   `json:"origin"`
	From      string   `json:"from,omitempty"`
	Transport string   `json:"transport"`
	State     string   `json:"state"`
	Tools     []string `json:"tools"`
	Command   string   `json:"command,omitempty"`
	Args      []string `json:"args,omitempty"`
	Server    string   `json:"server,omitempty"`
	Describe  string   `json:"describe,omitempty"`
	Error     string   `json:"error,omitempty"`
	Note      string   `json:"note,omitempty"`
	EnvRefs   []string `json:"envRefs,omitempty"`
	Approved  bool     `json:"approved,omitempty"`
}

// MCPView is the MCP page.
type MCPView struct {
	Servers     []MCPServer `json:"servers"`
	SessionNote string      `json:"sessionNote"`
	FrozenTools []string    `json:"frozenTools,omitempty"`
}

// MCPResult is the outcome of approve, revoke, test or reconnect: one line for the card, and its tone.
type MCPResult struct {
	T   string `json:"t"`
	Cls string `json:"cls"`
}

// Skill is a skill the model can load.
type Skill struct {
	Name         string `json:"name"`
	Summary      string `json:"summary"`
	Source       string `json:"source"`
	Scope        string `json:"scope"`
	YouOnly      bool   `json:"youOnly"`
	Note         string `json:"note,omitempty"`
	ArgumentHint string `json:"argumentHint,omitempty"`
}

// CustomCommand is a markdown command of the user or the project.
type CustomCommand struct {
	Name         string `json:"name"`
	Description  string `json:"description"`
	ArgumentHint string `json:"argumentHint,omitempty"`
	Source       string `json:"source"`
	Scope        string `json:"scope"`
}

// Hook is a configured hook (the command line is shown; headers and environment values are not).
type Hook struct {
	Event   string `json:"event"`
	Matcher string `json:"matcher"`
	Command string `json:"command"`
	Timeout int    `json:"timeout"`
	Origin  string `json:"origin"`
	Purpose string `json:"purpose"`
}

// SkillsView is the Skills, commands and hooks page.
type SkillsView struct {
	Skills       []Skill         `json:"skills"`
	SkillsBudget *SkillsBudget   `json:"skillsBudget,omitempty"`
	Commands     []CustomCommand `json:"commands"`
	Hooks        *HooksView      `json:"hooks,omitempty"`
}

// SkillsBudget is what the skills listing costs in the shared layer.
type SkillsBudget struct {
	Tokens int    `json:"tokens"`
	Used   int    `json:"used"`
	Note   string `json:"note"`
}

// HooksView lists hooks and the events a hook can attach to.
type HooksView struct {
	Events     []string `json:"events"`
	Configured []Hook   `json:"configured"`
}

// ConfigLayer is one configuration layer.
type ConfigLayer struct {
	Kind    string `json:"kind"`
	Source  string `json:"source"`
	State   string `json:"state"`
	Trusted any    `json:"trusted,omitempty"`
}

// ConfigValue is an effective configuration key, its (redacted) value and the layer that supplied it.
type ConfigValue struct {
	Key   string            `json:"key"`
	Value any               `json:"value"`
	Layer string            `json:"layer"`
	File  string            `json:"file"`
	Note  string            `json:"note,omitempty"`
	Below map[string]string `json:"below,omitempty"`
}

// ConfigView is the Config layers page.
type ConfigView struct {
	Layers     []ConfigLayer `json:"layers"`
	Precedence string        `json:"precedence"`
	Effective  []ConfigValue `json:"effective"`
	Warnings   []string      `json:"warnings,omitempty"`
}

// PermMode is a permission mode with its one-line description.
type PermMode struct {
	ID     string `json:"id"`
	Danger bool   `json:"danger"`
	Cycle  bool   `json:"cycle"`
	Text   string `json:"text"`
}

// PermissionsView is the Permissions page: modes, the order rules are judged in, the tests preset and the rules in force grouped by
// effect, each with its origin. Children is how child agents' permissions relate to the session's.
type PermissionsView struct {
	Mode        string            `json:"mode"`
	Modes       []PermMode        `json:"modes"`
	Order       []string          `json:"order"`
	Children    string            `json:"children"`
	TestsPreset TestsPreset       `json:"testsPreset"`
	Rules       map[string][]Rule `json:"rules"`
	Session     []Rule            `json:"session"`
	// Git is the git mode the session runs with (local, fork, github); GitSaved the one a new session reads (the configuration's
	// permissions.git, else local) and GitFile the file or layer that sets it ("" when nothing does).
	Git      string `json:"git"`
	GitSaved string `json:"gitSaved"`
	GitFile  string `json:"gitFile,omitempty"`
	// ModeSaved is the permission mode a new session starts in (the configuration's permissions.mode, else default) and ModeFile
	// the file or layer that sets it ("" when nothing does).
	ModeSaved string `json:"modeSaved"`
	ModeFile  string `json:"modeFile,omitempty"`
}

// GitSave is the body of POST /api/permissions/git: the git mode to keep as permissions.git in the user's configuration.
type GitSave struct {
	Mode string `json:"mode"`
}

// ModeSave is the body of POST /api/permissions/mode: the permission mode a new session starts in, kept as permissions.mode in the
// user's configuration: default, accept-edits, plan, or, confirmed (mode.default:<mode>), bypass or yolo.
type ModeSave struct {
	Mode string `json:"mode"`
}

// GitSaved is the answer of POST /api/permissions/git and of POST /api/permissions/mode: the file written, the mode a new session
// now reads and, when a layer above the user's file still sets another, a sentence that says so.
type GitSaved struct {
	OK    bool   `json:"ok"`
	File  string `json:"file"`
	Saved string `json:"saved"`
	Over  string `json:"over,omitempty"`
	Note  string `json:"note,omitempty"`
}

// TestsPreset is the tests preset.
type TestsPreset struct {
	Name    string   `json:"name"`
	Summary string   `json:"summary"`
	Rules   []string `json:"rules"`
}

// TrustProject is the trust state of the active tab's directory.
type TrustProject struct {
	Dir      string `json:"dir"`
	State    string `json:"state"`
	SavedDay string `json:"savedDay,omitempty"`
	Digest   string `json:"digest"`
	Unlocks  string `json:"unlocks"`
	Partial  bool   `json:"partial,omitempty"`
}

// TrustLedgerRow is a directory the person decided about.
type TrustLedgerRow struct {
	Dir   string `json:"dir"`
	Saved string `json:"saved"`
	Files int    `json:"files"`
	Now   string `json:"now"`
	State string `json:"state"`
}

// TrustView is the Trust page.
type TrustView struct {
	Project  TrustProject     `json:"project"`
	Files    []TrustFile      `json:"files"`
	Covers   string           `json:"covers"`
	Ledger   []TrustLedgerRow `json:"ledger"`
	Question struct {
		Options []string `json:"options"`
	} `json:"question"`
}

// TrustRequest trusts (On: the route needs the X-Confirm id of the trust challenge) or forgets a directory.
type TrustRequest struct {
	Dir string `json:"dir"`
	On  bool   `json:"on"`
}

// ScheduleJob is a scheduled goal.
type ScheduleJob struct {
	ID        string  `json:"id"`
	Cron      string  `json:"cron"`
	Goal      string  `json:"goal"`
	Dir       string  `json:"dir"`
	Model     string  `json:"model"`
	Mode      string  `json:"mode"`
	BudgetUSD float64 `json:"budgetUsd"`
	Created   string  `json:"created"`
	LastRun   string  `json:"lastRun"`
	LastExit  string  `json:"lastExit"`
	Log       string  `json:"log,omitempty"`
	Next      string  `json:"next"`
	Paused    bool    `json:"paused,omitempty"`
	Check     string  `json:"check,omitempty"` // the change check run before each due run (sched.Job.Check)
	// Git is the git mode of the runs ("" is the configuration's); Sandbox the container their commands run in ("" none), with
	// the network when SandboxNetwork is set.
	Git            string `json:"git,omitempty"`
	Sandbox        string `json:"sandbox,omitempty"`
	SandboxNetwork bool   `json:"sandboxNetwork,omitempty"`
}

// DaemonState is the schedule daemon: running here, running elsewhere (another process holds the lock), or stopped.
type DaemonState struct {
	Running bool   `json:"running"`
	Once    bool   `json:"once,omitempty"` // a single pass (--once), not the loop
	Owner   string `json:"owner"`
	PID     int    `json:"pid,omitempty"`
	Every   string `json:"every"` // how often it looks for due jobs; empty when another process runs it, whose interval is not known
	Timeout string `json:"timeout"`
	Line    string `json:"line"`
}

// JobLog is a job's log file (text capped).
type JobLog struct {
	Job  string `json:"job"`
	File string `json:"file"`
	Exit string `json:"exit"`
	Text string `json:"text"`
}

// ScheduleView is the Schedule page.
type ScheduleView struct {
	Jobs   []ScheduleJob `json:"jobs"`
	Daemon DaemonState   `json:"daemon"`
	Logs   []JobLog      `json:"logs"`
}

// JobRequest adds or edits a job (bypass and yolo are refused). Git, Sandbox and SandboxNetwork left out are none for a new job
// (the configuration's git mode, no sandbox) and the job's own for an edit.
type JobRequest struct {
	Cron           string  `json:"cron"`
	Goal           string  `json:"goal"`
	Dir            string  `json:"dir"`
	Model          string  `json:"model,omitempty"`
	Mode           string  `json:"mode,omitempty"`
	BudgetUSD      float64 `json:"budgetUsd"`
	Check          string  `json:"check,omitempty"`
	Git            *string `json:"git,omitempty"`
	Sandbox        *string `json:"sandbox,omitempty"`
	SandboxNetwork *bool   `json:"sandboxNetwork,omitempty"`
}

// CronCheck is the validation of a cron expression and its next run.
type CronCheck struct {
	OK   bool   `json:"ok"`
	Next string `json:"next,omitempty"`
	Err  string `json:"error,omitempty"`
}

// DoctorEndpoint is an endpoint the Doctor page can probe.
type DoctorEndpoint struct {
	Ref   string `json:"ref"`
	Where string `json:"where"`
}

// UpdateStatus is the result of an update check.
type UpdateStatus struct {
	Current   string `json:"current"`
	Latest    string `json:"latest,omitempty"`
	Available bool   `json:"available"`
	Notes     string `json:"notes,omitempty"`
}

// MemoryView is what the Memory page shows: the agent's notes, the instruction files a session of the tab's project reads, and
// the lesson memory. Text is the files' own, sent as JSON for the page to escape.
type MemoryView struct {
	Notes MemoryNotes `json:"notes"`
	// Project are the notes the agents saved for this project (scope project), kept under the state directory outside the
	// repository and read whether or not the project is trusted; absent with no project.
	Project *MemoryNotes `json:"project,omitempty"`
	// Legacy are the project's notes an earlier version kept in the repository (.sleipnir/MEMORY.local.md), read only while the
	// project is trusted; absent when there is no such file.
	Legacy *MemoryNotes `json:"legacy,omitempty"`
	// Session are the notes of the tab's session (scope session), kept in its directory and shown again when it is resumed; absent
	// with no session.
	Session *MemoryNotes `json:"session,omitempty"`
	// Semantic says how memory searches rank what they find.
	Semantic MemorySemantic `json:"semantic"`
	// Lore is what the agents of each role learned in this project under an earlier version; absent with no project.
	Lore    *MemoryLore   `json:"lore,omitempty"`
	Files   []MemoryFile  `json:"files"`
	Lessons MemoryLessons `json:"lessons"`
	// Root is the project root (~/... under the home directory); "" when there is no tab, and so only the user's files.
	Root string `json:"root,omitempty"`
	// Trusted says whether the project's own files are read by its sessions (a project that is not trusted has them listed, unread).
	Trusted bool `json:"trusted"`
	// Notice, in the answer of a write of notes, says the notes were saved without the lock that keeps another Sleipnir process
	// from saving the same file at that moment (it held the lock too long); "" otherwise.
	Notice string `json:"notice,omitempty"`
}

// MemoryNotes are the notes the agents saved with the memory tool (~/.sleipnir/MEMORY.md), shown at the start of every session.
type MemoryNotes struct {
	// Scope is user, project, legacy (the project's file in the repository) or session: what PUT .../memory/notes names; Label
	// says in words where the notes are shown.
	Scope   string   `json:"scope"`
	Label   string   `json:"label"`
	Path    string   `json:"path"`
	Notes   []string `json:"notes"`
	Version string   `json:"version"` // of the file as read; a write names it and is refused when the file changed since
	On      bool     `json:"on"`      // the memory plugin is on, so sessions read and write the notes
	Max     int      `json:"max"`     // notes the file holds
	MaxLen  int      `json:"maxLen"`  // characters of one note
}

// MemorySemantic is how memory searches (the memory tool's search, the lessons a goal starts with) rank: the mode of
// memory.semantic and the models a search by meaning uses.
type MemorySemantic struct {
	// Mode is memory.semantic as a new session reads it: roles, provider or off; Modes lists the three.
	Mode  string   `json:"mode"`
	Modes []string `json:"modes"`
	// Embedder and Reranker are the models the tab's session searches with ("" for none: by keyword, or with no second stage);
	// with no session, the roles the configuration names.
	Embedder string `json:"embedder,omitempty"`
	Reranker string `json:"reranker,omitempty"`
	// File is where the page saves the mode (the user's configuration).
	File string `json:"file"`
}

// MemorySemanticSave is the body of POST /api/memory/semantic: the mode to keep as memory.semantic in the user's configuration.
type MemorySemanticSave struct {
	Mode string `json:"mode"`
}

// MemorySemanticSaved is the answer of POST /api/memory/semantic: the file written, the mode a new session now reads and, when a
// layer above the user's file still sets another, a sentence that says so.
type MemorySemanticSaved struct {
	OK    bool   `json:"ok"`
	File  string `json:"file"`
	Saved string `json:"saved"`
	Over  string `json:"over,omitempty"`
}

// MemoryFile is one place an instruction file is read from, whether a file is there or not.
type MemoryFile struct {
	Path      string `json:"path"`  // as the prompt shows it: relative to the project root, or ~/.sleipnir/...
	Scope     string `json:"scope"` // user, project, dir, local or import
	Exists    bool   `json:"exists"`
	Loaded    bool   `json:"loaded"`              // a session started now has its text in its shared prompt
	Text      string `json:"text"`                // the file as it is on disk (an import: as the prompt has it)
	Version   string `json:"version"`             // "" for a file that is not there yet
	Editable  bool   `json:"editable"`            // the page may write it (PUT .../memory/file)
	Why       string `json:"why,omitempty"`       // why it is not loaded or not editable
	Truncated bool   `json:"truncated,omitempty"` // the prompt has only the start of it
}

// MemoryLessons are the lessons distilled from earlier goals (~/.sleipnir/lessons.json).
type MemoryLessons struct {
	Path    string         `json:"path"`
	On      bool           `json:"on"` // the lessons plugin is on
	Lessons []MemoryLesson `json:"lessons"`
	Error   string         `json:"error,omitempty"`
}

// MemoryLesson is one lesson, with the record of the goals it was shown to.
type MemoryLesson struct {
	ID      string  `json:"id"`
	Kind    string  `json:"kind"` // strategy or pitfall
	Text    string  `json:"text"`
	Task    string  `json:"task,omitempty"`
	Uses    int     `json:"uses"`
	Wins    int     `json:"wins"`
	Losses  int     `json:"losses"`
	Utility float64 `json:"utility"`
	Created string  `json:"created,omitempty"` // RFC 3339
	Last    string  `json:"last,omitempty"`
	// Replaced is the text of the earlier lesson this one retired because the outcome it came from showed that lesson wrong.
	Replaced string `json:"replaced,omitempty"`
}

// MemoryNotesWrite replaces the agent's notes: the whole list, and the version it was edited from. Scope is "" or "user" for the
// user's notes, "project" for the project's (under the state directory), "legacy" for the project's file in the repository an
// earlier version kept, "session" for the tab's session's.
type MemoryNotesWrite struct {
	Notes   []string `json:"notes"`
	Version string   `json:"version"`
	Scope   string   `json:"scope,omitempty"`
}

// MemoryLore is the project's memory by role (internal/lore): one file per role under the state directory, saved by an earlier
// version from the role notes of agents whose task was accepted. Sessions no longer read or save it; the page shows it read-only.
type MemoryLore struct {
	Dir   string           `json:"dir"`
	On    bool             `json:"on"` // the memory plugin is on
	Roles []MemoryLoreRole `json:"roles"`
	Error string           `json:"error,omitempty"`
}

// MemoryLoreRole is the lore of one role: its file and its items in file order.
type MemoryLoreRole struct {
	Role  string           `json:"role"`
	Path  string           `json:"path"`
	Items []MemoryLoreItem `json:"items"`
	Error string           `json:"error,omitempty"`
}

// MemoryLoreItem is one thing a role learned: its stage (insight, or canon when a person marked it so) and how many times it was saved.
type MemoryLoreItem struct {
	Stage     string `json:"stage"`
	Confirmed int    `json:"confirmed"`
	Text      string `json:"text"`
}

// MemoryFileWrite replaces or creates one instruction file: its path as MemoryFile shows it, the new text, and the version it was
// edited from ("" for a file that is not there yet).
type MemoryFileWrite struct {
	Path    string `json:"path"`
	Text    string `json:"text"`
	Version string `json:"version"`
}

// AgentPolicy is a delegation policy: which models agents may start child agents on, for which kinds of work, and the caps of the
// agent tree (the configuration's agents section; internal/tree Policy). A zero cap means the built-in default (AgentsView.Defaults).
// Models are in order of preference for each kind of work; empty means every child runs on the session's own model, for every kind.
// MaxConcurrent bounds the child agents running at once in a session, MaxTotal the children created over a session, MaxDepth how deep
// delegation goes (the main agent is depth 0; an agent at MaxDepth starts no child) and MaxChildren the open children of one agent.
// Off turns delegation off: the agent tool refuses to start children. Review is the review an agent's changed code needs before the
// agent answers: "cross-family" (a child on a model of another family; empty is this default), "any" or "off".
type AgentPolicy struct {
	Models        []AgentModel `json:"models"`
	MaxConcurrent int          `json:"maxConcurrent,omitempty"`
	MaxTotal      int          `json:"maxTotal,omitempty"`
	MaxDepth      int          `json:"maxDepth,omitempty"`
	MaxChildren   int          `json:"maxChildren,omitempty"`
	Off           bool         `json:"off,omitempty"`
	Review        string       `json:"review,omitempty"`
}

// AgentModel allows one model, or an external agent, some kinds of work. Model is a model reference (provider/model) or "acp:" and the
// name of an external agent that speaks the Agent Client Protocol, which Command and Args start (only for an "acp:" model). Work lists
// plan, code, test, review, research, docs or any; empty is any. MaxConcurrent bounds the agents on this model running at once (0:
// only the tree's cap). Family is who made the model, which a cross-family review compares; empty infers it from Model.
type AgentModel struct {
	Model         string   `json:"model"`
	Work          []string `json:"work,omitempty"`
	MaxConcurrent int      `json:"maxConcurrent,omitempty"`
	Family        string   `json:"family,omitempty"`
	Command       string   `json:"command,omitempty"`
	Args          []string `json:"args,omitempty"`
}

// AgentsView is the Agents settings page (GET /api/agents): the delegation policy every new session starts with (Saved: the user's
// configuration and the environment; a project's own file may change it for that project's sessions, which Project says), the policy the tab's running session has (Session; absent with no session), the built-in caps a zero
// cap stands for (Defaults), the kinds of work a rule may name (Kinds), the file a policy saved on the page is written to (File, the
// user's own configuration) and, per configuration key (agents.models, agents.max_concurrent, ...), the file or variable the saved
// value comes from (Sources). Ignored lists the agents settings a project file makes that the session does not use because the project
// is not trusted (agents.models, agents.max_concurrent and agents.max_total need trust; a command for an external agent comes only from
// the user's own file).
type AgentsView struct {
	Saved    AgentPolicy       `json:"saved"`
	Session  *AgentPolicy      `json:"session,omitempty"`
	Defaults AgentPolicy       `json:"defaults"`
	Kinds    []string          `json:"kinds"`
	File     string            `json:"file"`
	Sources  map[string]string `json:"sources"`
	Ignored  []string          `json:"ignored,omitempty"`
	// Project names the keys of the policy that the open session's project sets for the sessions of that project, with the file.
	Project map[string]string `json:"project,omitempty"`
	// Note says that saving rewrites the configuration file without the comments it has.
	Note string `json:"note,omitempty"`
}

// AgentRegistry is the public ACP registry as this machine sees it (GET /api/agents/registry).
type AgentRegistry struct {
	Agents []RegistryAgent `json:"agents"`
}

// RegistryAgent is an agent of the ACP registry: a child agent may run on it as the model acp:ID. How says how it would start here:
// "installed" (its program is on PATH), "npx" or "uvx" (which fetches the pinned package on first use), each with the Command, or "no",
// with Why.
type RegistryAgent struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Version     string `json:"version,omitempty"`
	Website     string `json:"website,omitempty"`
	How         string `json:"how"`
	Command     string `json:"command,omitempty"`
	Why         string `json:"why,omitempty"`
}

// AgentsSave is the body of POST /api/agents: the policy to keep in the user's configuration (it replaces the agents section of that
// file). A policy that adds or changes the command of an external agent needs a confirmation of the scope the refusal names.
type AgentsSave struct {
	Policy AgentPolicy `json:"policy"`
}

// AgentsSaved is the answer of POST /api/agents: the file written and the policy a new session now reads (which a project file may
// still change: Over names it).
type AgentsSaved struct {
	OK    bool        `json:"ok"`
	File  string      `json:"file"`
	Saved AgentPolicy `json:"saved"`
	Over  string      `json:"over,omitempty"`
	Note  string      `json:"note,omitempty"`
}

// MachineFacts are what the agents are told about the machine (machine.Facts).
type MachineFacts struct {
	OS       string   `json:"os"`
	Arch     string   `json:"arch"`
	OSName   string   `json:"osName,omitempty"`
	CPU      string   `json:"cpu,omitempty"`
	Threads  int      `json:"threads"`
	Memory   int64    `json:"memory"`   // bytes; 0 when unknown
	GPUs     []string `json:"gpus"`     // each with its memory when known
	DiskFree int64    `json:"diskFree"` // bytes free on the disk of the project; -1 when unknown
}

// MachineResources are the resources settings a new session reads (config.Resources): 0 and "" are the automatic values.
type MachineResources struct {
	CPUs            int    `json:"cpus"`
	HeavySlots      int    `json:"heavySlots"`
	MemoryReserveMB int    `json:"memoryReserveMB"`
	MemoryLimit     string `json:"memoryLimit"`
	Priority        string `json:"priority"`
	Unlimited       bool   `json:"unlimited"`
}

// MachineShare is the share of the machine those settings give the agents' commands; all 0 with Unlimited.
type MachineShare struct {
	CPUs       int   `json:"cpus"`       // cores the commands use together
	Slots      int   `json:"slots"`      // builds and test runs at once
	Jobs       int   `json:"jobs"`       // workers each ($SLEIPNIR_JOBS)
	Reserve    int64 `json:"reserve"`    // bytes kept free for the rest of the machine
	Ceiling    int64 `json:"ceiling"`    // bytes every command together may hold, where the system holds a ceiling; 0 for none
	PerCommand int64 `json:"perCommand"` // bytes one command may hold under it
}

// MachineView is the answer of GET /api/machine: the machine, the resources settings with the file of each one a layer above the
// defaults set, the share they give, and the text every agent of a new session is told.
type MachineView struct {
	Facts     MachineFacts      `json:"facts"`
	Resources MachineResources  `json:"resources"`
	Sources   map[string]string `json:"sources"` // resources.* key -> the file or env:NAME that set it
	Share     MachineShare      `json:"share"`
	Context   string            `json:"context"`
	File      string            `json:"file"` // the user's configuration file, which POST writes
}

// MachineSave is the body of POST /api/machine: the resources settings to keep in the user's configuration; a field left out is not
// changed, and 0 (a number) removes the key, which gives the automatic value back.
type MachineSave struct {
	CPUs            *int    `json:"cpus,omitempty"`
	HeavySlots      *int    `json:"heavySlots,omitempty"`
	MemoryReserveMB *int    `json:"memoryReserveMB,omitempty"`
	MemoryLimit     *string `json:"memoryLimit,omitempty"`
	Priority        *string `json:"priority,omitempty"`
	Unlimited       *bool   `json:"unlimited,omitempty"`
}

// MachineSaved is the answer of POST /api/machine: the view as a new session now reads it and, when a layer above the user's file
// still sets one of the keys written, a sentence that names them.
type MachineSaved struct {
	OK   bool        `json:"ok"`
	View MachineView `json:"view"`
	Over string      `json:"over,omitempty"`
}

// AgentFrontier is frontier help (config agents.frontier): whether the agents may ask an external frontier agent a question, which
// agents (ACP registry ids; empty: the installed ones of Claude Code and Codex), what it sees (question or read), how many questions
// a session may ask (0: 5) and when to ask (a preset id or the person's words; empty: the first preset).
type AgentFrontier struct {
	Enabled  bool     `json:"enabled"`
	Agents   []string `json:"agents,omitempty"`
	Access   string   `json:"access,omitempty"`
	MaxCalls int      `json:"maxCalls,omitempty"`
	Guidance string   `json:"guidance,omitempty"`
}

// FrontierPreset is a ready-made answer to when the agents should ask.
type FrontierPreset struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Text string `json:"text"`
}

// FrontierAgent is an agent frontier help can ask: its registry id, its name, the program that must be installed and whether it is.
type FrontierAgent struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Program   string `json:"program"`
	Installed bool   `json:"installed"`
}

// FrontierView is the answer of GET /api/frontier: what the user's configuration saves, the presets, the agents and the file.
type FrontierView struct {
	Saved   AgentFrontier    `json:"saved"`
	Presets []FrontierPreset `json:"presets"`
	Agents  []FrontierAgent  `json:"agents"`
	File    string           `json:"file"`
}

// FrontierSaved is the answer of POST /api/frontier (body: AgentFrontier): the view as a new session now reads it.
type FrontierSaved struct {
	OK   bool         `json:"ok"`
	View FrontierView `json:"view"`
}

// CommandReview is the command reviewer (config permissions.review): its level (off, risky or all), its model (provider/model; ""
// the judge role's, else the session's), whether it reasons (slower) and its threshold (0: 0.5).
type CommandReview struct {
	Level     string  `json:"level"`
	Model     string  `json:"model,omitempty"`
	Reasoning bool    `json:"reasoning,omitempty"`
	Threshold float64 `json:"threshold,omitempty"`
}

// ReviewView is the answer of GET /api/review: what the user's configuration saves and the file.
type ReviewView struct {
	Saved CommandReview `json:"saved"`
	File  string        `json:"file"`
}

// ReviewSaved is the answer of POST /api/review (body: CommandReview): the view as a new session now reads it.
type ReviewSaved struct {
	OK   bool       `json:"ok"`
	View ReviewView `json:"view"`
}
