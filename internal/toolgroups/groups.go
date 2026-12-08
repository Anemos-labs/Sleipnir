// Package toolgroups holds the on-demand tool groups: the built-in tools that
// are not in the default tool list every agent sends, and the small `tools`
// catalog tool that loads their group on demand.
//
// The default list is the small set most conversations need: reading, writing
// and searching the project's files, the shell, and the coordination the
// harness prompt assumes (delegation, recall, the plan, memory, the skill
// tool). The rest of the built-in tools are specialised: the web, the deep
// research, scan and pentest harnesses, and driving Sleipnir itself. They are
// held aside when the session freezes its tool list and loaded on demand, the
// way MCP tools past their budget do (see internal/mcp/deferred.go): the agent
// sees a stable catalog of the groups in the tools tool's description, and
// loading one puts its tools into the list for the rest of the run.
//
// The constitution and the role layer name a few tools that are held aside
// here (the web tools, the browser, the sleipnir tool): an agent that needs
// one of them loads its group first, which the tools tool's description says
// how to do. The instructions are not wrong, only incomplete until the load.
//
// Loading a group is a declared cache event, not a per-agent restriction: the
// tools layer of every agent's prompt changes once, the session says so (a
// layer.commit event), and the provider re-prices the prefix behind it. The
// universal tool list stays honest (AGENTS.md): every agent of a session sends
// the same list, before and after a load.
package toolgroups

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/anemos-labs/sleipnir/internal/core"
	"github.com/anemos-labs/sleipnir/internal/tools"
)

// ToolName is the catalog tool's name.
const ToolName = "tools"

// Group is one on-demand group of tools, with the one-line description the
// catalog shows for it.
type Group struct {
	// Name is the group's name, lower case: what a load names.
	Name string
	// Description is the one line the catalog shows for the group.
	Description string
	// Tools are the tool names in the group, in catalog order.
	Tools []string
}

// groups is the catalog, in a stable order: the order the tools tool's
// description lists them in, which is part of the cached prefix.
var groups = []Group{
	{Name: "web", Description: "fetch pages, search the web and drive a browser", Tools: []string{"web_fetch", "web_search", "browser"}},
	{Name: "deep", Description: "deep research, deep scans and penetration tests of the project", Tools: []string{"research", "scan", "pentest"}},
	{Name: "harness", Description: "drive Sleipnir's own features: scans, research, goals, schedules, plugins", Tools: []string{"sleipnir"}},
}

// Groups returns the catalog in its stable order.
func Groups() []Group {
	out := make([]Group, len(groups))
	for i, g := range groups {
		out[i] = Group{Name: g.Name, Description: g.Description, Tools: append([]string(nil), g.Tools...)}
	}
	return out
}

// Loader is what a session does with a load: the tools tool calls it.
type Loader interface {
	// Load loads a group's tools into the session's tool list and returns the
	// names that loaded, or an error naming why the group cannot load.
	Load(group string) ([]string, error)
	// Loaded lists the groups already loaded, sorted.
	Loaded() []string
}

// Hold moves every registered tool that belongs to a group out of reg and
// returns them keyed by group name. A group whose tools are not all registered
// (a plugin off, a search backend unset) holds the members that are
// registered; a group with nothing held is not in the map. The tools tool is
// never held: it is in the default list by design. The session freezes its
// spec list after Hold, so the held tools are out of it; Load puts them back.
func Hold(reg *tools.Registry) map[string][]tools.Tool {
	held := map[string][]tools.Tool{}
	for _, g := range groups {
		var members []tools.Tool
		for _, name := range g.Tools {
			if t, ok := reg.Remove(name); ok {
				members = append(members, t)
			}
		}
		if len(members) > 0 {
			held[g.Name] = members
		}
	}
	return held
}

// NewTool builds the catalog tool for a set of held tools: its description
// lists the groups that actually hold tools in this session, in the catalog's
// stable order, so the description is stable bytes for the session.
func NewTool(held map[string][]tools.Tool, loader Loader) tools.Tool {
	return &catalogTool{held: held, loader: loader, spec: core.ToolSpec{
		Name: ToolName, Description: catalogDescription(held), InputSchema: json.RawMessage(catalogSchema),
	}}
}

