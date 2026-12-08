// Package config loads Sleipnir's layered configuration.
//
// Sources, lowest to highest precedence:
//
//  1. built-in defaults (Defaults)
//  2. user file            <home>/.sleipnir/config.json
//  3. project file         <root>/.sleipnir/config.json
//  4. project-local file   <root>/.sleipnir/config.local.json   (git-ignored)
//  5. environment          SLEIPNIR_* variables (see EnvVars)
//  6. explicit overrides   LoadOpts.Overrides (command-line flags)
//
// Files are JSONC: JSON with // and /* */ comments and trailing commas.
// Layers merge by presence, not by value: maps merge key by key (recursively
// for sections and provider entries), lists replace, and a scalar is overridden
// only if the higher layer actually contains the key, so an explicit false or 0
// wins over a true or 5 below it. A JSON null removes whatever lower layers set
// for that key. The values of "hooks" and "mcp" entries, and unknown top-level
// keys, are opaque to this package and replace as a whole.
//
// Errors are strict and located: syntax errors, wrong types and invalid values
// name the file, line, column and field path. Unknown keys are not errors: they
// are kept in Config.Extra and reported as warnings.
//
// # Environment
//
// Each SLEIPNIR_* variable that names a setting is one entry in the environment
// layer (see EnvVars for the machine-readable list):
//
//	SLEIPNIR_MODEL              models.default
//	SLEIPNIR_MODEL_<ROLE>       models.roles.<role>        (role lower-cased)
//	SLEIPNIR_PERMISSION_MODE    permissions.mode
//	SLEIPNIR_<SECTION>_<FIELD>  any scalar or list field of a section, named by
//	                            its JSON path in upper case, for example
//	                            SLEIPNIR_CACHE_SHARED_TTL, SLEIPNIR_AGENTS_MAX_DEPTH,
//	                            SLEIPNIR_TOOLS_WEB_ALLOW_HOSTS
//
// Booleans accept 1/true/yes/on and 0/false/no/off, lists are comma-separated,
// and an empty value counts as unset. Other SLEIPNIR_* variables are ignored.
// Providers, hooks and MCP servers can only be configured in files.
//
// # Project files are untrusted input
//
// A project's .sleipnir/config.json arrives with the repository, which may be
// someone else's. Load lists every security-sensitive setting a project-level
// file makes (Report.ProjectRisks: provider URLs and headers, permission
// modes and allow rules, hooks, MCP servers, ...; see SensitivePaths) so the
// caller can ask the user before trusting them, and LoadOpts.UntrustedProject
// drops them instead of applying them.
//
// # Secrets
//
// Secrets do not belong in configuration. A provider names the environment
// variable holding its key (Provider.APIKeyEnv) and the key is only read when
// Provider.APIKey is called; Load warns about anything in a file that looks like
// a key.
package config

import (
	"bytes"
	"encoding/json"
	"reflect"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/anemos-labs/sleipnir/internal/harden"
	"github.com/anemos-labs/sleipnir/internal/perm"
)

// Provider dialects.
const (
	DialectOpenAIChat      = "openai-chat"
	DialectAnthropic       = "anthropic"
	DialectOpenAIResponses = "openai-responses"
)

// AuthChatGPTPlan is Provider.Auth for a ChatGPT plan: "Sign in with ChatGPT" instead of an API key.
const AuthChatGPTPlan = "chatgpt-plan"

