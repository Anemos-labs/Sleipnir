package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/anemos-labs/sleipnir/internal/events"
	"github.com/anemos-labs/sleipnir/internal/perm"
	"github.com/anemos-labs/sleipnir/internal/provider/mock"
	"github.com/anemos-labs/sleipnir/internal/session"
	"github.com/anemos-labs/sleipnir/internal/web"
	"github.com/anemos-labs/sleipnir/internal/web/wire"
)

// A person's message carries its point in the log; from the second one, plan names no checkpoint (no file changed) and a
// conversation to resume, conversation starts the tab again on a copy of the log up to it, and fork opens another tab on one.
func TestRewindAndForkFromAMessage(t *testing.T) {
	project := webWorld(t)
	_, base := newWebModel(t, sayScript("noted"))
	r := newWebRig(t, soloDefaults(project), base)
	tab := r.ready("")
	turns := 0
	point := func(text string) uint64 {
		t.Helper()
		r.json("POST", "/api/sessions/"+tab.ID+"/messages", wire.MessageRequest{Text: text}, 200, nil)
		e := r.waitEv(tab.ID, "say", map[string]any{"who": "you", "text": text})
		turns++
		r.waitEvN(turns, tab.ID, "turn", map[string]any{"s": "end"})
		p, _ := e["point"].(float64)
		if p <= 0 {
			t.Fatalf("the message %q has no point: %v", text, e)
		}
		return uint64(p)
	}
	p1, p2 := point("first message"), point("second message")
	if p2 <= p1 {
		t.Fatalf("points %d, %d", p1, p2)
	}
	gen := r.h.tab(tab.ID).Summary().Gen
	sid := r.h.tab(tab.ID).session().ID

	var plan wire.RewindPlan
	r.json("POST", "/api/sessions/"+tab.ID+"/rewind", wire.RewindRequest{Point: p2, Gen: gen, What: "plan"}, 200, &plan)
	if plan.Fresh {
		t.Errorf("the conversation before the second message is not empty: %+v", plan)
	}
	r.json("POST", "/api/sessions/"+tab.ID+"/rewind", wire.RewindRequest{Point: p1, Gen: gen, What: "plan"}, 200, &plan)
	if !plan.Fresh {
		t.Errorf("the conversation before the first message is empty: %+v", plan)
	}
	if code, _ := r.do("POST", "/api/sessions/"+tab.ID+"/rewind", wire.RewindRequest{Point: p2, Gen: gen + 1, What: "plan"}); code != 409 {
		t.Errorf("a point of another generation = %d", code)
	}
	if code, _ := r.do("POST", "/api/sessions/"+tab.ID+"/rewind", wire.RewindRequest{Point: 1 << 40, Gen: gen, What: "plan"}); code != 404 {
		t.Errorf("a point past the log = %d", code)
	}

	// fork: a new tab on the conversation before the second message; this one runs on
	var forked struct {
		Tab   wire.TabSummary `json:"tab"`
		Fresh bool            `json:"fresh"`
	}
	r.json("POST", "/api/sessions/"+tab.ID+"/rewind", wire.RewindRequest{Point: p2, Gen: gen, What: "fork"}, 200, &forked)
	if forked.Tab.ID == "" || forked.Tab.ID == tab.ID || forked.Fresh {
		t.Fatalf("fork = %+v", forked)
	}
	fsid := r.waitForSID(forked.Tab.ID, 1)
	origin := r.waitEv(forked.Tab.ID, "say", map[string]any{"who": "sys", "origin": true,
		"text": "A fork of project, from just before “second message”. The folder is the same one, and project runs on."})
	// what the copy of the log had spent is said with it, so that the page counts it once: in the session that spent it
	if spent := session.Summarize(filepath.Join(r.h.tab(forked.Tab.ID).session().Dir, "events.jsonl")).CostUSD; spent <= 0 || origin["carried"] != spent {
		t.Errorf("the fork's origin carries %v, want what its log had spent before it (%v), which is more than nothing", origin["carried"], spent)
	}
	if origin["carriedFrom"] != sid { // a page counts the carried part in the source only while a session it shows runs that log
		t.Errorf("the fork's origin says it carried from %v, want %s", origin["carriedFrom"], sid)
	}
	if fsid == sid {
		t.Error("the fork runs on the same session")
	}
	if got := inputsOf(t, r.h.tab(forked.Tab.ID).session().Dir); strings.Join(got, "|") != "first message" {
		t.Errorf("the fork's log holds the messages %q", got)
	}
	if r.h.tab(tab.ID).session().ID != sid {
		t.Error("the tab forked from changed its session")
	}

	// a fork from before the first message has nothing to show but what it is a fork of
	r.json("POST", "/api/sessions/"+tab.ID+"/rewind", wire.RewindRequest{Point: p1, Gen: gen, What: "fork"}, 200, &forked)
	r.waitEv(forked.Tab.ID, "say", map[string]any{"who": "sys", "origin": true,
		"text": "A fork of project, from just before “first message”. That was its first message, so this conversation starts empty. The folder is the same one, and project runs on."})

	// point 0 forks the whole session: every message so far, said as such; it names no message for anything but a fork
	r.json("POST", "/api/sessions/"+tab.ID+"/rewind", wire.RewindRequest{Point: 0, Gen: gen, What: "fork"}, 200, &forked)
	if forked.Tab.ID == "" || forked.Tab.ID == tab.ID || forked.Fresh {
		t.Fatalf("fork of the whole session = %+v", forked)
	}
	r.waitForSID(forked.Tab.ID, 1)
	r.waitEv(forked.Tab.ID, "say", map[string]any{"who": "sys", "origin": true,
		"text": "A fork of project, with its whole conversation. The folder is the same one, and project runs on."})
	if got := inputsOf(t, r.h.tab(forked.Tab.ID).session().Dir); strings.Join(got, "|") != "first message|second message" {
		t.Errorf("the whole-session fork's log holds the messages %q", got)
	}
	for _, what := range []string{"plan", "conversation"} {
		if code, _ := r.do("POST", "/api/sessions/"+tab.ID+"/rewind", wire.RewindRequest{Point: 0, Gen: gen, What: what}); code != 404 {
			t.Errorf("%s at point 0 = %d, want 404", what, code)
		}
	}

	// conversation: the tab starts again on the conversation before the second message
	r.json("POST", "/api/sessions/"+tab.ID+"/rewind", wire.RewindRequest{Point: p2, Gen: gen, What: "conversation"}, 200, nil)
	nsid := r.waitForSID(tab.ID, gen+1)
	if nsid == sid {
		t.Error("the rewound tab runs on the session it left")
	}
	// its origin says which session it goes on from: a fork of that session still has its source on the page
	r.waitEv(tab.ID, "say", map[string]any{"who": "sys", "origin": true, "continues": sid})
	if got := inputsOf(t, r.h.tab(tab.ID).session().Dir); strings.Join(got, "|") != "first message" {
		t.Errorf("the rewound log holds the messages %q", got)
	}
	if _, err := os.Stat(filepath.Join(os.Getenv("SLEIPNIR_HOME"), "sessions", sid, "events.jsonl")); err != nil {
		t.Errorf("the session left is not kept: %v", err)
	}
	if m, err := session.LoadMeta(r.h.tab(tab.ID).session().Dir); err != nil || m.Name != r.h.tab(tab.ID).Summary().Name {
		t.Errorf("the session the tab goes on in is named %q (%v), not as the tab", m.Name, err)
	}
}