// catalogDescription is the tools tool's description: the groups that hold tools
// in this session, one line each, and how to load one. It is built once per
// session from the held map, so it is stable bytes for the session.
func catalogDescription(held map[string][]tools.Tool) string {
	var b strings.Builder
	b.WriteString("Tool groups that load on demand: they are not in your tool list until you load them. ")
	b.WriteString("Load one with {\"action\": \"load\", \"group\": \"<name>\"}; its tools join your list from your next request and you call them by name. ")
	b.WriteString("Listing them again (action list, or no action) shows the groups and which are loaded.")
	var any bool
	for _, g := range groups {
		members := held[g.Name]
		if len(members) == 0 {
			continue
		}
		if !any {
			b.WriteString("\n\nGroups: ")
			any = true
		}
		names := make([]string, 0, len(members))
		for _, t := range members {
			names = append(names, t.Spec().Name)
		}
		sort.Strings(names)
		fmt.Fprintf(&b, "%s (%s): %s. ", g.Name, strings.Join(names, ", "), g.Description)
	}
	if !any {
		b.WriteString("\n\nNo tool groups are held in this session.")
	}
	return b.String()
}

// catalogSchema is the tools tool's input schema.
var catalogSchema = `{"properties":{"action":{"type":"string","enum":["list","load"],"description":"list: show the groups and which are loaded (default); load: load a group's tools"},"group":{"type":"string","description":"load: the group's name, one of the groups listed in the tool's description"}},"type":"object"}`

// catalogTool is the tools tool.
type catalogTool struct {
	held   map[string][]tools.Tool
	loader Loader
	spec   core.ToolSpec
}

// Spec implements tools.Tool.
func (t *catalogTool) Spec() core.ToolSpec {
	sp := t.spec
	sp.InputSchema = append(json.RawMessage(nil), sp.InputSchema...)
	return sp
}

// Run implements tools.Tool. list reads only the frozen catalog and the loaded
// state; load asks the session's loader, which is the declared cache event.
func (t *catalogTool) Run(_ context.Context, c *tools.Call) (*tools.Result, error) {
	var in struct {
		Action string `json:"action"`
		Group  string `json:"group"`
	}
	if len(c.Input) > 0 {
		if err := json.Unmarshal(c.Input, &in); err != nil {
			return tools.Errorf("%s takes {\"action\": \"list\"} or {\"action\": \"load\", \"group\": \"<name>\"}: %v", ToolName, err), nil
		}
	}
	switch strings.ToLower(strings.TrimSpace(in.Action)) {
	case "", "list":
		return &tools.Result{Text: t.list()}, nil
	case "load":
		return t.load(strings.ToLower(strings.TrimSpace(in.Group)))
	}
	return tools.Errorf("%s: action is list or load", ToolName), nil
}

// list renders the catalog and the loaded state.
func (t *catalogTool) list() string {
	var b strings.Builder
	loaded := map[string]bool{}
	for _, n := range t.loader.Loaded() {
		loaded[n] = true
	}
	for _, g := range groups {
		members := t.held[g.Name]
		if len(members) == 0 {
			continue
		}
		names := make([]string, 0, len(members))
		for _, m := range members {
			names = append(names, m.Spec().Name)
		}
		sort.Strings(names)
		state := ""
		if loaded[g.Name] {
			state = " (loaded)"
		}
		fmt.Fprintf(&b, "%s (%s): %s%s\n", g.Name, strings.Join(names, ", "), g.Description, state)
	}
	if b.Len() == 0 {
		b.WriteString("No tool groups are held in this session.\n")
	}
	return strings.TrimSpace(b.String())
}

