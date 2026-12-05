package plugin

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A plugin's MCP servers are expanded as its hooks are: the plugin's directory, and each ${setting:NAME} with the person's value
// or the schema's default.
func TestMCPServersExpandsThePluginsSettings(t *testing.T) {
	dir := t.TempDir()
	doc := `{"mcpServers":{"api":{"command":"${SLEIPNIR_PLUGIN_ROOT}/srv","args":["--region","${setting:region}","--tier","${setting:tier}"]}}}`
	if err := os.WriteFile(filepath.Join(dir, "mcp.json"), []byte(doc), 0o644); err != nil {
		t.Fatal(err)
	}
	m := Manifest{Dir: dir, Config: &Schema{Type: "object", Properties: map[string]Field{
		"region": {Type: "string", Default: "eu"}, "tier": {Type: "string", Default: "free"}}}}
	servers, err := MCPServers(m, map[string]any{"tier": "pro"})
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Command string
		Args    []string
	}
	if err := json.Unmarshal(servers["api"], &got); err != nil {
		t.Fatal(err)
	}
	if got.Command != dir+"/srv" || strings.Join(got.Args, " ") != "--region eu --tier pro" {
		t.Errorf("the server: %+v", got)
	}
}