// Config is the whole configuration. The zero value is usable: every field's
// zero value means "use the built-in default" (Defaults spells the defaults out
// where the config itself owns the decision).
type Config struct {
	// Providers are the model endpoints, by name. A model reference is
	// "<provider>/<model>".
	Providers   map[string]Provider `json:"providers,omitempty"`
	Models      Models              `json:"models"`
	Permissions Permissions         `json:"permissions"`
	Cache       Cache               `json:"cache"`
	// Agents says which models the agents of a session may delegate work to and caps how far delegation goes
	// (internal/tree).
	Agents Agents `json:"agents"`
	Tools  Tools  `json:"tools"`
	// Resources is the share of the machine the agents' commands may use (internal/machine).
	Resources Resources `json:"resources"`
	// Storage is the housekeeping of the harness's data directory (docs/STORAGE.md).
	Storage Storage `json:"storage"`
	// Memory says how the agents' memory is searched (internal/tools/memtool, internal/lessons).
	Memory Memory `json:"memory"`
	// Plugins switches the harness's plugins on and off (internal/plugin,
	// docs/PLUGINS.md).
	Plugins Plugins `json:"plugins"`

	// Hooks and MCP are placeholders the integrator will give real types; their
	// entries are kept as raw JSON.
	Hooks map[string]json.RawMessage `json:"hooks,omitempty"`
	MCP   map[string]json.RawMessage `json:"mcp,omitempty"`

	// Extra holds top-level keys this version does not know, verbatim.
	Extra map[string]json.RawMessage `json:"-"`
}

// Provider is one model endpoint.
type Provider struct {
	// Dialect is the wire protocol: "openai-chat" (also the default when empty),
	// "anthropic" or "openai-responses".
	Dialect string `json:"dialect,omitempty"`
	BaseURL string `json:"base_url,omitempty"`
	// APIKeyEnv names the environment variable holding the API key. The key
	// itself is never stored in configuration.
	APIKeyEnv string `json:"api_key_env,omitempty"`
	// Auth says how requests are authorised when it is not an API key: "chatgpt-plan" is a ChatGPT plan, signed in with
	// `sleipnir login chatgpt` (the openai-responses dialect). Empty: the API key.
	Auth    string            `json:"auth,omitempty"`
	Headers map[string]string `json:"headers,omitempty"`
	// Options are provider-specific request options, passed through untouched.
	Options map[string]any `json:"options,omitempty"`

	// AllowHosts lists hosts, besides the provider's own, that may receive its API
	// key when the base URL is changed by the environment (<NAME>_BASE_URL) or by a
	// project file: "gateway.example.com" (any port) or "gateway.example.com:8443".
	// Without an entry such an override is refused, because a key issued for one
	// provider must not follow a URL that a repository (a .envrc, a project
	// config) chose. Loopback hosts never need one.
	//
	// Only the user's own configuration file can set it: a project file that
	// carries it has it ignored, trusted or not.
	AllowHosts []string `json:"allow_hosts,omitempty"`
	// AllowInsecureHTTP lets the API key travel over plain http to a host that is
	// not this machine (a trusted proxy on a LAN). By default a key is only sent
	// over https, or over http to a loopback address. User configuration only, like
	// AllowHosts.
	AllowInsecureHTTP bool `json:"allow_insecure_http,omitempty"`
	// SuggestedModel is the model a picker offers first when nothing chose one yet (no models.default): a model id of this provider,
	// or the start of one ("vendor/family" matches "vendor/family-v2"), so that a new version of the model is still found. A model
	// the provider does not list is not offered.
	SuggestedModel string `json:"suggested_model,omitempty"`

	// BaseURLFromProject records that a project-level file (trusted, or Load would
	// have dropped it) supplied BaseURL. Load fills it in; it is not part of the file
	// format. Callers that send the provider's key to BaseURL use it to refuse a
	// repository-chosen host that the user has not allowed (AllowHosts).
	BaseURLFromProject bool `json:"-"`
	// AuthFromProject records, likewise, that a project-level file chose Auth: a ChatGPT sign-in is never sent on a
	// repository's choice.
	AuthFromProject bool `json:"-"`
}

// APIKey reads the provider's API key, at call time: from the environment or, when
// harden.MoveKeys took it out of there, from the harness's own memory. It returns ""
// when APIKeyEnv is empty or the variable is unset.
func (p Provider) APIKey() string {
	if p.APIKeyEnv == "" {
		return ""
	}
	return strings.TrimSpace(harden.Secret(p.APIKeyEnv))
}

// EffectiveDialect is Dialect, defaulting to "openai-chat".
func (p Provider) EffectiveDialect() string {
	if p.Dialect == "" {
		return DialectOpenAIChat
	}
	return p.Dialect
}

