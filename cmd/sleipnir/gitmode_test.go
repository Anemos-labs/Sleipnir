package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/anemos-labs/sleipnir/internal/perm"
	"github.com/anemos-labs/sleipnir/internal/web/wire"
)

// A web session created in the local git mode runs in it whatever the configuration says, and so do its fork and its restart.
func TestWebSessionKeepsItsGitMode(t *testing.T) {
	project := webWorld(t)
	_, base := newWebModel(t, sayScript("noted"))
	base.Config.Permissions.Git = perm.GitHub
	r := newWebRig(t, soloDefaults(project), base)
	r.ready("")
	var made struct {
		Tab wire.TabSummary `json:"tab"`
	}
	r.json("POST", "/api/sessions", newSessionRequest{NewSessionRequest: wire.NewSessionRequest{Cwd: project, Mode: "accept-edits", Git: perm.GitLocal}}, 201, &made)
	id := made.Tab.ID
	r.waitForSID(id, 1)
	mode := func(tab, what string) {
		t.Helper()
		if got := r.h.tab(tab).session().Perm.GitMode(); got != perm.GitLocal {
			t.Errorf("%s runs in the git mode %s", what, got)
		}
	}
	mode(id, "the session")
	var point uint64
	for i, text := range []string{"first message", "second message"} {
		r.json("POST", "/api/sessions/"+id+"/messages", wire.MessageRequest{Text: text}, 200, nil)
		e := r.waitEv(id, "say", map[string]any{"who": "you", "text": text})
		r.waitEvN(i+1, id, "turn", map[string]any{"s": "end"})
		p, _ := e["point"].(float64)
		point = uint64(p)
	}
	var forked struct {
		Tab wire.TabSummary `json:"tab"`
	}
	gen := r.h.tab(id).Summary().Gen
	r.json("POST", "/api/sessions/"+id+"/rewind", wire.RewindRequest{Point: point, Gen: gen, What: "fork"}, 200, &forked)
	r.waitForSID(forked.Tab.ID, 1)
	mode(forked.Tab.ID, "the fork")
}

// chat --git decides the session's mode over the configuration's, and a resume without the flag is no looser.
func TestChatKeepsItsGitMode(t *testing.T) {
	m := startModel(t)
	m.on("@hello", say("hi there"))
	w := newWorld(t, m.url())
	w.writeUserConfig(map[string]any{
		"providers":   map[string]any{"mock": map[string]any{"base_url": m.url()}},
		"models":      map[string]any{"default": "mock/mock-1"},
		"permissions": map[string]any{"git": "github"},
	})
	last := func() string {
		dirs, _ := filepath.Glob(filepath.Join(w.state, "sessions", "*", "events.jsonl"))
		if len(dirs) != 1 {
			t.Fatalf("%d sessions", len(dirs))
		}
		b, _ := os.ReadFile(dirs[0])
		mode := ""
		for _, ln := range strings.Split(string(b), "\n") {
			if strings.Contains(ln, `"session.start"`) {
				_, rest, _ := strings.Cut(ln, `"git":"`)
				mode, _, _ = strings.Cut(rest, `"`)
			}
		}
		return mode
	}
	for _, args := range [][]string{{"chat", "--git", "local"}, {"chat", "--continue"}} {
		if r := w.run("@hello\n", args...); r.code != 0 {
			t.Fatalf("%v: exit %d\n%s", args, r.code, r.stderr)
		}
		if got := last(); got != perm.GitLocal {
			t.Errorf("%v ran in the git mode %q", args, got)
		}
	}
}