// inputsOf lists the texts of the person's messages in the log of the session in dir.
func inputsOf(t *testing.T, dir string) []string {
	t.Helper()
	var out []string
	_ = events.Scan(filepath.Join(dir, "events.jsonl"), func(e events.Event) error {
		if e.Type == events.TypeUserInput && e.Agent == "main" {
			s := string(e.Data)
			if i := strings.Index(s, `"text":"`); i >= 0 {
				s = s[i+8:]
				out = append(out, s[:strings.Index(s, `"`)])
			}
		}
		return nil
	})
	return out
}

// A rewind of the code to before a message removes the files created after it: those a tool wrote, and those a shell command made,
// also when a shell command changed them after the tool's write. The plan refuses none of them, and the restore deletes them with a
// safety checkpoint first.
func TestRewindCodeRemovesFilesCreatedAfterTheMessage(t *testing.T) {
	project := webWorld(t)
	_, base := newWebModel(t, func(c *mock.Call) mock.Reply {
		if strings.Contains(c.System, "You judge whether") {
			return mock.Reply{Text: `{"verdict":"done","reason":"it is done","left":[]}`}
		}
		if !strings.Contains(c.LastUser(), "make the files") {
			return mock.Reply{Text: "noted"}
		}
		n := 0
		for _, m := range c.Messages {
			if m.Role == "tool" {
				n++
			}
		}
		switch n {
		case 0:
			return mock.Reply{ToolCalls: []mock.ToolCall{{ID: "w1", Name: "write", Args: `{"path":"app/main.txt","content":"one\n"}`}}}
		case 1:
			return mock.Reply{ToolCalls: []mock.ToolCall{{ID: "b1", Name: "bash", Args: `{"command":"echo two >> app/main.txt && echo made > made.txt"}`}}}
		}
		return mock.Reply{Text: "made"}
	})
	d := soloDefaults(project)
	d.Mode = "bypass"
	r := newWebRig(t, d, base)
	tab := r.ready("")
	turns := 0
	point := func(text string) uint64 {
		t.Helper()
		r.json("POST", "/api/sessions/"+tab.ID+"/messages", wire.MessageRequest{Text: text}, 200, nil)
		e := r.waitEv(tab.ID, "say", map[string]any{"who": "you", "text": text})
		turns++
		r.waitEvN(turns, tab.ID, "turn", map[string]any{"s": "end"})
		p, _ := e["point"].(float64)
		return uint64(p)
	}
	point("hello")
	p2 := point("make the files")
	r.waitEv(tab.ID, "say", map[string]any{"who": "main", "text": "made"})
	for _, f := range []string{"app/main.txt", "made.txt"} {
		if _, err := os.Stat(filepath.Join(project, f)); err != nil {
			t.Fatalf("the turn did not make %s: %v", f, err)
		}
	}
	gen := r.h.tab(tab.ID).Summary().Gen
	var plan wire.RewindPlan
	r.json("POST", "/api/sessions/"+tab.ID+"/rewind", wire.RewindRequest{Point: p2, Gen: gen, What: "plan"}, 200, &plan)
	if plan.Ckpt == "" {
		t.Fatalf("the plan names no checkpoint: %+v", plan)
	}
	var pre wire.RestorePlan
	r.json("POST", "/api/sessions/"+tab.ID+"/ws/restore", wire.RestoreRequest{ID: plan.Ckpt, DryRun: true}, 200, &pre)
	for _, f := range pre.Files {
		if f.Outcome == "conflict" || f.Outcome == "unrestorable" {
			t.Errorf("%s is refused: %s %s", f.Path, f.Outcome, f.Reason)
		}
		if f.Path == "made.txt" && (f.Action != "delete" || f.Removed != 1) {
			t.Errorf("the file the command made: %+v", f)
		}
	}
	for deadline := time.Now().Add(10 * time.Second); r.h.tab(tab.ID).busy(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the turn does not end")
		}
	}
	r.json("POST", "/api/sessions/"+tab.ID+"/ws/restore", wire.RestoreRequest{ID: plan.Ckpt, Scope: pre.Scope}, 200, nil, web.ConfirmHeader, r.confirmFor(pre.Scope))
	for _, f := range []string{"app/main.txt", "made.txt", "app"} {
		if _, err := os.Stat(filepath.Join(project, f)); !os.IsNotExist(err) {
			t.Errorf("%s is still there after the rewind: %v", f, err)
		}
	}
	// the safety checkpoint holds them: undoing the restore brings them back
	r.json("POST", "/api/sessions/"+tab.ID+"/ws/restore/undo", nil, 200, nil, web.ConfirmHeader, r.confirmFor("restore.undo:"+tab.ID))
	if b, err := os.ReadFile(filepath.Join(project, "made.txt")); err != nil || string(b) != "made\n" {
		t.Errorf("made.txt after the undo = %q, %v", b, err)
	}

	// the terminal's /rewind counts the same messages, and goes back the same way
	h := &sessionHost{s: r.h.tab(tab.ID).session()}
	var out strings.Builder
	if got := rewindPoints(h.s)(); len(got) < 2 || got[0].Text != "2" || got[0].Detail != "before “make the files”" {
		t.Errorf("the menu of /rewind: %+v", got)
	}
	if res := h.rewind([]string{"2"}, &out); res.Restart != nil || !strings.Contains(out.String(), "/rewind 2 both | conversation | code") {
		t.Errorf("/rewind 2 says what to choose: %q", out.String())
	}
	if res := h.rewind([]string{"2", "both"}, &out); res.Restart != nil || !strings.Contains(out.String(), "remove  made.txt") {
		t.Errorf("/rewind 2 both shows its plan first: %+v %s", res, out.String())
	}
	if _, err := os.Stat(filepath.Join(project, "made.txt")); err != nil {
		t.Errorf("the plan removed a file: %v", err)
	}
	res := h.rewind([]string{"yes"}, &out)
	if len(res.Restart) < 2 || !strings.Contains(strings.Join(res.Restart, " "), "--resume ") || strings.Contains(strings.Join(res.Restart, " "), "--resume "+h.s.ID) {
		t.Errorf("/rewind 2 both restarts with %q:\n%s", res.Restart, out.String())
	}
	for _, f := range []string{"app/main.txt", "made.txt"} {
		if _, err := os.Stat(filepath.Join(project, f)); !os.IsNotExist(err) {
			t.Errorf("%s is still there after /rewind 2 both: %v\n%s", f, err, out.String())
		}
	}
}

