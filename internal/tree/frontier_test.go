package tree

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/anemos-labs/sleipnir/internal/acp"
	"github.com/anemos-labs/sleipnir/internal/perm"
)

// askAgent is the fake frontier agent of TREE_FAKE_ACP=ask: asked anything, it tries a read, a command and a file read through the
// client, and answers with where it ran, what it found there, what it was allowed and the first line of what it was sent.
type askAgent struct{ cwd string }

func (a *askAgent) NewSession(_ context.Context, r acp.NewSessionRequest) (string, error) {
	a.cwd = r.Cwd
	return "ask-1", nil
}

func (a *askAgent) Prompt(ctx context.Context, sid, text string, out *acp.AgentConn) (acp.PromptResponse, error) {
	try := func(kind string) string {
		c, err := out.RequestPermission(ctx, acp.RequestPermissionRequest{SessionID: sid, ToolCall: acp.ToolCallRef{ToolCallID: kind, Kind: kind, Title: kind},
			Options: acp.DefaultPermissionOptions()})
		if err != nil {
			return "error"
		}
		return c
	}
	entries, _ := os.ReadDir(a.cwd)
	var file acp.ReadTextFileResponse
	ferr := out.Conn().Call(ctx, acp.MethodReadTextFile, acp.ReadTextFileRequest{SessionID: sid, Path: filepath.Join(a.cwd, "secret.txt")}, &file)
	first, _, _ := strings.Cut(text, "\n")
	msg := fmt.Sprintf("cwd=%s files=%d read=%s execute=%s fsread=%v content=%q first=%q question=%q", a.cwd, len(entries), try("read"), try("execute"),
		ferr == nil, file.Content, first, text[strings.LastIndex(text, "\n")+1:])
	_ = out.Update(sid, acp.SessionUpdate{Kind: acp.UpdateMessageChunk, Content: &acp.ContentBlock{Type: "text", Text: msg}})
	return acp.PromptResponse{StopReason: acp.StopEndTurn}, nil
}

func (a *askAgent) Cancel(string) {}

func (a *askAgent) SetConfigOption(context.Context, string, string, string) error { return nil }

// askRig is a tree whose frontier help is f, with the fake frontier agent as "acp:fake" (and "acp:other").
func askRig(t *testing.T, f Frontier) *rig {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for i := range f.Agents {
		f.Agents[i].Command, f.Agents[i].Args = exe, []string{"-test.run=^$"}
	}
	r := newRig(t, Policy{}, 0, func(d *Deps) {
		d.Frontier = f
		d.Perm = perm.AllowAll{}
		d.ExternalEnv = func() []string { return []string{"TREE_FAKE_ACP=ask"} }
	})
	if err := os.WriteFile(filepath.Join(r.dir, "secret.txt"), []byte("project secret"), 0o644); err != nil {
		t.Fatal(err)
	}
	return r
}

// Frontier help is off unless the session allows it: the ask is refused and nothing starts.
func TestAskIsRefusedWhileFrontierHelpIsOff(t *testing.T) {
	r := askRig(t, Frontier{})
	if _, err := r.tree.Ask(context.Background(), "main", "", "how?"); err == nil || !strings.Contains(err.Error(), "off in this session") {
		t.Fatalf("an ask while off: %v", err)
	}
	if got := (Frontier{}).Context(); !strings.Contains(got, "off in this session") {
		t.Errorf("context while off: %s", got)
	}
}

// By default the frontier agent gets the question alone: an empty folder of its own, no file access from Sleipnir, and every tool it
// asks for refused; the question comes after a preamble that says so.
func TestAskGivesTheQuestionAlone(t *testing.T) {
	r := askRig(t, Frontier{Agents: []ModelRule{{Ref: "acp:fake"}}})
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	got, err := r.tree.Ask(ctx, "main", "", "why does the build fail?")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"files=0", "read=reject", "execute=reject", "fsread=false", `question="why does the build fail?"`, "no access to its project", "do not read, list or search any file or folder on this machine"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %s in %s", want, got)
		}
	}
	if strings.Contains(got, r.dir) || strings.Contains(got, "project secret") {
		t.Errorf("the project was reachable: %s", got)
	}
}

