package translate

import (
	"encoding/json"
	"net/url"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/anemos-labs/sleipnir/internal/tui/state"
)

// mainID is the id of the agent the person talks to, in the log and in the vocabulary (session.RootAgent).
const mainID = "main"

// uiID is the agent id of the vocabulary: the harness's own, except "mgr", an older host's name for the main agent, which is "main".
func uiID(id string) string {
	if id == "mgr" {
		return mainID
	}
	return id
}

// nonAgent reports whether a log's agent field names nobody of the vocabulary: the harness itself or the notes curator.
func nonAgent(id string) bool {
	switch id {
	case "", "harness", "curator":
		return true
	}
	return false
}

// displayName is the tool's name as the page shows it.
func displayName(tool string) string {
	switch tool {
	case "bash", "bash_output", "bash_kill":
		return "Bash"
	case "read":
		return "Read"
	case "write":
		return "Write"
	case "edit", "apply_patch":
		return "Edit"
	case "glob":
		return "Glob"
	case "grep":
		return "Grep"
	case "ls":
		return "Ls"
	case "web_fetch":
		return "WebFetch"
	case "web_search":
		return "WebSearch"
	case "plan":
		return "Plan"
	case "agent":
		return "Agent"
	case "note":
		return "Notes"
	case "recall":
		return "Recall"
	case "skill":
		return "Skill"
	case "mcp__search":
		return "MCP search"
	case "mcp__call":
		return "MCP call"
	}
	if srv, name, ok := mcpName(tool); ok {
		return srv + "." + name
	}
	if tool == "" {
		return "Tool"
	}
	r := []rune(tool)
	return strings.ToUpper(string(r[0])) + string(r[1:])
}

// mcpName splits an MCP tool name, mcp__server__tool.
func mcpName(tool string) (srv, name string, ok bool) {
	rest, found := strings.CutPrefix(tool, "mcp__")
	if !found {
		return "", "", false
	}
	srv, name, ok = strings.Cut(rest, "__")
	return srv, name, ok && srv != "" && name != ""
}

// callInput is the part of a tool call's arguments the page's rows read.
type callInput struct {
	Description string  `json:"description"`
	Background  bool    `json:"run_in_background"`
	Command     string  `json:"command"`
	Path        string  `json:"path"`
	FilePath    string  `json:"file_path"`
	Content     *string `json:"content"`
	Pattern     string  `json:"pattern"`
	URL         string  `json:"url"`
	Query       string  `json:"query"`
	Action      string  `json:"action"`
	state.ToolTarget
	IDs    []string        `json:"ids"`
	Title  string          `json:"title"`
	Text   string          `json:"text"`
	Work   string          `json:"work"`
	Name   string          `json:"name"`
	Handle string          `json:"handle"`
	Job    string          `json:"job"`
	Shell  string          `json:"shell_id"`
	Items  json.RawMessage `json:"items"`
	Patch  string          `json:"patch"`
	Input  string          `json:"input"`
	Tool   string          `json:"tool"`
}

// maxDecodedInput bounds the arguments the translator decodes: a call with more is shown by its name.
const maxDecodedInput = 8 << 20

// jobID retains older job and shell spellings in recorded calls.
func (in *callInput) jobID(tool string) string {
	return firstNonEmpty(in.IDFor(tool), in.Job, in.Shell)
}

// decodeInput reads a tool call's arguments; a field of the wrong type is left out.
func decodeInput(raw json.RawMessage) callInput {
	var in callInput
	if len(raw) > 0 && len(raw) <= maxDecodedInput {
		_ = json.Unmarshal(raw, &in)
	}
	return in
}

// pathOf is the path a file tool names, project-relative with / separators when it is under root.
func pathOf(root string, in *callInput) string {
	return relPath(root, firstNonEmpty(in.Path, in.FilePath))
}

// relPath shows p relative to root when it lies under it, with / separators.
func relPath(root, p string) string {
	if p == "" {
		return ""
	}
	if root != "" && filepath.IsAbs(p) {
		if r, err := filepath.Rel(root, p); err == nil && r != ".." && !strings.HasPrefix(r, ".."+string(filepath.Separator)) {
			p = r
		}
	}
	return filepath.ToSlash(p)
}

// argOf is the one-line argument of a tool row: the command, the path, the pattern, what the agent tool was asked. spawned is the
// id of the child an agent tool's spawn started, when its result said so.
func argOf(root, tool string, in *callInput, spawned string) string {
	switch tool {
	case "bash":
		return in.Command
	case "bash_output":
		return "output " + in.jobID(tool)
	case "bash_kill":
		return "kill " + in.jobID(tool)
	case "read", "write", "edit", "ls":
		return pathOf(root, in)
	case "apply_patch":
		return strings.Join(patchFiles(in.Patch, in.Input), ", ")
	case "glob":
		return firstNonEmpty(in.Pattern, pathOf(root, in))
	case "grep":
		return strings.TrimSpace(in.Pattern + " " + pathOf(root, in))
	case "web_fetch":
		if u, err := url.Parse(in.URL); err == nil && u.Host != "" {
			return u.Host + u.EscapedPath()
		}
		return in.URL
	case "web_search":
		return in.Query
	case "plan":
		var items []json.RawMessage
		if json.Unmarshal(in.Items, &items) == nil {
			return strconv.Itoa(len(items)) + " steps"
		}
		return ""
	case "agent":
		v := in.Action
		switch in.Action {
		case "spawn":
			who := firstNonEmpty(spawned, in.Name)
			if in.Work != "" {
				who = strings.TrimSpace(who + " (" + in.Work + ")")
			}
			v += " " + who
		case "wait", "status":
			v += " " + strings.Join(in.IDs, " ")
		default:
			v += " " + in.IDFor(tool)
		}
		return strings.TrimSpace(v)
	case "note":
		return firstNonEmpty(in.Action, "append")
	case "recall":
		return firstNonEmpty(in.Handle, in.IDFor(tool))
	case "skill":
		return in.Name
	case "mcp__search":
		return in.Query
	case "mcp__call": // a tool server's tool that loads on demand: shown as its own name would be
		if srv, name, ok := mcpName(in.Tool); ok {
			return srv + "." + name
		}
		return in.Tool
	}
	if _, _, ok := mcpName(tool); ok {
		return firstNonEmpty(in.Command, in.Path, in.Query, in.URL, in.Text, in.Name, in.IDFor(tool))
	}
	return firstNonEmpty(in.Command, pathOf(root, in), in.Pattern, in.URL, in.Query, in.Action, in.Title, in.Text)
}

// patchHeader finds the files a patch names: unified diffs (+++ b/path) and the begin-patch format (*** Update File: path).
var patchHeader = regexp.MustCompile(`(?m)^(?:\+\+\+ (?:b/)?(\S+)|\*\*\* (?:Add|Update|Delete) File: (.+))$`)

// patchFiles lists the files a patch touches, in order, each once.
func patchFiles(patch, alt string) []string {
	p := firstNonEmpty(patch, alt)
	var out []string
	seen := map[string]bool{}
	for _, m := range patchHeader.FindAllStringSubmatch(p, 64) {
		f := strings.TrimSpace(firstNonEmpty(m[1], m[2]))
		if f == "" || f == "/dev/null" || seen[f] {
			continue
		}
		seen[f] = true
		out = append(out, f)
	}
	return out
}

// firstNonEmpty returns the first argument that is not empty.
func firstNonEmpty(ss ...string) string {
	for _, s := range ss {
		if s != "" {
			return s
		}
	}
	return ""
}