// rewindRig is a tab whose agent writes the files a message names ("@make a.txt b.txt"), with the files there are and the terminal's
// /rewind on its session.
type rewindRig struct {
	*webRig
	t       *testing.T
	project string
	tab     string
}

// newRewindRig starts a rewindRig.
func newRewindRig(t *testing.T) *rewindRig {
	t.Helper()
	project := webWorld(t)
	_, base := newWebModel(t, func(c *mock.Call) mock.Reply {
		if strings.Contains(c.System, "You judge whether") {
			return mock.Reply{Text: `{"verdict":"done","reason":"it is done","left":[]}`}
		}
		_, names, ok := strings.Cut(c.LastUser(), "@make ")
		for i := len(c.Messages) - 1; i >= 0 && c.Messages[i].Role != "user"; i-- {
			ok = ok && c.Messages[i].Role != "tool"
		}
		if !ok {
			return mock.Reply{Text: "ok"}
		}
		var calls []mock.ToolCall
		for _, n := range strings.Fields(strings.SplitN(names, "\n", 2)[0]) {
			calls = append(calls, mock.ToolCall{ID: "w" + n, Name: "write", Args: `{"path":"` + n + `","content":"made\n"}`})
		}
		return mock.Reply{ToolCalls: calls}
	})
	d := soloDefaults(project)
	d.Mode = "bypass"
	r := newWebRig(t, d, base)
	return &rewindRig{webRig: r, t: t, project: project, tab: r.ready("").ID}
}

