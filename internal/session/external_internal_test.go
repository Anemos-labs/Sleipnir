package session

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/anemos-labs/sleipnir/internal/events"
	"github.com/anemos-labs/sleipnir/internal/tree"
)

// An external agent whose command is not installed is left out when the session starts, with what to install, as an agent of
// the registry that is not installed is; before, the spawn was accepted and the child failed when its program would not start.
func TestExternalAgentWithAMissingCommandIsLeftOut(t *testing.T) {
	dir := t.TempDir()
	log, err := events.Open(dir, "external")
	if err != nil {
		t.Fatal(err)
	}
	defer log.Close()
	s := &Session{Dir: dir, Log: log, opts: Options{Offline: true}}
	pol := s.resolveExternal(context.Background(), tree.Policy{Models: []tree.ModelRule{
		{Ref: "mock/m"},
		{Ref: "acp:gone", Command: "no-such-agent-program-here"},
		{Ref: "acp:nowhere", Command: filepath.Join(dir, "missing-agent")},
		{Ref: "acp:sh", Command: "sh"},
	}})
	var kept []string
	for _, r := range pol.Models {
		kept = append(kept, r.Ref)
	}
	if strings.Join(kept, " ") != "mock/m acp:sh" {
		t.Errorf("kept %v, want mock/m and acp:sh", kept)
	}
	if err := log.Flush(); err != nil {
		t.Fatal(err)
	}
	var notices []string
	_ = events.Scan(filepath.Join(dir, "events.jsonl"), func(e events.Event) error {
		if e.Type == "notice" {
			notices = append(notices, string(e.Data))
		}
		return nil
	})
	all := strings.Join(notices, "\n")
	for _, want := range []string{"agents: acp:gone is left out: its command no-such-agent-program-here is not installed (not on PATH)", "agents: acp:nowhere is left out: its command"} {
		if !strings.Contains(all, want) {
			t.Errorf("no notice %q in %s", want, all)
		}
	}
}