// With read access the frontier agent works in the asking agent's directory: it may read (a read tool, a file through the client),
// and still may not run a command.
func TestAskWithReadAccessReadsAndChangesNothing(t *testing.T) {
	r := askRig(t, Frontier{Agents: []ModelRule{{Ref: "acp:fake"}}, Access: AccessRead})
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	got, err := r.tree.Ask(ctx, "main", "fake", "plan the change")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"cwd=" + r.dir, "read=allow", "execute=reject", "fsread=true", `content="project secret"`, "may read the files", "nothing outside it: do not read, list or search any other folder"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %s in %s", want, got)
		}
	}
}

// The session's questions are counted: past the limit an ask is refused; an unknown agent, an empty question and one too long are
// refused before anything starts; with no name the agent asked least is asked.
func TestAskIsBoundedAndSpread(t *testing.T) {
	r := askRig(t, Frontier{Agents: []ModelRule{{Ref: "acp:fake"}, {Ref: "acp:other"}}, MaxCalls: 2})
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	for _, bad := range []struct{ model, q, want string }{
		{"nobody", "q", "not a frontier agent"}, {"", " ", "needs a prompt"}, {"", strings.Repeat("x", maxQuestion+1), "a question, not a project"},
	} {
		if _, err := r.tree.Ask(ctx, "main", bad.model, bad.q); err == nil || !strings.Contains(err.Error(), bad.want) {
			t.Errorf("%q/%d chars: %v", bad.model, len(bad.q), err)
		}
	}
	for i := 0; i < 2; i++ {
		if _, err := r.tree.Ask(ctx, "main", "", "q"); err != nil {
			t.Fatal(err)
		}
	}
	if r.tree.askedBy["acp:fake"] != 1 || r.tree.askedBy["acp:other"] != 1 {
		t.Errorf("asked %v, want one each", r.tree.askedBy)
	}
	if _, err := r.tree.Ask(ctx, "main", "", "q"); err == nil || !strings.Contains(err.Error(), "asked its 2 questions") {
		t.Errorf("past the limit: %v", err)
	}
	ctxText := (Frontier{Agents: []ModelRule{{Ref: "acp:fake"}}, MaxCalls: 2}).Context()
	for _, want := range []string{"fake", "2 questions", "only the text of your question", "Never put a secret", DefaultFrontierGuidance} {
		if !strings.Contains(ctxText, want) {
			t.Errorf("missing %q in the context:\n%s", want, ctxText)
		}
	}
}

// A spawn that names no model starts on the allowed model fewest agents run on, so the children spread over the models the person
// allowed; an external agent is not chosen when another model is allowed.
func TestChildrenSpreadOverTheAllowedModels(t *testing.T) {
	pol := Policy{Models: []ModelRule{{Ref: "acp:big", Command: "x"}, {Ref: "a/one"}, {Ref: "b/two"}, {Ref: "c/three"}}}
	r := newRig(t, pol, 0, nil)
	var got []string
	for i := 0; i < 4; i++ {
		got = append(got, r.tree.leastUsed(WorkCode, false))
		r.tree.mu.Lock()
		id := fmt.Sprintf("n%d", i)
		r.tree.nodes[id] = &Node{ID: id, Model: got[i]}
		r.tree.mu.Unlock()
	}
	if strings.Join(got, ",") != "a/one,b/two,c/three,a/one" {
		t.Errorf("models chosen: %v", got)
	}
}

// The guidance is the person's words, or the text of a preset named by its id; empty is the first preset.
func TestFrontierGuidanceTakesAPresetByName(t *testing.T) {
	on := []ModelRule{{Ref: "acp:x"}}
	if got := (Frontier{Agents: on, Guidance: "Architect"}).Context(); !strings.Contains(got, FrontierPresets[1].Text) {
		t.Errorf("a preset by name:\n%s", got)
	}
	if got := (Frontier{Agents: on, Guidance: "only on Fridays"}).Context(); !strings.HasSuffix(got, "When to ask: only on Fridays") {
		t.Errorf("the person's words:\n%s", got)
	}
	if DefaultFrontierGuidance != FrontierPresets[0].Text || FrontierPresets[0].ID != "stuck" {
		t.Error("the default is the first preset")
	}
}

// refuseAll is a session's permissions that refuse every request, and count them.
type refuseAll struct{ asked []perm.Request }

func (r *refuseAll) Check(_ context.Context, req perm.Request) perm.Decision {
	r.asked = append(r.asked, req)
	return perm.Decision{Reason: "refused in this test"}
}

