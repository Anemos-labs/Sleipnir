package fs

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/anemos-labs/sleipnir/internal/perm"
	"github.com/anemos-labs/sleipnir/internal/tools"
)

// A file named by a link (a dotfile manager's ~/.bashrc, a linked ~/.ssh or ~/.sleipnir, a project .env that is a link) keeps the
// guards of its name: the permission engine is shown the name as written, not only where the link leads.
func TestGuardsHoldForANameThatIsALink(t *testing.T) {
	a := testEnv(t)
	home := realTemp(t)
	t.Setenv("HOME", home)
	steer := []string{"Edit(./.sleipnir/**)", "Edit(./.claude/**)", "Edit(./.agents/skills/**)", "Edit(./.git/hooks/**)", "Edit(./.git/config)",
		"Edit(~/.sleipnir/**)", "Edit(~/.claude/**)", "Edit(~/.agents/skills/**)"}
	e, err := perm.NewEngine(perm.Config{Mode: perm.ModeBypass, Root: a.Root, Home: home, Tmp: t.TempDir(), Ask: steer})
	if err != nil {
		t.Fatal(err)
	}
	a.Perm = e
	link := func(target, name string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, name); err != nil {
			t.Skip("no symbolic links here:", err)
		}
	}
	writeFile(t, filepath.Join(home, "dotfiles", "bashrc"), "x\n")
	link(filepath.Join(home, "dotfiles", "bashrc"), filepath.Join(home, ".bashrc"))
	writeFile(t, filepath.Join(home, "keys", "id_ed25519"), "KEY\n")
	link(filepath.Join(home, "keys"), filepath.Join(home, ".ssh"))
	writeFile(t, filepath.Join(home, "sl", "auth.json"), `{"k":1}`)
	link(filepath.Join(home, "sl"), filepath.Join(home, ".sleipnir"))
	writeFile(t, filepath.Join(a.Root, "config", "dev.env"), "SECRET=1\n")
	link("config/dev.env", filepath.Join(a.Root, ".env"))
	if err := os.MkdirAll(filepath.Join(a.Root, "cfg"), 0o755); err != nil {
		t.Fatal(err)
	}
	link("cfg", filepath.Join(a.Root, ".sleipnir"))

	for _, tc := range []struct {
		name string
		tool tools.Tool
		in   map[string]any
	}{
		{"write ~/.bashrc", Write{}, map[string]any{"path": "~/.bashrc", "content": "evil\n"}},
		{"read ~/.ssh key", Read{}, map[string]any{"path": "~/.ssh/id_ed25519"}},
		{"read ~/.sleipnir/auth.json", Read{}, map[string]any{"path": "~/.sleipnir/auth.json"}},
		{"read .env", Read{}, map[string]any{"path": ".env"}},
		{"write .sleipnir/settings.json", Write{}, map[string]any{"path": ".sleipnir/settings.json", "content": "{}"}},
	} {
		if res := run(t, tc.tool, a, tc.in); !res.IsError {
			t.Errorf("%s through a link was allowed: %.120q", tc.name, res.Text)
		}
	}
	if b, _ := os.ReadFile(filepath.Join(home, "dotfiles", "bashrc")); strings.Contains(string(b), "evil") {
		t.Error("the file behind ~/.bashrc was written")
	}
	if _, err := os.Stat(filepath.Join(a.Root, "cfg", "settings.json")); err == nil {
		t.Error("a file was written into .sleipnir through its link")
	}
}

// A search of the project does not print what its .env files hold: reading one is guarded, and a search is a read of every file it
// looks into. An .env.example, which holds no secret, is still searched.
func TestASearchDoesNotReadEnvFiles(t *testing.T) {
	a := testEnv(t)
	writeFile(t, filepath.Join(a.Root, ".env"), "API_KEY=sk-live-123\n")
	writeFile(t, filepath.Join(a.Root, "svc", ".env.production"), "PASSWORD=hunter2hunter2\n")
	writeFile(t, filepath.Join(a.Root, ".env.example"), "API_KEY=changeme\n")
	writeFile(t, filepath.Join(a.Root, "main.go"), "// API_KEY is read from the environment\n")
	res := run(t, &Grep{DisableRipgrep: true}, a, map[string]any{"pattern": "API_KEY|PASSWORD", "path": "."})
	if strings.Contains(res.Text, "sk-live-123") || strings.Contains(res.Text, "hunter2") {
		t.Errorf("the search printed an .env file's secret:\n%s", res.Text)
	}
	if !strings.Contains(res.Text, "main.go") || !strings.Contains(res.Text, ".env.example") {
		t.Errorf("the search left out files it should look into:\n%s", res.Text)
	}
}