// Models says which model each role uses.
type Models struct {
	// Default is the "provider/model" used when a role has no entry.
	Default string `json:"default,omitempty"`
	// Roles maps a role name to "provider/model".
	Roles map[string]string `json:"roles,omitempty"`
	// Favorites are "provider/model" references the model listing (`sleipnir models`) puts first.
	Favorites []string `json:"favorites,omitempty"`
}

// Permissions configures the permission engine.
type Permissions struct {
	// Mode is "default", "accept-edits", "plan", "bypass" or "yolo" (see perm.Mode).
	Mode string `json:"mode,omitempty"`
	// Git is what sessions may publish to a code host: "local" (the default: no push, no gh command that changes the host),
	// "fork" (pushes, but no pull request, issue or repository changes) or "github" (as the mode and rules allow). It holds for
	// every agent in every mode (perm.GitLocal).
	Git   string   `json:"git,omitempty"`
	Allow []string `json:"allow,omitempty"`
	Ask   []string `json:"ask,omitempty"`
	Deny  []string `json:"deny,omitempty"`
	// Roles overrides the above per permission role (an agent definition's role, or "readonly" for read-only child agents).
	Roles map[string]RolePermissions `json:"roles,omitempty"`
	// Review is the command reviewer: a small model that reads a shell command the rules let through, with the task and the agent's
	// last turns, and puts it to the person when it is likely to destroy or expose more than intended. Off by default; only the
	// user's own file sets it, as it sends commands to a model.
	Review CommandReview `json:"review,omitzero"`
}

// CommandReview is the command reviewer's settings.
type CommandReview struct {
	// Level is "off" (the default), "risky" (the commands that can destroy, overwrite, reset, publish or deploy) or "all".
	Level string `json:"level,omitempty"`
	// Model is the reviewer's model, provider/model (empty: the judge role's, else the session's).
	Model string `json:"model,omitempty"`
	// Reasoning lets the reviewer reason before it answers: seconds slower per command, sometimes more accurate (default off).
	Reasoning bool `json:"reasoning,omitempty"`
	// Threshold is the probability of danger from which a command is put to the person, above 0 and at most 1 (0: 0.5).
	Threshold float64 `json:"threshold,omitempty"`
}

// RolePermissions is the per-role permission override.
type RolePermissions struct {
	Mode  string   `json:"mode,omitempty"`
	Allow []string `json:"allow,omitempty"`
	Ask   []string `json:"ask,omitempty"`
	Deny  []string `json:"deny,omitempty"`
}

// Cache tunes the prompt-cache engine. Token values of 0 mean "use the
// engine's default"; the comments name the kv setting each maps to.
type Cache struct {
	// InstructionMaxTokens caps instruction files in the shared layer. Zero uses
	// up to 16384 tokens, limited to a quarter of the initial model's context.
	InstructionMaxTokens int `json:"instruction_max_tokens"`
	// SharedTTL is the lifetime requested for cache entries on the shared and
	// role layers: "5m" or "1h".
	SharedTTL string `json:"shared_ttl,omitempty"`
	// MinLayerForBreakpoint skips a cache breakpoint after a layer smaller than
	// this many tokens (kv.Policy.MinLayerForBreakpoint; 0 places them always).
	MinLayerForBreakpoint int `json:"min_layer_for_breakpoint"`
	// CompactAtPercent is the share of each model's context window, in percent
	// (10 to 90), that an agent's conversation may fill before compaction is
	// considered; it is forced halfway from there to 95% (kv.Planner.CompactAt).
	// Zero uses 25. A model whose window is not known uses the token limits below.
	CompactAtPercent int `json:"compact_at_percent"`
	// CompactThresholdTokens is the thread size at which compaction is forced
	// whatever it costs (kv.Planner.HardThreadTokens): for a model whose window is
	// not known, and for every model when it or ThreadSoftLimitTokens is set and
	// CompactAtPercent is not.
	CompactThresholdTokens int `json:"compact_threshold_tokens"`
	// ThreadSoftLimitTokens is the thread size at which compaction is considered
	// (kv.Planner.SoftThreadTokens), where CompactThresholdTokens applies.
	ThreadSoftLimitTokens int `json:"thread_soft_limit_tokens"`
	// CompactionMode selects background (the default) or blocking model compaction.
	// Blocking waits before the agent's next request; other agents remain concurrent.
	CompactionMode string `json:"compaction_mode,omitempty"`
	// AttachedImages is the most images one request carries (agent.ImagePolicy.Attached): 0 is one, -1 none (every image
	// reaches the model as its description), at most 20. Images past it, and those of earlier turns of the conversation,
	// are replaced in the model's history by a description written for each.
	AttachedImages int `json:"attached_images,omitempty"`
	// DescribeImages, false, retires images to a short placeholder instead of a description a model writes (one request
	// per image). Unset is true.
	DescribeImages *bool `json:"describe_images,omitempty"`
	// HotMaxTokens caps the always-fresh "hot" layer.
	HotMaxTokens int `json:"hot_max_tokens"`
	// AffinityShards spreads a large agent tree over several provider cache routing
	// keys; 0 or 1 uses one.
	AffinityShards int `json:"affinity_shards"`
}