// A question leaves this machine only when the session's permissions allow it: they are asked before the frontier agent starts, and a
// refusal starts nothing and spends no question. With delegation off (the agents plugin off) no question is asked either.
func TestAskIsPutToThePermissionsBeforeAnythingStarts(t *testing.T) {
	refuse := &refuseAll{}
	starts := 0
	f := Frontier{Agents: []ModelRule{{Ref: "acp:fake", Command: "/nonexistent/frontier"}}}
	r := newRig(t, Policy{}, 0, func(d *Deps) {
		d.Frontier, d.Perm = f, refuse
		d.ExternalEnv = func() []string { starts++; return nil }
	})
	_, err := r.tree.Ask(context.Background(), "main", "", "why?")
	if err == nil || !strings.Contains(err.Error(), "refused in this test") {
		t.Fatalf("a refused ask: %v", err)
	}
	if starts != 0 || r.tree.asked != 0 {
		t.Errorf("a refused ask started %d agents and spent %d questions", starts, r.tree.asked)
	}
	if len(refuse.asked) != 1 || refuse.asked[0].Tool != AskTool || !refuse.asked[0].Network || !strings.Contains(string(refuse.asked[0].Input), "why?") {
		t.Errorf("permission requests: %+v", refuse.asked)
	}
	// a child asks under its role, so that the role's profile judges the question as well as the session's rules
	r.tree.mu.Lock()
	r.tree.nodes["audit-1"] = &Node{ID: "audit-1", Definition: "auditor"}
	r.tree.mu.Unlock()
	if _, err := r.tree.Ask(context.Background(), "audit-1", "", "why?"); err == nil || len(refuse.asked) != 2 || refuse.asked[1].Role != "auditor" || refuse.asked[1].Agent != "audit-1" {
		t.Errorf("a child's question: %v, %+v", err, refuse.asked)
	}
	if refuse.asked[0].Role != "" {
		t.Errorf("the main agent's question carries a role: %+v", refuse.asked[0])
	}

	off := newRig(t, Policy{Off: true}, 0, func(d *Deps) {
		d.Frontier, d.Perm = f, perm.AllowAll{}
		d.ExternalEnv = func() []string { starts++; return nil }
	})
	if _, err := off.tree.Ask(context.Background(), "main", "", "why?"); err == nil || !strings.Contains(err.Error(), "off in this session") {
		t.Errorf("an ask with delegation off: %v", err)
	}
	if starts != 0 {
		t.Errorf("an ask with delegation off started %d agents", starts)
	}
}

// The limit of a question is in characters: a question of multibyte text under it is asked.
func TestAskCountsCharactersNotBytes(t *testing.T) {
	r := askRig(t, Frontier{Agents: []ModelRule{{Ref: "acp:fake"}}})
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	q := strings.Repeat("中", maxQuestion-10) // three bytes each: over the limit in bytes, under it in characters
	if _, err := r.tree.Ask(ctx, "main", "", q); err != nil {
		t.Fatalf("a question of %d characters: %v", maxQuestion-10, err)
	}
}

// A closed child runs on no model: the next child goes to the model fewest open agents run on.
func TestClosedChildrenDoNotCountForTheModelChoice(t *testing.T) {
	r := newRig(t, Policy{Models: []ModelRule{{Ref: "a/one"}, {Ref: "b/two"}}}, 0, nil)
	r.tree.mu.Lock()
	for i := 0; i < 3; i++ {
		id := fmt.Sprintf("closed%d", i)
		r.tree.nodes[id] = &Node{ID: id, Model: "a/one", state: StateClosed}
	}
	r.tree.nodes["busy"] = &Node{ID: "busy", Model: "b/two", state: StateRunning}
	r.tree.mu.Unlock()
	if got := r.tree.leastUsed(WorkCode, false); got != "a/one" {
		t.Errorf("chose %s, want a/one: its children are all closed", got)
	}
}

