package translate

import (
	"testing"
	"time"
)

// What a conversation is a fork of is in its log, so its history says it again after a restart.
func TestTheOriginOfAForkIsInItsHistory(t *testing.T) {
	b := newLog(t0)
	b.add(time.Second, "", "session.start", map[string]any{"model": "m1", "root": "/work"})
	b.add(time.Second, "", "web.action", map[string]any{"action": ActionOrigin, "detail": "A fork of project."})
	for _, logOnly := range []bool{true, false} {
		n := 0
		for _, e := range translateLog(t, b.evs, "/work", logOnly).decoded() {
			if e["origin"] == true && e["text"] == "A fork of project." {
				n++
			}
		}
		if want := map[bool]int{true: 1, false: 0}[logOnly]; n != want { // a live page was told when the session started
			t.Errorf("logOnly %v: %d lines, want %d", logOnly, n, want)
		}
	}
}

// A fork's origin carries what the log it copied had spent, so that a total over several sessions counts it once; a resume reads it
// back from the log.
func TestTheOriginOfAForkSaysWhatItCarried(t *testing.T) {
	b := newLog(t0)
	b.add(time.Second, "", "session.start", map[string]any{"model": "m1", "root": "/work"})
	b.add(time.Second, "", "web.action", map[string]any{"action": ActionOrigin, "detail": "A fork of project.", "carried": 0.42, "carried_list": 0.1, "carried_from": "s1"})
	for _, e := range translateLog(t, b.evs, "/work", true).decoded() {
		if e["origin"] == true {
			if e["carried"] != 0.42 || e["carriedList"] != 0.1 || e["carriedFrom"] != "s1" {
				t.Errorf("the origin line carries %v and %v from %v, want 0.42 and 0.1 from s1", e["carried"], e["carriedList"], e["carriedFrom"])
			}
			return
		}
	}
	t.Error("no origin line")
}

// An agent that waits for an answer is said to want what its question asks, in the words of the question's card: a write is not a
// command to run.
func TestAWaitingAgentWantsWhatItsQuestionAsks(t *testing.T) {
	for _, c := range []struct{ kind, tool, what, want string }{
		{"command", "bash", "go test ./...", "wants to run `go test ./...`"},
		{"edit", "write", "orders/list.go", "wants to write `orders/list.go`"},
		{"edit", "edit", "orders/list.go", "wants to edit `orders/list.go`"},
		{"edit", "apply_patch", "orders/list.go", "wants to apply a patch to `orders/list.go`"},
		{"web", "web_fetch", "https://example.com", "wants to fetch `https://example.com`"},
		{"web", "web_search", "go 1.26", "wants to search the web for `go 1.26`"},
		{"read", "read", "/etc/hosts", "wants to read `/etc/hosts`"},
		{"mcp", "mcp-server", "", "wants to start a tool server"},
	} {
		if got := wantsLine(c.kind, c.tool, c.what); got != c.want {
			t.Errorf("%s/%s: %q, want %q", c.kind, c.tool, got, c.want)
		}
	}
}
