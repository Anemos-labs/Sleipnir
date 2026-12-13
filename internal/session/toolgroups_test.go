package session_test

import (
	"context"
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/anemos-labs/sleipnir/internal/config"
	"github.com/anemos-labs/sleipnir/internal/events"
	"github.com/anemos-labs/sleipnir/internal/provider/mock"
	"github.com/anemos-labs/sleipnir/internal/session"
	"github.com/anemos-labs/sleipnir/internal/tools"
)

// The default tool list is the small set: the file tools, the shell, the coordination the prompt assumes, and the tools
// catalog. The specialised tools (the web, the deep harnesses, the sleipnir tool) are held aside and load on demand.
func TestDefaultToolListIsSmallAndGroupsLoadOnDemand(t *testing.T) {
	repo := newRepo(t)
	client, model := startMock(t, func(c *mock.Call) mock.Reply { return mock.Reply{Text: "ok"} })
	o := opts(t, repo, client, model)
	o.NoWeb = false
	cfg := config.Defaults()
	cfg.Tools.Groups.Load = nil
	cfg.Tools.Groups.Off = nil
	cfg.Plugins.Enabled = map[string]bool{"web": true, "research": true, "scan": true, "pentest": true}
	o.Config = cfg
	s, err := session.New(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	names := specNames(s)
	for _, want := range []string{"read", "write", "edit", "apply_patch", "glob", "grep", "ls", "bash", "bash_output", "bash_kill", "agent", "recall", "plan", "memory", "skill", "tools", "compact"} {
		if !slices.Contains(names, want) {
			t.Errorf("the default list lacks %s: %v", want, names)
		}
	}
	for _, held := range []string{"web_fetch", "web_search", "browser", "research", "scan", "pentest", "sleipnir"} {
		if slices.Contains(names, held) {
			t.Errorf("%s is in the default list: %v", held, names)
		}
		if _, ok := s.Registry.Get(held); ok {
			t.Errorf("%s is in the registry before its group loads", held)
		}
	}
	// Loading a group puts its tools into the registry and the frozen list, and says so in the log.
	loaded, err := s.Load("deep")
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded) != 3 {
		t.Errorf("deep loaded %v, want research, scan and pentest", loaded)
	}
	for _, want := range loaded {
		if _, ok := s.Registry.Get(want); !ok {
			t.Errorf("%s is not in the registry after its group loaded", want)
		}
	}
	if !slices.Contains(specNames(s), "research") || !slices.Contains(specNames(s), "scan") || !slices.Contains(specNames(s), "pentest") {
		t.Errorf("the frozen list lacks the deep tools after the load: %v", specNames(s))
	}
	if !slices.Contains(s.Loaded(), "deep") {
		t.Errorf("Loaded() = %v, want deep", s.Loaded())
	}
	// A second load of the same group is refused, and an unknown group names itself.
	if _, err := s.Load("deep"); err == nil {
		t.Error("loading a group twice is not refused")
	}
	if _, err := s.Load("nope"); err == nil || !strings.Contains(err.Error(), "nope") {
		t.Errorf("unknown group: %v", err)
	}
	// The load is a declared event: a layer.commit of scope tools-sync naming the group, and the session's own tools-group
	// commit, which a resume reads back. The log commits in groups: flush it before reading the file.
	if err := s.Log.Flush(); err != nil {
		t.Fatal(err)
	}
	var found, recorded bool
	_ = events.Scan(filepath.Join(s.Dir, "events.jsonl"), func(e events.Event) error {
		if e.Type != events.TypeLayerCommit {
			return nil
		}
		var d struct{ Scope, Reason, Group string }
		if json.Unmarshal(e.Data, &d) == nil && d.Scope == "tools-sync" && strings.Contains(d.Reason, "deep") {
			found = true
		}
		if d.Scope == "tools-group" && d.Group == "deep" {
			recorded = true
		}
		return nil
	})
	if !found {
		t.Error("the load left no tools-sync layer.commit in the log")
	}
	if !recorded {
		t.Error("the load left no tools-group layer.commit in the log")
	}
}

