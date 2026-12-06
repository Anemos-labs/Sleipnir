package session

import (
	"context"
	"testing"

	"github.com/anemos-labs/sleipnir/internal/config"
	"github.com/anemos-labs/sleipnir/internal/events"
	"github.com/anemos-labs/sleipnir/internal/plugin"
	"github.com/anemos-labs/sleipnir/internal/tree"
)

// frontierSession is a session of a configuration whose frontier help is on, given an explicit delegation policy, with the agents
// plugin on or off.
func frontierSession(t *testing.T, agentsOn bool) *Session {
	t.Helper()
	cfg := config.Defaults()
	cfg.Agents.Frontier = config.AgentFrontier{Enabled: true, Agents: []string{"acp:none"}, Access: tree.AccessRead, MaxCalls: 3, Guidance: "critic"}
	var in plugin.Input
	in.Add(plugin.Agents, agentsOn, plugin.LayerUser)
	set, _ := plugin.Resolve(plugin.Builtin(), in)
	log, err := events.Open(t.TempDir(), "s")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = log.Close() })
	return &Session{cfg: cfg, plugins: set, Log: log, opts: Options{Offline: true, Agents: &tree.Policy{MaxConcurrent: 2}}}
}

// An explicit delegation policy (the New session dialog's) keeps the frontier help of the person's file: only that file and the
// session's limits set it.
func TestAnExplicitAgentsPolicyKeepsTheConfiguredFrontierHelp(t *testing.T) {
	s := frontierSession(t, true)
	p := s.agentPolicy()
	if p.MaxConcurrent != 2 {
		t.Errorf("the explicit policy was not used: %+v", p)
	}
	f := p.Frontier
	if !f.On || f.Access != tree.AccessRead || f.MaxCalls != 3 || f.Guidance != "critic" || len(f.Agents) != 1 {
		t.Errorf("frontier help after an explicit policy: %+v", f)
	}
	s.opts.Agents = &tree.Policy{Frontier: tree.FrontierPolicy{On: true, Agents: []string{"acp:other"}}}
	s.cfg.Agents.Frontier = config.AgentFrontier{}
	if f := s.agentPolicy().Frontier; f.On {
		t.Errorf("an explicit policy turned frontier help on by itself: %+v", f)
	}
}

// With the agents plugin off no frontier agent is resolved (the registry is not even read, and nothing is said about the agents
// named): the session has no frontier help, whatever the file says. With the plugin on, the agent named is looked up.
func TestTheAgentsPluginOffLeavesNoFrontierHelp(t *testing.T) {
	s := frontierSession(t, false)
	before := s.Log.Seq()
	if f := s.frontierHelp(context.Background()); f.On() {
		t.Errorf("frontier help with the agents plugin off: %+v", f)
	}
	if n := s.Log.Seq() - before; n != 0 {
		t.Errorf("the frontier agents were looked up with the agents plugin off (%d events)", n)
	}
	on := frontierSession(t, true)
	before = on.Log.Seq()
	on.frontierHelp(context.Background())
	if on.Log.Seq() == before {
		t.Error("with the agents plugin on, the agent named was not looked up (no notice that the registry lacks it)")
	}
}
