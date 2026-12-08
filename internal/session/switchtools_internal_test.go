package session

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/anemos-labs/sleipnir/internal/agent"
	"github.com/anemos-labs/sleipnir/internal/config"
	"github.com/anemos-labs/sleipnir/internal/cost"
	"github.com/anemos-labs/sleipnir/internal/perm"
	"github.com/anemos-labs/sleipnir/internal/provider/mock"
	"github.com/anemos-labs/sleipnir/internal/provider/openaichat"
	"github.com/anemos-labs/sleipnir/internal/tree"
)

// switchRepo is a minimal git repository for a session's tests: a commit to scan or resume, nothing more.
func switchRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main\n\nfunc main() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"init", "-q"}, {"add", "-A"}, {"-c", "user.name=t", "-c", "user.email=t@t", "commit", "-qm", "x"}} {
		c := exec.Command("git", args...)
		c.Dir = dir
		if out, err := c.CombinedOutput(); err != nil {
			t.Skipf("git unavailable: %v %s", err, out)
		}
	}
	return dir
}

// switchSession is a session on a mock provider with the scan plugin on (so the deep group is held), configured for a
// second provider ("other") the switch can move to.
func switchSession(t *testing.T) *Session {
	t.Helper()
	prevRetryBase := agent.RetryBase
	agent.RetryBase = time.Millisecond
	t.Cleanup(func() { agent.RetryBase = prevRetryBase })
	// The endpoint override is cleared so an inherited OTHER_BASE_URL cannot make describe fail before the replacement is
	// built, which would leave the test waiting for a construction that never starts.
	t.Setenv("OTHER_BASE_URL", "")
	dir := switchRepo(t)
	srv := mock.New(mock.Config{}, func(c *mock.Call) mock.Reply { return mock.Reply{Text: "ok"} })
	ts := srv.Start()
	t.Cleanup(ts.Close)
	srv2 := mock.New(mock.Config{}, func(c *mock.Call) mock.Reply { return mock.Reply{Text: "ok"} })
	ts2 := srv2.Start()
	t.Cleanup(ts2.Close)
	prof := openaichat.DefaultProfile("mock", ts.URL)
	client := openaichat.New(openaichat.Config{Name: "mock", BaseURL: ts.URL, Profile: &prof, Options: openaichat.Options{SessionHeader: true, CacheKeyBody: true}})
	model := cost.Model{ID: "mock-1", ContextTokens: 1_000_000, MaxOutput: 4096, Cache: cost.OpenAICacheModel(),
		Price: cost.Price{InputPerM: 4, OutputPerM: 20, CacheReadPerM: 1, CacheWrite5mPerM: 4, CacheWrite1hPerM: 4}}
	o := Options{
		Cwd: dir, Root: dir, Home: t.TempDir(), Dir: t.TempDir(),
		Provider: client, ModelInfo: &model, Model: "mock-1",
		Mode: perm.ModeBypass, NoWeb: true, TrustProject: true, Offline: true,
		Agents: &tree.Policy{Review: tree.ReviewOff},
	}
	cfg := config.Defaults()
	cfg.Plugins.Enabled = map[string]bool{"scan": true}
	cfg.Providers = map[string]config.Provider{"other": {Dialect: config.DialectOpenAIChat, BaseURL: ts2.URL + "/v1"}}
	o.Config = cfg
	s, err := New(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

// stackHas reports whether the agent's frozen tool list carries a tool by name.
func stackHas(ag *agent.Agent, name string) bool {
	if ag == nil {
		return false
	}
	for _, sp := range ag.Stack().Tools {
		if sp.Name == name {
			return true
		}
	}
	return false
}

// /model builds the replacement with the session's tool list as it stands; a load that publishes a newer list while the
// replacement is being built (its list read, not yet published) must reach it through the reconciliation after the
// publication, or it runs on the older list and its agents work without the tool the group gives.
func TestSwitchModelTakesTheToolListAsItStands(t *testing.T) {
	s := switchSession(t)
	if stackHas(s.Agent, "scan") {
		t.Fatal("the scan tool is in the list before the deep group loads")
	}
	// The replacement is held just after it is built and before it is published: the window a load's publication falls into.
	constructed := make(chan struct{})
	release := make(chan struct{})
	var releaseOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(release) }) }
	// a failure before the release would otherwise leave the switch goroutine blocked on <-release
	t.Cleanup(unblock)
	orig := s.newSolo
	var once bool
	s.newSolo = func() (*agent.Agent, error) {
		ag, err := orig()
		if err == nil && !once {
			once = true
			close(constructed)
			<-release
		}
		return ag, err
	}
	errCh := make(chan error, 1)
	go func() { _, err := s.SwitchModel(context.Background(), "other/m2"); errCh <- err }()
	// construction, switch failure, or a hang guard: a switch that fails before the replacement is built must report, not hang
	select {
	case <-constructed:
	case err := <-errCh:
		t.Fatalf("the switch failed before the replacement was built: %v", err)
	case <-time.After(60 * time.Second):
		t.Fatal("the switch never built the replacement")
	}
	if _, err := s.Load("deep"); err != nil {
		t.Fatalf("the load during the switch failed: %v", err)
	}
	unblock()
	if err := <-errCh; err != nil {
		t.Fatalf("the switch failed: %v", err)
	}
	if !stackHas(s.Agent, "scan") {
		t.Error("the replacement agent runs on the older tool list: the load that published during the switch never reached it")
	}
}

// The control: a switch with no load in flight keeps the list the session stands on — the reconciliation must not rebase
// the replacement onto a list that was never published.
func TestSwitchModelWithoutALoadKeepsTheCurrentList(t *testing.T) {
	s := switchSession(t)
	constructed := make(chan struct{})
	release := make(chan struct{})
	var releaseOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(release) }) }
	t.Cleanup(unblock)
	orig := s.newSolo
	var once bool
	s.newSolo = func() (*agent.Agent, error) {
		ag, err := orig()
		if err == nil && !once {
			once = true
			close(constructed)
			<-release
		}
		return ag, err
	}
	errCh := make(chan error, 1)
	go func() { _, err := s.SwitchModel(context.Background(), "other/m2"); errCh <- err }()
	select {
	case <-constructed:
	case err := <-errCh:
		t.Fatalf("the switch failed before the replacement was built: %v", err)
	case <-time.After(60 * time.Second):
		t.Fatal("the switch never built the replacement")
	}
	unblock() // no load in between
	if err := <-errCh; err != nil {
		t.Fatalf("the switch failed: %v", err)
	}
	if stackHas(s.Agent, "scan") {
		t.Error("the replacement agent carries the scan tool although no group loaded: the reconciliation rebased the list")
	}
}
