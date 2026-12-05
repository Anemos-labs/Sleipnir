package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/anemos-labs/sleipnir/internal/config"
	"github.com/anemos-labs/sleipnir/internal/mcp"
	"github.com/anemos-labs/sleipnir/internal/mcp/mcptest"
)

func TestMCPPromptArgs(t *testing.T) {
	p := mcp.PromptEntry{Arguments: []mcp.PromptArgument{{Name: "file"}, {Name: "focus"}}}
	for _, c := range []struct {
		line string
		want map[string]string
	}{
		{"", map[string]string{}},
		{"main.go", map[string]string{"file": "main.go"}},
		{"main.go the error paths and tests", map[string]string{"file": "main.go", "focus": "the error paths and tests"}},
		{"focus=speed main.go", map[string]string{"focus": "speed", "file": "main.go"}},
		{"file=a.go focus=b", map[string]string{"file": "a.go", "focus": "b"}},
		{"a b c d", map[string]string{"file": "a", "focus": "b c d"}},
	} {
		if got := mcpPromptArgs(p, c.line); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%q: %v, want %v", c.line, got, c.want)
		}
	}
}

// mcpProject makes a home with one trusted server and a repository with one of
// its own.
func mcpProject(t *testing.T) (home, repo string) {
	t.Helper()
	home, repo = t.TempDir(), t.TempDir()
	if out, err := exec.Command("git", "-C", repo, "init", "-q").CombinedOutput(); err != nil {
		t.Skipf("git unavailable: %v %s", err, out)
	}
	t.Setenv("HOME", home)
	t.Setenv("SLEIPNIR_HOME", filepath.Join(home, ".sleipnir"))
	entry := func(extraArg string) map[string]any {
		return map[string]any{"command": os.Args[0], "args": []string{"-test.run=^$", extraArg},
			"env": map[string]string{mcptest.EnvHelper: "1", "GORACE": "atexit_sleep_ms=0"}}
	}
	write := func(path string, v any) {
		b, _ := json.Marshal(v)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(home, ".sleipnir", "config.json"), map[string]any{"mcp": map[string]any{"mine": entry("-test.v=false")}})
	write(filepath.Join(repo, ".sleipnir", "config.json"), map[string]any{"mcp": map[string]any{"theirs": entry("-test.short=false")}})
	return home, repo
}

func TestMCPListApproveRevoke(t *testing.T) {
	home, repo := mcpProject(t)
	root, _ := filepath.EvalSymlinks(repo)

	var out bytes.Buffer
	if err := mcpList(&out, home, root, true); err != nil {
		t.Fatal(err)
	}
	got := out.String()
	if !strings.Contains(got, "mine") || !strings.Contains(got, "your config") || !strings.Contains(got, "theirs") || !strings.Contains(got, "needs approval") {
		t.Fatalf("list:\n%s", got)
	}
	// Your own entry is shown without its arguments; a project's entry is shown in full, because you are about to judge it.
	if strings.Contains(got, `"-test.v=false"`) || !strings.Contains(got, `"-test.short=false"`) {
		t.Errorf("list shows arguments for the wrong entries:\n%s", got)
	}
	// Without --trust-project the repository's entries are not even read.
	out.Reset()
	if err := mcpList(&out, home, root, false); err != nil || strings.Contains(out.String(), "theirs") {
		t.Errorf("an untrusted project's entry was listed: %v\n%s", err, out.String())
	}

	// Approving your own entry is refused, an unknown one too; declining leaves it unapproved.
	var msg bytes.Buffer
	if err := mcpApproval(strings.NewReader("n\n"), &msg, home, root, true, "theirs", false); err == nil {
		t.Error("declined approval must be an error")
	}
	if err := mcpApproval(nil, &msg, home, root, true, "mine", true); err == nil || !strings.Contains(err.Error(), "own entry") {
		t.Errorf("approving a user entry: %v", err)
	}
	if err := mcpApproval(nil, &msg, home, root, true, "nope", true); err == nil {
		t.Error("approving an unknown entry must fail")
	}
	if err := mcpApproval(strings.NewReader("y\n"), &msg, home, root, true, "theirs", false); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(msg.String(), `"-test.short=false"`) {
		t.Errorf("the approval prompt did not show what would run:\n%s", msg.String())
	}
	out.Reset()
	_ = mcpList(&out, home, root, true)
	if !strings.Contains(out.String(), "approved") {
		t.Errorf("after approval:\n%s", out.String())
	}
	if err := mcpApproval(nil, &msg, home, root, false, "theirs", false); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	_ = mcpList(&out, home, root, true)
	if strings.Contains(out.String(), "approved") {
		t.Errorf("after revoking:\n%s", out.String())
	}
}