// idle waits until the tab takes a message.
func (r *rewindRig) idle() {
	r.t.Helper()
	for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		tab := r.h.tab(r.tab)
		tab.mu.Lock()
		starting := tab.starting || tab.restarting || tab.s == nil
		tab.mu.Unlock()
		if !starting && !tab.busy() {
			return
		}
		if time.Now().After(deadline) {
			r.t.Fatal("the tab stays busy")
		}
	}
}

// say sends a message, waits for its turn to end and returns its point.
func (r *rewindRig) say(text string) uint64 {
	r.t.Helper()
	r.idle()
	r.json("POST", "/api/sessions/"+r.tab+"/messages", wire.MessageRequest{Text: text}, 200, nil)
	e := r.waitEv(r.tab, "say", map[string]any{"who": "you", "text": text})
	r.waitEv(r.tab, "turn", map[string]any{"s": "end"})
	r.idle()
	p, _ := e["point"].(float64)
	return uint64(p)
}

// conversation rewinds the conversation to before point.
func (r *rewindRig) conversation(point uint64) {
	r.t.Helper()
	gen := r.h.tab(r.tab).Summary().Gen
	r.json("POST", "/api/sessions/"+r.tab+"/rewind", wire.RewindRequest{Point: point, Gen: gen, What: "conversation"}, 200, nil)
	r.waitForSID(r.tab, gen+1)
	r.idle()
}

// files lists the project's text files.
func (r *rewindRig) files() string {
	m, _ := filepath.Glob(filepath.Join(r.project, "*.txt"))
	for i := range m {
		m[i] = filepath.Base(m[i])
	}
	return strings.Join(m, " ")
}

