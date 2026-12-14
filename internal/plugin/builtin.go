package plugin

// Built-in plugin ids that other packages switch on.
const (
	FS            = "fs"
	Shell         = "shell"
	Web           = "web"
	Browser       = "browser"
	Recall        = "recall"
	SkillTool     = "skill"
	MemoryTool    = "memory"
	PlanTool      = "plan"
	Harness       = "harness"
	MCP           = "mcp"
	Skills        = "skills"
	BuiltinSkills = "builtin-skills"
	Commands      = "commands"
	Agents        = "agents"
	Hooks         = "hooks"
	Instructions  = "instructions"
	Goal          = "goal"
	Lessons       = "lessons"
	Delivery      = "delivery"
	Checkpoints   = "checkpoints"
	Recon         = "recon"
	UpdateCheck   = "update-check"
	Research      = "research"
	Scan          = "scan"
	Pentest       = "pentest"
	ViewPrefix    = "view:"
)

// WebViews are the web page's views that are plugins, "view:<name>", with the
// rail entries they own. Settings is core; Research, Deep scan and the
// conversation belong to their own plugins or to none; Doctor, Schedule and
// the command runner are part of Tools.
var WebViews = []struct{ Name, Title, Description string }{
	{"workspace", "Workspace", "the project's files, the changes and the checkpoints"},
	{"cache", "Cache", "how much of each prompt was read from the provider's cache, and what it cost"},
	{"sessions", "Sessions", "recorded sessions: resume, replay, watch, prune"},
	{"tools", "Tools", "every sleipnir command, with a form and its output; doctor and schedule"},
	{"plugins", "Plugins", "switch plugins on and off and change their settings"},
	{"memory", "Memory", "the agents' notes, the instruction files and the lessons, to read and edit"},
	{"pentest", "Pentest", "the project's penetration tests: scope, assets, the exploration graph, findings and recorded traffic"},
}