// SharedTTLDuration is SharedTTL as a duration (5 minutes when unset).
func (c Cache) SharedTTLDuration() time.Duration {
	if c.SharedTTL == "1h" {
		return time.Hour
	}
	return 5 * time.Minute
}

// Agents is the delegation policy: which models may do which kinds of work for child agents, and the caps. Zero caps take
// the defaults of internal/tree.
type Agents struct {
	// Models lists the models child agents may run on, in preference order for each kind of work. Empty: the session's
	// model does everything.
	Models []AgentModel `json:"models,omitempty"`
	// MaxConcurrent bounds the child agents running at once in a session.
	MaxConcurrent int `json:"max_concurrent,omitempty"`
	// MaxTotal bounds the child agents created over a session.
	MaxTotal int `json:"max_total,omitempty"`
	// MaxDepth bounds how deep delegation goes (the main agent is depth 0).
	MaxDepth int `json:"max_depth,omitempty"`
	// MaxChildren bounds the open children of one agent.
	MaxChildren int `json:"max_children,omitempty"`
	// Off turns delegation off.
	Off bool `json:"off,omitempty"`
	// Review is the review an agent's changed code needs before the agent answers: "cross-family" (the default: a reviewer of a
	// model family that wrote none of it), "any" or "off".
	Review string `json:"review,omitempty"`
	// Frontier lets the agents ask an external frontier agent (Claude Code, Codex) one question at a time. Off by default; only the
	// user's own file may set it, as a question leaves the machine.
	Frontier AgentFrontier `json:"frontier,omitzero"`
}

// AgentFrontier is frontier help: whether the agents may ask, whom, what the frontier agent sees, how many questions a session may
// ask and when to ask.
type AgentFrontier struct {
	// Enabled turns frontier help on for every session (a session can also turn it on with --frontier).
	Enabled bool `json:"enabled,omitempty"`
	// Agents are ACP registry ids ("claude-acp", "codex-acp"); empty: those of Claude Code and Codex whose program is installed.
	Agents []string `json:"agents,omitempty"`
	// Access is "question" (the default: the frontier agent sees the question alone, no project file) or "read" (it may read the
	// asking agent's directory, never change it).
	Access string `json:"access,omitempty"`
	// MaxCalls bounds the questions of a session (0: 5).
	MaxCalls int `json:"max_calls,omitempty"`
	// Guidance says when the agents should ask: a preset id (stuck, architect, critic, knowledge) or the user's own words (empty:
	// stuck, ask when the models they have hit a wall).
	Guidance string `json:"guidance,omitempty"`
}