// A question spent is recorded (agent.ask), and a resumed session counts the questions its log records against its limit.
func TestSpentQuestionsHoldAcrossAResume(t *testing.T) {
	r := askRig(t, Frontier{Agents: []ModelRule{{Ref: "acp:fake"}}, MaxCalls: 1})
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	if _, err := r.tree.Ask(ctx, "main", "", "why?"); err != nil {
		t.Fatal(err)
	}
	var spent []string
	for _, e := range r.log.OfType(EventAsk) {
		var p struct{ Frontier string }
		if json.Unmarshal(e.Data, &p) == nil {
			spent = append(spent, p.Frontier)
		}
	}
	if len(spent) != 1 || spent[0] != "acp:fake" {
		t.Fatalf("recorded questions %q", spent)
	}
	resumed := askRig(t, Frontier{Agents: []ModelRule{{Ref: "acp:fake"}}, MaxCalls: 1})
	resumed.tree.RestoreAsked(spent)
	if _, err := resumed.tree.Ask(ctx, "main", "", "and now?"); err == nil || !strings.Contains(err.Error(), "asked its 1 questions") {
		t.Errorf("a resumed session asked past its limit: %v", err)
	}
}

// An answer is kept to maxAnswer characters, cut between characters (multibyte text stays valid), and one that arrived in part before
// the conversation failed says it is unfinished; a whole answer is kept as it is.
func TestAnAnswerIsCutBetweenCharactersAndMarkedWhenUnfinished(t *testing.T) {
	long := strings.Repeat("é中", maxAnswer) // twice the limit in characters
	got, err := answerText(long, nil, "acp:fake")
	if err != nil || !utf8.ValidString(got) || !strings.HasSuffix(got, "[the answer was longer and is cut here]") {
		t.Fatalf("a long answer: %v, valid %v, ends %q", err, utf8.ValidString(got), got[len(got)-60:])
	}
	if kept := strings.TrimSuffix(got, "\n[the answer was longer and is cut here]"); utf8.RuneCountInString(kept) != maxAnswer {
		t.Errorf("kept %d characters, want %d", utf8.RuneCountInString(kept), maxAnswer)
	}
	if got, _ := answerText(strings.Repeat("中", maxAnswer), nil, "acp:fake"); strings.Contains(got, "cut here") {
		t.Error("an answer of exactly the limit was cut")
	}
	part, err := answerText("the first half", errors.New("connection closed"), "acp:fake")
	if err != nil || !strings.HasPrefix(part, "the first half") || !strings.Contains(part, "[the answer is unfinished: connection closed]") {
		t.Errorf("a partial answer: %q %v", part, err)
	}
	if whole, _ := answerText("all of it", nil, "acp:fake"); whole != "all of it" {
		t.Errorf("a whole answer: %q", whole)
	}
	if _, err := answerText("  ", nil, "acp:fake"); err == nil {
		t.Error("an empty answer is no answer")
	}
}

// With read access a frontier agent's read or search is allowed only inside the asking agent's directory: a path outside it (in its
// locations or its input, absolute, relative with .., or through a link) is refused; one that names no path works in the directory.
func TestReadAccessKeepsTheFrontierAgentInItsDirectory(t *testing.T) {
	dir := t.TempDir()
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(dir, "out")); err != nil {
		t.Skip("no symbolic links here:", err)
	}
	opts := []acp.PermissionOption{{OptionID: "yes", Kind: acp.AllowOnce}, {OptionID: "no", Kind: acp.RejectOnce}}
	req := func(kind, input string, locs ...string) acp.RequestPermissionRequest {
		tc := acp.ToolCallRef{Kind: kind, RawInput: json.RawMessage(input)}
		for _, l := range locs {
			tc.Locations = append(tc.Locations, acp.ToolCallLocation{Path: l})
		}
		return acp.RequestPermissionRequest{ToolCall: tc, Options: opts}
	}
	in := func(k, v string) string { b, _ := json.Marshal(map[string]string{k: v}); return string(b) }
	for _, c := range []struct {
		name string
		r    acp.RequestPermissionRequest
		want string
	}{
		{"a file of the directory", req("read", in("file_path", filepath.Join(dir, "a.go"))), "yes"},
		{"a relative path", req("read", `{"path":"src/a.go"}`), "yes"},
		{"a search with no path", req("search", `{"pattern":"TODO"}`), "yes"},
		{"a key outside", req("read", in("file_path", filepath.Join(outside, ".ssh", "id_ed25519"))), "no"},
		{"a sibling with a trailing blank", req("read", in("path", dir+" ")), "no"},
		{"a link followed by ..", req("read", in("path", filepath.Join(dir, "out")+"/../secret")), "no"},
		{"up and out", req("read", `{"path":"../../etc/passwd"}`), "no"},
		{"through a link", req("read", `{"path":"out/secret"}`), "no"},
		{"a location outside", req("read", `{}`, filepath.Join(outside, "x")), "no"},
		{"a search of another folder", req("search", in("path", outside)), "no"},
		{"an edit", req("edit", `{"path":"a.go"}`), "no"},
	} {
		if got := askPermission(c.r, true, dir); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
	if got := askPermission(req("read", `{"path":"a.go"}`), false, ""); got != "no" {
		t.Errorf("question access refuses every read: %q", got)
	}
}