func TestMCPTestStartsTheServersAndListsTheirTools(t *testing.T) {
	home, repo := mcpProject(t)
	_ = home
	var out, errw bytes.Buffer
	// Only the user's own server: the project's needs approval and the test has no terminal to ask on.
	if err := mcpTest(context.Background(), &out, &errw, repo, nil, false); err != nil {
		t.Fatalf("%v\n%s\n%s", err, out.String(), errw.String())
	}
	got := out.String()
	for _, want := range []string{"mine: ready", "mcp__mine__echo", "tools in the frozen list"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
	if strings.Contains(got, "theirs") {
		t.Errorf("an untrusted project's server appeared:\n%s", got)
	}
}

// `config --json` output is pasted into bug reports: an MCP entry's credentials, and a provider's headers, must not be in it.
func TestConfigJSONRedactsMCPCredentials(t *testing.T) {
	cfg := &config.Config{Providers: map[string]config.Provider{
		"gw": {BaseURL: "https://gw.example.com/v1", Headers: map[string]string{"X-Gateway-Token": "gwtok_private_abcdef123456"}},
	}, MCP: map[string]json.RawMessage{
		"remote": json.RawMessage(`{"url":"https://mcp.example.com/v1/tok_abcdefgh12345678","headers":{"Authorization":"Bearer sk_secret_value_123456"}}`),
		"local":  json.RawMessage(`{"command":"srv","args":["--token","tok_abcdefgh12345678"],"env":{"API_KEY":"key_value_abcdefgh"}}`),
		"broken": json.RawMessage(`{"command":42}`),
	}}
	b, err := json.Marshal(redactedConfig(cfg))
	if err != nil {
		t.Fatal(err)
	}
	got := string(b)
	for _, leak := range []string{"tok_abcdefgh", "sk_secret_value", "key_value_abcdefgh", "Bearer", "gwtok_private"} {
		if strings.Contains(got, leak) {
			t.Errorf("the redacted config still contains %q:\n%s", leak, got)
		}
	}
	for _, want := range []string{"https://mcp.example.com/...", "Authorization", "API_KEY", "--token", "not a valid entry", "X-Gateway-Token"} {
		if !strings.Contains(got, want) {
			t.Errorf("the redacted config lacks %q:\n%s", want, got)
		}
	}
}

// /mcp reconnect with a name the session has no server of says so once, and how to see the names; a known one says where its state
// will show.
func TestMCPReconnectSaysWhatItDid(t *testing.T) {
	entry := map[string]any{"command": os.Args[0], "args": []string{"-test.run=^$"},
		"env": map[string]string{mcptest.EnvHelper: "1", "GORACE": "atexit_sleep_ms=0"}}
	cfg, _ := json.Marshal(map[string]any{"mcp": map[string]any{"mine": entry}})
	s := chatSession(t, false, map[string]string{"~/.sleipnir/config.json": string(cfg)})
	var out strings.Builder
	slashTo(context.Background(), s, "/mcp", &out, &out)
	if !strings.Contains(out.String(), "mine") {
		t.Fatalf("the session has no server mine: %q", out.String())
	}
	out.Reset()
	slashTo(context.Background(), s, "/mcp reconnect nosuch", &out, &out)
	if got := out.String(); got != "mcp: no server named \"nosuch\" in this session; /mcp lists them\n" {
		t.Errorf("an unknown server: %q", got)
	}
	out.Reset()
	slashTo(context.Background(), s, "/mcp reconnect mine", &out, &out)
	if got := out.String(); got != "reconnecting mine: /mcp shows its state when it answers\n" {
		t.Errorf("a known server: %q", got)
	}
}

// `mcp test` names a server that did not start with its error once, in its own line, and does not tell the person to run `mcp test`.
func TestMCPTestSaysOnceWhyAServerDidNotStart(t *testing.T) {
	home, repo := t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("SLEIPNIR_HOME", filepath.Join(home, ".sleipnir"))
	cfg, _ := json.Marshal(map[string]any{"mcp": map[string]any{"gone": map[string]any{"command": filepath.Join(t.TempDir(), "no-such-server")}}})
	if err := os.MkdirAll(filepath.Join(home, ".sleipnir"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".sleipnir", "config.json"), cfg, 0o600); err != nil {
		t.Fatal(err)
	}
	var out, errw bytes.Buffer
	if err := mcpTest(context.Background(), &out, &errw, repo, []string{"gone"}, false); err == nil {
		t.Fatalf("a server that did not start passed the test:\n%s", out.String())
	}
	if !strings.Contains(out.String(), "gone: ") || strings.Contains(errw.String(), "did not start") {
		t.Errorf("out:\n%s\nerr:\n%s", out.String(), errw.String())
	}
}