// AgentModel allows one model, or an external ACP agent, some kinds of work.
type AgentModel struct {
	// Model is a model reference, or "acp:<name>" for an external agent started with Command and Args.
	Model string `json:"model"`
	// Work lists plan, code, test, review, research, docs or any; empty is any.
	Work []string `json:"work,omitempty"`
	// MaxConcurrent bounds the agents on this model running at once.
	MaxConcurrent int `json:"max_concurrent,omitempty"`
	// Family is who made the model, compared by a cross-family review; empty infers it from Model.
	Family string `json:"family,omitempty"`
	// Command and Args start an external ACP agent. Only the user's own file may set them.
	Command string   `json:"command,omitempty"`
	Args    []string `json:"args,omitempty"`
}

// Plugins chooses which plugins are on. Profile names a starting point
// ("standard" when empty; `sleipnir plugins profiles` lists them); Enabled turns
// single plugins on or off by id over it; Settings holds each plugin's own
// settings by id. Every layer may add to Enabled and Settings key by key. A
// repository's file may turn plugins off, but turning one on from a project
// file needs the project to be trusted (trust.go), like the other settings that
// can run code.
type Plugins struct {
	Profile  string                    `json:"profile,omitempty"`
	Enabled  map[string]bool           `json:"enabled,omitempty"`
	Settings map[string]map[string]any `json:"settings,omitempty"`
}

// Tools bounds tool output and work (mirrors tools.Limits).
type Tools struct {
	MaxOutputChars    int `json:"max_output_chars"`
	DefaultTimeoutSec int `json:"default_timeout_sec"`
	MaxTimeoutSec     int `json:"max_timeout_sec"`
	// WebAllowPrivate lets web tools reach private and loopback addresses.
	WebAllowPrivate bool `json:"web_allow_private"`
	// WebAllowHosts are hosts the web tools may always reach.
	WebAllowHosts []string `json:"web_allow_hosts,omitempty"`
	// BrowserPath names the Chrome or Chromium the browser tool runs; empty finds one in the usual places.
	BrowserPath string `json:"browser_path,omitempty"`
	// BuiltinSkills offers the skills that ship with Sleipnir to the skill tool
	// (skills.BuiltinNames). A skill of the same name elsewhere replaces one.
	BuiltinSkills bool `json:"builtin_skills"`
	// Groups pins the on-demand tool groups (internal/toolgroups).
	Groups Groups `json:"groups,omitempty"`
}

// Groups pins the on-demand tool groups of a session. The zero value is the
// built-in default: every group the built-ins register is held aside and loads
// on demand through the tools tool.
type Groups struct {
	// Load names the groups a session loads at startup, so their tools are in
	// every request's list from the first one.
	Load []string `json:"load,omitempty"`
	// Off names the groups a session never offers, even when a plugin registers
	// their tools: they are held out of the catalog and out of the list.
	Off []string `json:"off,omitempty"`
}

// Resources is the share of the computer the agents' commands live in, across every agent and every Sleipnir process of
// the user (internal/machine, docs/CONFIGURATION.md). Zero values are computed from the machine's size. Only the user's own
// file sets it: how much of the machine agents may take is not a repository's choice.
type Resources struct {
	// CPUs is how many cores the agents' commands may use together (0: all but a quarter, at least two, left free).
	CPUs int `json:"cpus"`
	// HeavySlots is how many builds, test runs and installs run at once on the machine (0: one per four CPUs, at least one).
	HeavySlots int `json:"heavy_slots"`
	// MemoryReserveMB is the memory in MiB kept free for the rest of the machine (0: 15% of it, between 1 and 8 GiB).
	MemoryReserveMB int `json:"memory_reserve_mb"`
	// Priority of the agents' commands: "low" (the default) or "normal".
	Priority string `json:"priority,omitempty"`
	// MemoryLimit is "on" (the default, also for "") or "off": whether the agents' commands run under a hard memory ceiling the
	// operating system holds, the machine's memory less the reserve, at most half of it for one command. "on" asks for it; it holds
	// only where the system can give one (Linux with a systemd user manager whose set-up succeeds); elsewhere, or when the set-up fails,
	// the commands run without it and the memory guard is all there is.
	MemoryLimit string `json:"memory_limit,omitempty"`
	// Unlimited turns every limit off.
	Unlimited bool `json:"unlimited"`
}