// terminal runs /rewind lines as the terminal's chat does on the tab's session.
func (r *rewindRig) terminal(lines ...string) string {
	h := &sessionHost{s: r.h.tab(r.tab).session()}
	var out strings.Builder
	for _, l := range lines {
		h.rewind(strings.Fields(l), &out)
	}
	return out.String()
}

// The files of a message are its own, however many the message before it wrote (their last record is logged after its turn).
func TestRewindCodeLeavesTheMessageBefore(t *testing.T) {
	r := newRewindRig(t)
	var many []string
	for i := range 17 {
		many = append(many, "m"+itoaInt(i+10)+".txt")
	}
	r.say("@make " + strings.Join(many, " "))
	r.say("@make b.txt")
	out := r.terminal("2 code", "yes")
	if got := r.files(); got != strings.Join(many, " ") {
		t.Errorf("after /rewind 2 code: %q\n%s", got, out)
	}
	if out := r.terminal("undo"); !strings.Contains(r.files(), "b.txt") {
		t.Errorf("/rewind undo: %q\n%s", r.files(), out)
	}
}

// After a rewind of the conversation the code still goes back to before the messages that are left, files written after the point included.
func TestRewindCodeAfterAConversationRewind(t *testing.T) {
	r := newRewindRig(t)
	r.say("@make a.txt")
	r.say("@make b.txt")
	r.conversation(r.say("@make c.txt"))
	r.say("@make d.txt")
	out := r.terminal("2 code", "yes")
	if got := r.files(); got != "a.txt" {
		t.Errorf("after /rewind 2 code: %q, want a.txt\n%s", got, out)
	}
}

// A restore of the code can be undone after the conversation went back too, also to before the first message.
func TestRewindOfBothCanBeUndone(t *testing.T) {
	for _, first := range []bool{true, false} {
		r := newRewindRig(t)
		if !first {
			r.say("hello")
		}
		p := r.say("@make a.txt")
		path := "/api/sessions/" + r.tab
		var plan wire.RewindPlan
		r.json("POST", path+"/rewind", wire.RewindRequest{Point: p, What: "plan"}, 200, &plan)
		var pre wire.RestorePlan
		r.json("POST", path+"/ws/restore", wire.RestoreRequest{ID: plan.Ckpt, DryRun: true}, 200, &pre)
		r.json("POST", path+"/ws/restore", wire.RestoreRequest{ID: plan.Ckpt, Scope: pre.Scope}, 200, nil, web.ConfirmHeader, r.confirmFor(pre.Scope))
		r.conversation(p)
		if n := len(inputsOf(t, r.h.tab(r.tab).session().Dir)); r.files() != "" || first && n != 0 {
			t.Fatalf("first %v: files %q, %d messages", first, r.files(), n)
		}
		r.json("POST", path+"/ws/restore/undo", nil, 200, nil, web.ConfirmHeader, r.confirmFor("restore.undo:"+r.tab))
		if r.files() != "a.txt" {
			t.Errorf("first %v: the undo left %q", first, r.files())
		}
		r.stop()
	}
}

// A fork has the permissions of now, from any message: an allow rule taken back stays away, and a deny rule added later holds.
func TestForkTakesThePermissionsOfNow(t *testing.T) {
	r := newRewindRig(t)
	s := r.h.tab(r.tab).session()
	if err := s.AllowForSession("Bash(rm:*)"); err != nil {
		t.Fatal(err)
	}
	points := []uint64{r.say("hello"), r.say("again")}
	s.Perm.RemoveRule("Bash(rm:*)")
	deny, err := perm.ParseRule(perm.Deny, "Bash(git push:*)")
	if err != nil {
		t.Fatal(err)
	}
	s.Perm.AddRule(perm.ScopeSession, deny)
	for _, p := range points {
		var f struct {
			Tab wire.TabSummary `json:"tab"`
		}
		r.json("POST", "/api/sessions/"+r.tab+"/rewind", wire.RewindRequest{Point: p, What: "fork"}, 200, &f)
		r.waitForSID(f.Tab.ID, 1)
		got := r.h.tab(f.Tab.ID).session().Perm
		if len(got.Granted()) != 0 || len(got.Added(perm.Deny)) != 1 {
			t.Errorf("a fork at %d allows %q and denies %q", p, got.Granted(), got.Added(perm.Deny))
		}
	}
}