// Builtin returns the manifests of the plugins compiled into Sleipnir, in
// catalogue order. The slice is new on every call.
func Builtin() []Manifest {
	tool := func(id, title, desc string, names ...string) Manifest {
		m := Manifest{ID: id, Title: title, Description: desc, Category: CatTools}
		for _, n := range names {
			m.Contributes = append(m.Contributes, Contribution{KindTool, n})
		}
		return m
	}
	ms := []Manifest{
		tool(FS, "Files", "read, write, edit and search the project's files", "read", "write", "edit", "apply_patch", "ls", "glob", "grep"),
		tool(Shell, "Shell", "run commands in the project, in the foreground or the background", "bash", "bash_output", "bash_kill"),
		tool(Web, "Web", "fetch pages and, with a search key, search the web", "web_fetch", "web_search"),
		{ID: Browser, Title: "Browser", Description: "a headless Chrome the agents open pages in, look at and use; you watch it and point at it", Category: CatTools,
			Contributes: []Contribution{{KindTool, "browser"}, {KindSlash, "browser"}}},
		tool(Recall, "Recall", "read back tool output that was folded out of the conversation", "recall"),
		tool(SkillTool, "Skill tool", "load a skill's instructions on demand", "skill"),
		tool(MemoryTool, "Memory notes", "save short notes for later sessions (~/.sleipnir/MEMORY.md); they are shown to you as they are saved", "memory"),
		tool(PlanTool, "Plan", "keep each agent's plan in front of it", "plan"),
		tool(Harness, "Sleipnir tool", "the agent you talk to drives Sleipnir for you when you ask: deep scans, research, goals, schedules, plugins of its own, and a reload that applies them", "sleipnir"),
		{ID: MCP, Title: "MCP servers", Description: "tool servers (Model Context Protocol) from the configuration", Category: CatTools,
			Contributes: []Contribution{{KindMCP, "*"}, {KindSlash, "mcp"}}},

		{ID: Skills, Title: "Skills", Description: "SKILL.md files from your skills directories and the project's", Category: CatExtensions,
			Requires: []string{SkillTool}, Contributes: []Contribution{{KindSkill, "*"}, {KindSlash, "skills"}, {KindPrompt, "skills listing"}}},
		{ID: BuiltinSkills, Title: "Built-in skills", Description: "the skills that ship with Sleipnir, loaded on demand", Category: CatExtensions,
			Requires: []string{Skills}, Contributes: []Contribution{{KindSkill, "built-in"}}},
		{ID: Commands, Title: "Custom commands", Description: "slash commands from markdown templates in your commands directories", Category: CatExtensions,
			Contributes: []Contribution{{KindSlash, "*"}}},
		{ID: Hooks, Title: "Hooks", Description: "commands that run around tool calls and session events (the hooks key)", Category: CatExtensions,
			Contributes: []Contribution{{KindHook, "*"}, {KindSlash, "hooks"}}},
		{ID: Instructions, Title: "Instruction files", Description: "AGENTS.md, CLAUDE.md and SLEIPNIR.md in the shared prompt", Category: CatExtensions,
			Contributes: []Contribution{{KindPrompt, "instructions"}, {KindSlash, "memory"}}},

		{ID: Agents, Title: "Child agents", Description: "agents may start child agents for parts of a job (internal/tree)", Category: CatAgents,
			Contributes: []Contribution{{KindTool, "agent"}, {KindRole, "*"}, {KindSlash, "agents"}}},
		{ID: Goal, Title: "Standing goals", Description: "/goal: work until a goal is met; /loop: keep working until stopped", Category: CatAgents,
			Contributes: []Contribution{{KindSlash, "goal"}, {KindSlash, "loop"}, {KindEvent, "goal"}}},
		{ID: Lessons, Title: "Lesson memory", Description: "what earlier goals taught, recalled at a goal's start by keyword, and by meaning with an embedder model (--role-model embedder=M)", Category: CatAgents,
			Requires: []string{Goal}, Contributes: []Contribution{{KindPrompt, "lessons"}}},
		{ID: Delivery, Title: "GitHub delivery", Description: "Auto-fix CI & reviews and Auto-merge for each objective (needs gh)", Category: CatAgents,
			Contributes: []Contribution{{KindSlash, "delivery"}}},
		{ID: Checkpoints, Title: "Checkpoints", Description: "snapshots of the files before each change, for /rewind", Category: CatCore,
			Core: true, CoreReason: "every edit is recorded through it: the write guard, worktree merges and the Workspace views read it",
			Contributes: []Contribution{{KindSlash, "rewind"}}},
		{ID: Recon, Title: "Project survey", Description: "a short survey of the project (layout, build and test commands) in the shared prompt", Category: CatAgents,
			Contributes: []Contribution{{KindPrompt, "recon"}, {KindSlash, "recon"}}},
		{ID: Research, Title: "Deep research", Description: "/research: the agents research a question on the web, every quote checked on its page, and publish a wiki; /goal --research researches before building",
			Category: CatAgents, Requires: []string{Web, Goal},
			Contributes: []Contribution{{KindTool, "research"}, {KindSlash, "research"}, {KindCLI, "research"}, {KindView, "research"}, {KindNav, "research"}, {KindPrompt, "research context"}}},
		{ID: Scan, Title: "Deep scan", Description: "/scan: the agents map a whole repository at a pinned commit, hunt it for holes, and report only what verifiers confirmed and the sandbox reproduced",
			Category: CatAgents, Off: true, Requires: []string{Goal},
			Contributes: []Contribution{{KindTool, "scan"}, {KindSlash, "scan"}, {KindCLI, "scan"}}},
		{ID: Pentest, Title: "Penetration test", Description: "/pentest: the agents attack a live target over the network, record every exchange through its own proxy, and report only the holes they confirmed",
			Category: CatAgents, Off: true, Requires: []string{Goal},
			Contributes: []Contribution{{KindTool, "pentest"}, {KindSlash, "pentest"}, {KindCLI, "pentest"}, {KindView, "pentest"}, {KindNav, "pentest"}}},
		{ID: UpdateCheck, Title: "Update check", Description: "say in the chat when a newer release is out", Category: CatAgents},
	}
	for _, v := range WebViews {
		ms = append(ms, Manifest{ID: ViewPrefix + v.Name, Title: v.Title, Description: v.Description, Category: CatInterface,
			Contributes: []Contribution{{KindView, v.Name}, {KindNav, v.Name}}})
	}
	ms = append(ms,
		Manifest{ID: "core:kernel", Title: "Plugin kernel", Description: "loads, orders and switches the plugins", Category: CatCore, Core: true,
			CoreReason: "it is what turns the others on and off"},
		Manifest{ID: "core:config", Title: "Configuration", Description: "the layered settings files", Category: CatCore, Core: true,
			CoreReason: "plugin choices are stored in it"},
		Manifest{ID: "core:session-log", Title: "Session log", Description: "the event log every view and replay reads", Category: CatCore, Core: true,
			CoreReason: "resume, replay and every view are built from it"},
		Manifest{ID: "core:agent-loop", Title: "Agent loop", Description: "sends the prompt, runs the tools, repeats", Category: CatCore, Core: true,
			CoreReason: "without it nothing runs"},
		Manifest{ID: "core:providers", Title: "Model providers", Description: "reaching the models: Heimdallm, OpenAI, Anthropic and the others", Category: CatCore, Core: true,
			CoreReason: "a session needs a model"},
		Manifest{ID: "core:web-shell", Title: "Web shell", Description: "the page's header, rail, chat and Settings", Category: CatCore, Core: true,
			CoreReason: "the Plugins page lives in it", Contributes: []Contribution{{KindView, "settings"}}},
	)
	for i := range ms {
		ms[i].Needs = append([]Need(nil), builtinNeeds[ms[i].ID]...)
	}
	sortManifests(ms)
	return ms
}

// Profile is a named starting point: which plugins are on before a person's
// own choices. A plugin not named keeps its manifest default.
type Profile struct {
	ID          string   `json:"id"`
	Title       string   `json:"title"`
	Description string   `json:"description"`
	On          []string `json:"on,omitempty"`
	Off         []string `json:"off,omitempty"`
	// Only, when set, turns every plugin off except these (and core).
	Only []string `json:"only,omitempty"`
}

// DefaultProfile is the profile used when the configuration names none.
const DefaultProfile = "standard"

// Profiles returns the built-in profiles.
func Profiles() []Profile {
	return []Profile{
		{ID: "standard", Title: "Standard", Description: "everything Sleipnir does by default"},
		{ID: "minimal", Title: "Minimal", Description: "one agent with the file and shell tools: nothing else in the prompt",
			Only: []string{FS, Shell, PlanTool, ViewPrefix + "workspace", ViewPrefix + "sessions", ViewPrefix + "tools", ViewPrefix + "plugins"}},
		{ID: "headless", Title: "Headless", Description: "standard without the web views, for scripts and CI",
			Off: viewIDs()},
	}
}

// viewIDs lists the ids of every web view plugin.
func viewIDs() []string {
	out := make([]string, 0, len(WebViews))
	for _, v := range WebViews {
		out = append(out, ViewPrefix+v.Name)
	}
	return out
}

// ProfileByID returns the built-in profile with that id.
func ProfileByID(id string) (Profile, bool) {
	for _, p := range Profiles() {
		if p.ID == id {
			return p, true
		}
	}
	return Profile{}, false
}