// Storage is the housekeeping of the data directory ($SLEIPNIR_HOME, else ~/.sleipnir; docs/STORAGE.md): what the harness reclaims
// by itself. It never deletes a session or its history: only what a session can do without, the worktrees of a stopped session that
// hold nothing of their own, scratch directories and the worktrees of sessions that are gone. Only the user's own file sets it.
type Storage struct {
	// Clean is "auto" (the default, also for "") or "off": whether the harness reclaims room by itself, at most once a day.
	// `sleipnir storage clean` works either way.
	Clean string `json:"clean,omitempty"`
	// WorktreeIdle is how long a stopped session must have gone unwritten before the trees of its child agents that hold
	// nothing of their own are removed ("3d" when empty; 36h, 2w and the like; at least an hour). A resumed session makes them again.
	WorktreeIdle string `json:"worktree_idle,omitempty"`
}

// Memory is how the agents' memory (the memory tool's notes and the lessons of earlier goals) is searched. Only the user's own
// file sets it: the semantic modes spend the user's provider credit on embeddings, which is not a repository's choice.
type Memory struct {
	// Semantic is how a memory search ranks what it finds: "roles" (the default, also for ""), "provider" or "off".
	//   - roles: by meaning when the service roles embedder and reranker name models (--role-model, models.roles), by keyword
	//     otherwise;
	//   - provider: as roles, and a role left unset takes the embeddings or rerank model the session's provider lists in its
	//     catalogue, which the session names at its start;
	//   - off: by keyword only, whatever the roles say.
	Semantic string `json:"semantic,omitempty"`
}

// Semantic memory modes (Memory.Semantic).
const (
	SemanticRoles    = "roles"
	SemanticProvider = "provider"
	SemanticOff      = "off"
)

// SemanticModes lists the values of Memory.Semantic, the default first.
var SemanticModes = []string{SemanticRoles, SemanticProvider, SemanticOff}

// SemanticMode is Semantic lower-cased and trimmed, SemanticRoles when it is empty or unknown.
func (m Memory) SemanticMode() string {
	switch v := strings.ToLower(strings.TrimSpace(m.Semantic)); v {
	case SemanticProvider, SemanticOff:
		return v
	}
	return SemanticRoles
}

// Storage cleanup modes.
const (
	StorageCleanAuto = "auto"
	StorageCleanOff  = "off"
)

// DefaultWorktreeIdle is the default of Storage.WorktreeIdle.
const DefaultWorktreeIdle = "3d"

// AutoClean reports whether the harness reclaims room in the data directory by itself.
func (s Storage) AutoClean() bool {
	return !strings.EqualFold(strings.TrimSpace(s.Clean), StorageCleanOff)
}

// Idle is WorktreeIdle, or its default when empty.
func (s Storage) Idle() string {
	if v := strings.TrimSpace(s.WorktreeIdle); v != "" {
		return v
	}
	return DefaultWorktreeIdle
}

// DefaultTimeout is DefaultTimeoutSec as a duration.
func (t Tools) DefaultTimeout() time.Duration {
	return time.Duration(t.DefaultTimeoutSec) * time.Second
}

// MaxTimeout is MaxTimeoutSec as a duration.
func (t Tools) MaxTimeout() time.Duration { return time.Duration(t.MaxTimeoutSec) * time.Second }

// Defaults returns the built-in configuration: the lowest-precedence layer.
// Numbers the engines own (cache and delegation tuning) are left at 0, meaning "the
// engine's default"; the rest mirror the defaults of the packages they feed.
func Defaults() *Config {
	return &Config{
		Permissions: Permissions{Mode: string(perm.ModeDefault)},
		// the defaults of the settings whose zero value is a word, so that a page of the configuration lists them
		Resources: Resources{Priority: "low", MemoryLimit: "on"},
		Cache: Cache{
			SharedTTL:             "5m",
			MinLayerForBreakpoint: 1500, // kv.DefaultPolicy
		},
		Tools: Tools{
			MaxOutputChars:    24_000, // tools.DefaultLimits
			DefaultTimeoutSec: 120,
			MaxTimeoutSec:     600,
			BuiltinSkills:     true,
		},
	}
}