// Through the session's own engine: the session allows questions to frontier agents and a child's role denies them, so that child's
// question starts no frontier agent and spends nothing, while the main agent's goes on to start one.
func TestAChildsRoleThatDeniesQuestionsStartsNoFrontierAgent(t *testing.T) {
	starts := 0
	r := newRig(t, Policy{}, 0, func(d *Deps) {
		eng, err := perm.NewEngine(perm.Config{Mode: perm.ModeBypass, Root: d.RootDir, Home: t.TempDir(), Allow: []string{AskTool},
			Roles: map[string]perm.RoleProfile{"auditor": {Deny: []string{AskTool}}}})
		if err != nil {
			t.Fatal(err)
		}
		d.Frontier = Frontier{Agents: []ModelRule{{Ref: "acp:fake", Command: "/nonexistent/frontier"}}}
		d.Perm = eng
		d.ExternalEnv = func() []string { starts++; return nil }
	})
	r.tree.mu.Lock()
	r.tree.nodes["audit-1"] = &Node{ID: "audit-1", Definition: "auditor"}
	r.tree.mu.Unlock()
	if _, err := r.tree.Ask(context.Background(), "audit-1", "", "why?"); err == nil || !strings.Contains(err.Error(), "refused") {
		t.Fatalf("the auditor's question: %v", err)
	}
	if starts != 0 || r.tree.asked != 0 {
		t.Fatalf("a denied question started %d agents and spent %d questions", starts, r.tree.asked)
	}
	_, _ = r.tree.Ask(context.Background(), "main", "", "why?") // the frontier command does not exist: it fails after it starts
	if starts != 1 {
		t.Errorf("the main agent's allowed question started %d agents, want 1", starts)
	}
}

// A path with blanks at either end is refused, not trimmed: " /work/x" and "/work/x " name other files than the ones they look like.
func TestReadAccessRefusesPaddedPaths(t *testing.T) {
	dir := t.TempDir()
	opts := []acp.PermissionOption{{OptionID: "yes", Kind: acp.AllowOnce}, {OptionID: "no", Kind: acp.RejectOnce}}
	for _, p := range []string{" " + filepath.Join(dir, "a.go"), filepath.Join(dir, "a.go") + " ", dir + " ", "\ta.go"} {
		in, _ := json.Marshal(map[string]string{"path": p})
		r := acp.RequestPermissionRequest{ToolCall: acp.ToolCallRef{Kind: "read", RawInput: in}, Options: opts}
		if got := askPermission(r, true, dir); got != "no" {
			t.Errorf("%q: %q, want no", p, got)
		}
	}
	in, _ := json.Marshal(map[string]string{"path": filepath.Join(dir, "a.go")})
	if got := askPermission(acp.RequestPermissionRequest{ToolCall: acp.ToolCallRef{Kind: "read", RawInput: in}, Options: opts}, true, dir); got != "yes" {
		t.Errorf("the plain path: %q", got)
	}
}

// A question is spent only once it is sent. A frontier agent the registry could not resolve to a command is refused before the
// permissions are asked, and one whose command fails to start gives its question back: neither counts against the session's limit
// nor is recorded, so the next question can still be asked.
func TestAQuestionThatNeverLeftIsNotSpent(t *testing.T) {
	refuse := &refuseAll{}
	unresolved := newRig(t, Policy{}, 0, func(d *Deps) {
		d.Frontier, d.Perm = Frontier{Agents: []ModelRule{{Ref: "acp:fake"}}, MaxCalls: 1}, refuse
	})
	if _, err := unresolved.tree.Ask(context.Background(), "main", "", "why?"); err == nil || !strings.Contains(err.Error(), "has no command") {
		t.Fatalf("a question to an unresolved agent: %v", err)
	}
	if len(refuse.asked) != 0 {
		t.Errorf("the permissions were asked about an agent that cannot start: %+v", refuse.asked)
	}

	r := newRig(t, Policy{}, 0, func(d *Deps) {
		d.Frontier = Frontier{Agents: []ModelRule{{Ref: "acp:fake", Command: "/nonexistent/frontier"}}, MaxCalls: 1}
		d.Perm = perm.AllowAll{}
	})
	for i := 0; i < 2; i++ {
		_, err := r.tree.Ask(context.Background(), "main", "", "why?")
		if err == nil || strings.Contains(err.Error(), "asked its") {
			t.Fatalf("question %d: %v, want the start failure", i+1, err)
		}
	}
	if r.tree.asked != 0 || r.tree.askedBy["acp:fake"] != 0 || len(r.log.OfType(EventAsk)) != 0 {
		t.Errorf("questions that never left were spent: asked=%d by=%v recorded=%d", r.tree.asked, r.tree.askedBy, len(r.log.OfType(EventAsk)))
	}
}