// load loads one group through the session's loader. A name that is not a group
// but is a tool of one loads that group instead: the call is unambiguous (the
// catalog's groups hold no tool twice), and refusing it costs the model a step
// the same way a refused "task.get" costs one (see agent.actionCall). A name
// that is neither is refused with the groups that actually load here, so the
// answer says what to try instead of pointing back at this tool's description.
func (t *catalogTool) load(name string) (*tools.Result, error) {
	if name == "" {
		return tools.Errorf("%s load: group is the name of a group listed in this tool's description", ToolName), nil
	}
	if _, ok := t.held[name]; !ok {
		if res := t.loadToolName(name); res != nil {
			return res, nil
		}
		return tools.Errorf("%s load: no tool group named %q; the groups that load on demand are %s", ToolName, name, heldGroupList(t.held)), nil
	}
	// Loading a group that is already loaded is not a failure: its tools are in the list and can be called, so the result is a
	// success naming them. (A load that answered "already loaded" as an error left a model convinced the load had failed and it
	// kept guessing instead of calling the tool.)
	if slices.Contains(t.loader.Loaded(), name) {
		return &tools.Result{Text: fmt.Sprintf("group %s is already loaded: %s. Their tools are in your list; call them by name.", name, strings.Join(groupToolNames(t.held[name]), ", "))}, nil
	}
	names, err := t.loader.Load(name)
	if err != nil {
		// Two callers racing for the same group are not a failure: the loader reports the outcome of the load under way to
		// the second caller, and when that load succeeded the group is loaded and its tools are in — the same recheck
		// Session.ensureGroup makes.
		if slices.Contains(t.loader.Loaded(), name) {
			return &tools.Result{Text: fmt.Sprintf("group %s is already loaded: %s. Their tools are in your list; call them by name.", name, strings.Join(groupToolNames(t.held[name]), ", "))}, nil
		}
		return tools.Errorf("%s load: %v", ToolName, err), nil
	}
	sort.Strings(names)
	return &tools.Result{Text: fmt.Sprintf("loaded group %s: %s. Their tools are in your list from your next request; call them by name.", name, strings.Join(names, ", "))}, nil
}

// groupToolNames lists the names of a group's members, sorted.
func groupToolNames(members []tools.Tool) []string {
	out := make([]string, 0, len(members))
	for _, m := range members {
		out = append(out, m.Spec().Name)
	}
	sort.Strings(out)
	return out
}

// loadToolName loads the group holding a tool the load named ("research" is a
// tool of the deep group): the group's tools load and the result says which
// group they came from, or says the group is already loaded. nil when the name
// is no tool of any held group, which the caller refuses.
func (t *catalogTool) loadToolName(name string) *tools.Result {
	for _, g := range groups {
		if _, ok := t.held[g.Name]; !ok {
			continue
		}
		holds := false
		for _, m := range t.held[g.Name] {
			if m.Spec().Name == name {
				holds = true
				break
			}
		}
		if !holds {
			continue
		}
		if slices.Contains(t.loader.Loaded(), g.Name) {
			return &tools.Result{Text: fmt.Sprintf("%q is a tool of the %s group, which is loaded: its tools are in your list; call %s directly", name, g.Name, name)}
		}
		names, err := t.loader.Load(g.Name)
		if err != nil {
			// The group loaded under way by another caller finished first: its outcome is the load's, and the group is there
			// with its tools in (the same recheck Session.ensureGroup makes).
			if slices.Contains(t.loader.Loaded(), g.Name) {
				return &tools.Result{Text: fmt.Sprintf("%q is a tool of the %s group, which is loaded: its tools are in your list; call %s directly", name, g.Name, name)}
			}
			return tools.Errorf("%s load: %q is a tool of the %s group, but the group could not load: %v", ToolName, name, g.Name, err)
		}
		sort.Strings(names)
		return &tools.Result{Text: fmt.Sprintf("%q is a tool of the %s group, so %s loaded: %s. Their tools are in your list from your next request; call them by name.", name, g.Name, g.Name, strings.Join(names, ", "))}
	}
	return nil
}

// heldGroupList names the groups that hold tools in this session, in the catalog's order.
func heldGroupList(held map[string][]tools.Tool) string {
	var out []string
	for _, g := range groups {
		if len(held[g.Name]) > 0 {
			out = append(out, g.Name)
		}
	}
	if len(out) == 0 {
		return "none in this session"
	}
	return strings.Join(out, ", ")
}