// tools.groups.load puts a group's tools in the list from the first request; tools.groups.off keeps a group out of the
// session entirely.
func TestGroupPinsFromTheConfiguration(t *testing.T) {
	repo := newRepo(t)
	client, model := startMock(t, func(c *mock.Call) mock.Reply { return mock.Reply{Text: "ok"} })
	o := opts(t, repo, client, model)
	cfg := config.Defaults()
	cfg.Tools.Groups.Load = []string{"harness"}
	o.Config = cfg
	s, err := session.New(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if !slices.Contains(specNames(s), "sleipnir") {
		t.Errorf("the harness group did not load at start: %v", specNames(s))
	}

	o = opts(t, repo, client, model)
	cfg = config.Defaults()
	cfg.Tools.Groups.Off = []string{"harness", "deep", "web"}
	o.Config = cfg
	s2, err := session.New(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	for _, held := range []string{"sleipnir", "research", "scan", "pentest", "web_fetch", "browser"} {
		if slices.Contains(specNames(s2), held) {
			t.Errorf("%s is offered although its group is off: %v", held, specNames(s2))
		}
	}
	// The catalog tool's description lists no group: nothing is held to load.
	tl, ok := s2.Registry.Get("tools")
	if !ok {
		t.Fatal("the tools tool is gone with every group off")
	}
	if desc := tl.Spec().Description; !strings.Contains(desc, "No tool groups are held") {
		t.Errorf("the catalog lists a group although every group is off: %s", desc)
	}
}

// tools.groups.off entries are normalized the way Load normalizes them (lower-cased and trimmed), so an entry written in
// another case or with padding still turns its group off: the group is held when it is not off (Load loads it), and gone
// when it is (Load refuses it and the catalog names no group). Each form is proven on its own: a single entry per case, so
// a fix that only lower-cases or only trims cannot pass the test.
func TestGroupOffEntriesAreNormalized(t *testing.T) {
	for _, entry := range []struct{ name, off string }{{"another case", "Deep"}, {"padded", " deep "}} {
		t.Run(entry.name, func(t *testing.T) {
			repo := newRepo(t)
			client, model := startMock(t, func(c *mock.Call) mock.Reply { return mock.Reply{Text: "ok"} })
			o := opts(t, repo, client, model)
			cfg := config.Defaults()
			cfg.Tools.Groups.Load = nil
			cfg.Tools.Groups.Off = []string{entry.off}
			cfg.Plugins.Enabled = map[string]bool{"scan": true}
			o.Config = cfg
			s, err := session.New(context.Background(), o)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			if _, err := s.Load("deep"); err == nil {
				t.Errorf("the deep group loaded although it is off (entry %q)", entry.off)
			}
			if slices.Contains(specNames(s), "scan") {
				t.Errorf("scan is offered although the deep group is off (entry %q): %v", entry.off, specNames(s))
			}
			tl, ok := s.Registry.Get("tools")
			if !ok {
				t.Fatal("the tools tool is gone")
			}
			if desc := tl.Spec().Description; strings.Contains(desc, "deep") {
				t.Errorf("the catalog offers the deep group although it is off (entry %q): %s", entry.off, desc)
			}
		})
	}
}

// The tools tool loads a group through the session, as an agent would: the call returns what loaded, and the tool is in
// the registry afterwards.
func TestToolsToolLoadsAGroupThroughTheSession(t *testing.T) {
	repo := newRepo(t)
	client, model := startMock(t, func(c *mock.Call) mock.Reply { return mock.Reply{Text: "ok"} })
	s, err := session.New(context.Background(), opts(t, repo, client, model))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	tl, ok := s.Registry.Get("tools")
	if !ok {
		t.Fatalf("no tools tool: %v", specNames(s))
	}
	run := func(args map[string]any) *tools.Result {
		in, _ := json.Marshal(args)
		res, err := tl.Run(context.Background(), &tools.Call{
			Name: "tools", Input: in,
			Env: &tools.Env{Agent: "main", Role: "worker", Perm: s.Perm, Cwd: s.Cwd()},
		})
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	res := run(map[string]any{"action": "load", "group": "harness"})
	if res.IsError || !strings.Contains(res.Text, "loaded group harness") {
		t.Fatalf("load: %+v", res)
	}
	if _, ok := s.Registry.Get(session.HarnessToolName); !ok {
		t.Error("the sleipnir tool is not in the registry after the load")
	}
	// Listing shows it loaded.
	if res := run(map[string]any{"action": "list"}); !strings.Contains(res.Text, "harness (sleipnir)") || !strings.Contains(res.Text, "(loaded)") {
		t.Errorf("list: %s", res.Text)
	}
}

// A resumed session gets back the tool groups its earlier run loaded, before its agent is built: the tools of its first request
// are the same bytes as those of the last request before the restart, so the cached prefix and the tools the conversation was
// calling survive. A second resume finds them too, since the restoring load is recorded like any other.
func TestResumeRestoresTheLoadedToolGroups(t *testing.T) {
	repo := newRepo(t)
	dir := filepath.Join(t.TempDir(), "sessions", "20260101-000000-abcdef")
	var sent []string
	client, model := startMock(t, func(c *mock.Call) mock.Reply {
		sent = append(sent, string(c.Raw["tools"]))
		return mock.Reply{Text: "ok"}
	})
	open := func(resume bool) *session.Session {
		o := opts(t, repo, client, model)
		cfg := config.Defaults()
		cfg.Tools.Groups.Load = nil
		cfg.Tools.Groups.Off = nil
		o.Config = cfg
		if resume {
			o.Resume = dir
		} else {
			o.Dir = dir
		}
		s, err := session.New(context.Background(), o)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	s1 := open(false)
	if _, err := s1.Load("harness"); err != nil {
		t.Fatal(err)
	}
	if _, err := s1.Run(context.Background(), "first"); err != nil {
		t.Fatal(err)
	}
	if err := s1.Close(); err != nil {
		t.Fatal(err)
	}
	before := sent[len(sent)-1]
	if !strings.Contains(before, `"sleipnir"`) {
		t.Fatalf("the loaded group's tool was not sent before the restart: %s", before)
	}
	for round := 1; round <= 2; round++ {
		s := open(true)
		if !slices.Contains(s.Loaded(), "harness") {
			t.Fatalf("resume %d: Loaded() = %v, want harness", round, s.Loaded())
		}
		if _, err := s.Run(context.Background(), "again"); err != nil {
			t.Fatal(err)
		}
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
		if got := sent[len(sent)-1]; got != before {
			t.Fatalf("resume %d: the tools sent differ from before the restart:\n%s\n%s", round, before, got)
		}
	}
}