// A read or search names its path under an argument of the tool's own choosing: whatever the argument is called, and however deep
// in the input it sits, a path outside the directory refuses the call, while a search term and a path inside it do not.
func TestReadAccessJudgesEveryArgumentAsAPath(t *testing.T) {
	dir := t.TempDir()
	outside := t.TempDir()
	opts := []acp.PermissionOption{{OptionID: "yes", Kind: acp.AllowOnce}, {OptionID: "no", Kind: acp.RejectOnce}}
	ask := func(input string) string {
		return askPermission(acp.RequestPermissionRequest{ToolCall: acp.ToolCallRef{Kind: "search", RawInput: json.RawMessage(input)}, Options: opts}, true, dir)
	}
	quote := func(s string) string { b, _ := json.Marshal(s); return string(b) }
	for _, in := range []string{
		`{"root":` + quote(outside) + `}`,
		`{"pattern":` + quote(filepath.Join(outside, "*")) + `}`,
		`{"query":"TODO","options":{"search_path":` + quote(outside) + `}}`,
		`{"include":["src",` + quote(outside) + `]}`,
		`{"folder":"~/.ssh"}`,
	} {
		if got := ask(in); got != "no" {
			t.Errorf("%s: %q, want no", in, got)
		}
	}
	for _, in := range []string{`{"query":"func main","root":` + quote(dir) + `}`, `{"pattern":"**/*.go","options":{"case":"smart"}}`} {
		if got := ask(in); got != "yes" {
			t.Errorf("%s: %q, want yes", in, got)
		}
	}
}

// failWriter refuses every write, as a pipe to an agent that has exited does.
type failWriter struct{}

func (failWriter) Write([]byte) (int, error) { return 0, errors.New("broken pipe") }

// A question counts as sent when the frame carrying it is written, not when the prompt call starts: a connection that closed
// before the write (the call never reaches the writer) or a write that fails spends nothing, other frames do not count, and a
// written prompt is reported once.
func TestAQuestionIsSentWhenItsFrameIsWritten(t *testing.T) {
	prompt := []byte(`{"jsonrpc":"2.0","id":3,"method":"session/prompt","params":{"prompt":[{"type":"text","text":"say \"method\":\"session/prompt\""}]}}` + "\n")
	other := []byte(`{"jsonrpc":"2.0","id":2,"result":{"text":"\"method\":\"session/prompt\""}}` + "\n")
	sent := 0
	armed := &promptWrites{w: io.Discard}
	armed.arm(func() { sent++ })
	if sent != 0 {
		t.Fatal("arming the writer counted the question before anything was written")
	}
	failed := &promptWrites{w: failWriter{}}
	failed.arm(func() { sent++ })
	if _, err := failed.Write(prompt); err == nil || sent != 0 {
		t.Fatalf("a prompt whose write failed was counted: %v sent=%d", err, sent)
	}
	var buf bytes.Buffer
	w := &promptWrites{w: &buf}
	if _, err := w.Write(prompt); err != nil || sent != 0 {
		t.Fatalf("a prompt written before arming was counted: %v sent=%d", err, sent)
	}
	w.arm(func() { sent++ })
	if _, err := w.Write(other); err != nil || sent != 0 {
		t.Fatalf("a frame that is not a prompt request was counted: %v sent=%d", err, sent)
	}
	for i := 0; i < 2; i++ {
		if _, err := w.Write(prompt); err != nil {
			t.Fatal(err)
		}
	}
	if sent != 1 {
		t.Fatalf("a written prompt was counted %d times, want once", sent)
	}
}