// SplitModelRef splits "provider/model" at the first slash; the model part may
// itself contain slashes (marketplace ids such as "openrouter/vendor/model").
func SplitModelRef(ref string) (provider, model string, ok bool) {
	provider, model, ok = strings.Cut(ref, "/")
	if !ok || provider == "" || model == "" || strings.TrimSpace(ref) != ref {
		return "", "", false
	}
	return provider, model, true
}

// ValidModelRef reports whether ref names a model a setting may hold: provider/model with neither part empty (the model part may hold
// more slashes), and no white space, control or invisible character anywhere, which no model id holds and a resolved model refuses.
func ValidModelRef(ref string) bool {
	if _, _, ok := SplitModelRef(ref); !ok {
		return false
	}
	return strings.IndexFunc(ref, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) || unicode.Is(unicode.Cf, r) }) < 0
}

// ModelFor returns the "provider/model" reference for a role: its entry in
// Models.Roles, else Models.Default ("" when neither is set).
func (c *Config) ModelFor(role string) string {
	if ref := c.Models.Roles[role]; ref != "" {
		return ref
	}
	return c.Models.Default
}

// ModeFor returns the permission mode for a role: the role's override, else the
// global mode, else "default".
func (p Permissions) ModeFor(role string) perm.Mode {
	if m := p.Roles[role].Mode; m != "" {
		return perm.Mode(m)
	}
	if p.Mode != "" {
		return perm.Mode(p.Mode)
	}
	return perm.ModeDefault
}

// knownKey reports whether name is exactly a top-level key of Config. Matching
// is case-sensitive on purpose: "Models" is a typo to be reported, not a second
// spelling of "models" that silently takes effect.
func knownKey(name string) bool {
	for _, f := range structFields(reflect.TypeOf(Config{})) {
		if f.name == name {
			return true
		}
	}
	return false
}

// UnmarshalJSON decodes into c, leaving fields that are absent from data
// untouched (so decoding over Defaults() overlays them), and collects unknown
// top-level keys into Extra.
func (c *Config) UnmarshalJSON(data []byte) error {
	var all map[string]json.RawMessage
	if err := json.Unmarshal(data, &all); err != nil {
		return err
	}
	known := map[string]json.RawMessage{}
	extra := map[string]json.RawMessage{}
	for k, v := range all {
		if knownKey(k) {
			known[k] = v
		} else {
			extra[k] = v
		}
	}
	b, err := json.Marshal(known)
	if err != nil {
		return err
	}
	type plain Config // no methods: avoids recursing into this function
	if err := json.Unmarshal(b, (*plain)(c)); err != nil {
		return err
	}
	if len(extra) > 0 {
		if c.Extra == nil {
			c.Extra = map[string]json.RawMessage{}
		}
		for k, v := range extra {
			c.Extra[k] = v
		}
	}
	return nil
}

// MarshalJSON encodes c with Extra's keys included, so a decode/encode round
// trip loses nothing.
func (c Config) MarshalJSON() ([]byte, error) {
	type plain Config
	b, err := json.Marshal(plain(c))
	if err != nil || len(c.Extra) == 0 {
		return b, err
	}
	var all map[string]json.RawMessage
	if err := json.Unmarshal(b, &all); err != nil {
		return nil, err
	}
	for k, v := range c.Extra {
		if _, taken := all[k]; !taken {
			all[k] = v
		}
	}
	return marshalSorted(all)
}

// marshalSorted encodes a value with sorted keys, no HTML escaping and no
// trailing newline.
func marshalSorted(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimRight(buf.Bytes(), "\n"), nil
}

// sortedKeys returns string map keys in lexical order for deterministic configuration processing.
func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
