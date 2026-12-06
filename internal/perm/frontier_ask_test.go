package perm

import (
	"encoding/json"
	"testing"
)

// A question to a frontier agent (internal/tree's frontier_ask) is network access: bypass and yolo let it through, plan mode refuses
// it, the other modes ask, and a rule decides it by name.
func TestAFrontierQuestionIsJudgedAsNetworkAccess(t *testing.T) {
	f := newFixture(t)
	in, _ := json.Marshal(map[string]string{"agent": "claude-acp", "access": "question", "question": "why"})
	req := Request{Agent: "a1", Tool: "frontier_ask", Summary: "ask", Input: in, Network: true}
	for mode, want := range map[Mode]string{ModeBypass: "allow", ModeYolo: "allow", ModePlan: "deny", ModeDefault: "ask", ModeAcceptEdits: "ask"} {
		if got := outcome(f.engine(t, Config{Mode: mode}).Check(bg, req)); got != want {
			t.Errorf("%s: %s, want %s", mode, got, want)
		}
	}
	if got := outcome(f.engine(t, Config{Mode: ModeDefault, Allow: []string{"frontier_ask"}}).Check(bg, req)); got != "allow" {
		t.Errorf("an allow rule: %s", got)
	}
	if got := outcome(f.engine(t, Config{Mode: ModeBypass, Deny: []string{"frontier_ask"}}).Check(bg, req)); got != "deny" {
		t.Errorf("a deny rule in bypass: %s", got)
	}
	// a child's role that denies it wins over a session that allows it
	e := f.engine(t, Config{Mode: ModeBypass, Allow: []string{"frontier_ask"}, Roles: map[string]RoleProfile{"auditor": {Deny: []string{"frontier_ask"}}}})
	child := req
	child.Role = "auditor"
	if got := outcome(e.Check(bg, child)); got != "deny" {
		t.Errorf("the auditor role denies it: %s", got)
	}
	if got := outcome(e.Check(bg, req)); got != "allow" {
		t.Errorf("the main agent under the session's allow rule: %s", got)
	}
}
