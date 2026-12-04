package acpreg

import (
	"errors"
	"strings"
	"testing"
)

const doc = `{"version":"1","agents":[
 {"id":"opencode","name":"OpenCode","distribution":{"binary":{"linux-x86_64":{"cmd":"./opencode","args":["acp"]},"darwin-aarch64":{"cmd":"./opencode","args":["acp"]},"linux-aarch64":{"cmd":"./opencode","args":["acp"]},"darwin-x86_64":{"cmd":"./opencode","args":["acp"]},"windows-x86_64":{"cmd":"./opencode.exe","args":["acp"]}}}},
 {"id":"codex-acp","name":"Codex","distribution":{"npx":{"package":"@agentclientprotocol/codex-acp@2.13.0"}}},
 {"id":"fast-agent","name":"fast-agent","distribution":{"uvx":{"package":"fast-agent-acp","args":["--x"]}}},
 {"id":"bad id","name":"x","distribution":{}},
 {"id":"","name":"none"}
]}`

// The registry is parsed into its agents, an id with a space or none left out; an agent starts from its program on PATH, else
// through npx or uvx, and one that is not installed says what to install.
func TestResolveLooksOnlyOnPath(t *testing.T) {
	agents, err := Parse([]byte(doc))
	if err != nil || len(agents) != 3 {
		t.Fatalf("parse: %v %+v", err, agents)
	}
	onPath := map[string]bool{}
	lookPath = func(name string) (string, error) {
		if onPath[name] {
			return "/usr/bin/" + name, nil
		}
		return "", errors.New("not found")
	}
	t.Cleanup(func() { lookPath = defaultLookPath })
	oc, _ := Find(agents, "opencode")
	if _, err := Resolve(oc); err == nil || !strings.Contains(err.Error(), "not installed") {
		t.Errorf("opencode off PATH: %v", err)
	}
	onPath["opencode"], onPath["opencode.exe"] = true, true
	if l, err := Resolve(oc); err != nil || l.How != "installed" || !strings.HasSuffix(l.Command, "opencode") && !strings.HasSuffix(l.Command, "opencode.exe") || len(l.Args) != 1 || l.Args[0] != "acp" {
		t.Errorf("opencode on PATH: %+v %v", l, err)
	}
	cx, _ := Find(agents, "codex-acp")
	if _, err := Resolve(cx); err == nil || !strings.Contains(err.Error(), "npx") {
		t.Errorf("codex without npx: %v", err)
	}
	onPath["npx"] = true
	if l, err := Resolve(cx); err != nil || l.How != "npx" || strings.Join(l.Args, " ") != "-y @agentclientprotocol/codex-acp@2.13.0" {
		t.Errorf("codex through npx: %+v %v", l, err)
	}
	fa, _ := Find(agents, "FAST-AGENT")
	onPath["uvx"] = true
	if l, err := Resolve(fa); err != nil || l.How != "uvx" || strings.Join(l.Args, " ") != "fast-agent-acp --x" {
		t.Errorf("fast-agent through uvx: %+v %v", l, err)
	}
}

// A test binary never downloads the registry, and with no copy kept Load says so.
func TestLoadIsOfflineInTests(t *testing.T) {
	if URL != "" {
		t.Fatalf("URL in a test binary: %q", URL)
	}
	if _, err := Load(t.Context(), t.TempDir(), false); err == nil {
		t.Error("Load with no copy and no address returned no error")
	}
}
