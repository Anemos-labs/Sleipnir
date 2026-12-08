package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/anemos-labs/sleipnir/internal/events"
	"github.com/anemos-labs/sleipnir/internal/goal"
	"github.com/anemos-labs/sleipnir/internal/session"
	"github.com/anemos-labs/sleipnir/internal/trust"
	"github.com/anemos-labs/sleipnir/internal/web"
	"github.com/anemos-labs/sleipnir/internal/web/seam"
	"github.com/anemos-labs/sleipnir/internal/web/wire"
)

// sessionDefaults are the server's defaults for a session in project.
func sessionDefaults(project string) webDefaults {
	return webDefaults{Cwd: project, Mode: "accept-edits"}
}

// endReason is the reason the session.end event of a session directory records ("" when there is none).
func endReason(t *testing.T, dir string) string {
	t.Helper()
	reason := ""
	_ = events.Scan(eventsPath(dir), func(e events.Event) error {
		if e.Type == events.TypeSessionEnd {
			var d struct {
				Reason string `json:"reason"`
			}
			_ = json.Unmarshal(e.Data, &d)
			reason = d.Reason
		}
		return nil
	})
	return reason
}

// Model switches run beside the clock and the snapshots that read the tab's meta: nothing reads what a switch writes (run with -race).
func TestModelSwitchesDoNotRaceTheMeta(t *testing.T) {
	project := webWorld(t)
	_, base := newWebModel(t, sayScript("ok"))
	r := newWebRig(t, soloDefaults(project), base)
	tab := r.ready("")
	path := "/api/sessions/" + tab.ID
	stop := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-stop:
				return
			default:
			}
			if code, b := r.do("GET", path+"/snapshot", nil); code != 200 {
				t.Errorf("snapshot = %d %s", code, b)
				return
			}
			r.h.tab(tab.ID).publishMeta()
		}
	}()
	for range 15 {
		r.json("POST", path+"/model", wire.ModelRequest{Ref: "mock/mock-1"}, 200, nil)
	}
	close(stop)
	wg.Wait()
	var snap tabSnapshot
	r.json("GET", path+"/snapshot", nil, 200, &snap)
	if snap.Meta.Model == nil || *snap.Meta.Model != "mock/mock-1" {
		t.Errorf("the meta's model after the switches: %v", snap.Meta.Model)
	}
}

// A call that holds the session for a long time (a compaction, a model switch) does not hold the snapshots, the per-tab snapshot or
// the clock's meta: they read the tab's view of the session.
func TestALongSessionCallDoesNotHoldTheSnapshots(t *testing.T) {
	project := webWorld(t)
	_, base := newWebModel(t, sayScript("ok"))
	r := newWebRig(t, soloDefaults(project), base)
	tab := r.ready("")
	wt := r.h.tab(tab.ID)
	wt.sessMu.Lock() // what a compaction or a model switch holds for as long as its model call lasts
	defer wt.sessMu.Unlock()
	done := make(chan struct{})
	go func() {
		defer close(done)
		r.json("GET", "/api/snapshot", nil, 200, nil)
		r.json("GET", "/api/sessions/"+tab.ID+"/snapshot", nil, 200, nil)
		wt.publishMeta()
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the snapshots wait for the session's call to end")
	}
}

// A restart that would resume another tab's session, a session that is not recorded or one that another process uses is refused
// before anything is closed: the tab keeps its session.
func TestARestartNeverResumesASessionItCannotHold(t *testing.T) {
	project := webWorld(t)
	_, base := newWebModel(t, sayScript("ok"))
	r := newWebRig(t, soloDefaults(project), base)
	a := r.ready("")
	var created struct{ Tab wire.TabSummary }
	r.json("POST", "/api/sessions", wire.NewSessionRequest{Cwd: project}, 201, &created)
	b := r.ready(created.Tab.ID)
	r.json("POST", "/api/sessions/"+b.ID+"/messages", wire.MessageRequest{Text: "one"}, 200, nil)
	r.waitEv(b.ID, "final", nil)

	path := "/api/sessions/" + a.ID + "/restart"
	for _, tc := range []struct {
		flags      []string
		status     int
		code, line string
	}{
		{[]string{"--resume", b.SID}, 409, "hosted", "/resume " + b.SID},
		{[]string{"--resume", "20200101-000000-aaaaaa"}, 404, "no_session", "/resume 20200101-000000-aaaaaa"},
		{[]string{"--continue"}, 409, "hosted", ""}, // the project's newest session is b's
	} {
		code, body := r.do("POST", path, wire.RestartRequest{Kind: "restart", Flags: tc.flags})
		var e struct{ Code string }
		if code != tc.status || json.Unmarshal(body, &e) != nil || e.Code != tc.code {
			t.Errorf("restart %v = %d %s, want %d %s", tc.flags, code, body, tc.status, tc.code)
		}
		if tc.line != "" {
			r.do("POST", "/api/sessions/"+a.ID+"/command", wire.CommandRequest{Line: tc.line})
		}
		if sum := r.h.tab(a.ID).Summary(); sum.SID != a.SID || sum.Gen != 1 {
			t.Fatalf("after a refused restart %v the tab is at gen %d with session %q, want gen 1 with %q", tc.flags, sum.Gen, sum.SID, a.SID)
		}
	}
	if s := r.h.tab(b.ID).session(); s == nil || s.ID != b.SID {
		t.Error("the other tab lost its session")
	}
}

// Ctrl-C does not end the process while a tab's close (child agents' work being merged) is still running: the host's close
// waits for it, and the session is closed whole.
func TestTheHostWaitsForATabThatIsClosing(t *testing.T) {
	project := webWorld(t)
	_, base := newWebModel(t, sayScript("ok"))
	r := newWebRig(t, soloDefaults(project), base)
	r.ready("")
	var created struct{ Tab wire.TabSummary }
	r.json("POST", "/api/sessions", wire.NewSessionRequest{Cwd: project}, 201, &created)
	b := r.ready(created.Tab.ID)
	r.json("POST", "/api/sessions/"+b.ID+"/messages", wire.MessageRequest{Text: "one"}, 200, nil) // a session that ran records its end
	r.waitEv(b.ID, "final", nil)
	dir := r.h.tab(b.ID).session().Dir

	release := make(chan struct{})
	var releaseOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(release) }) }
	t.Cleanup(unblock) // after the rig's own cleanup was registered, so it runs first: a close that waits must not outlive a failed test
	entered := make(chan struct{})
	prev := webCloseSession
	webCloseSession = func(s *session.Session, reason string) {
		if s != nil && s.Dir == dir {
			close(entered)
			<-release // a close that takes long (a session's tool servers that are slow to stop)
		}
		prev(s, reason)
	}
	t.Cleanup(func() { webCloseSession = prev })

	go func() { _, _ = r.do("DELETE", "/api/sessions/"+b.ID, nil) }()
	select {
	case <-entered:
	case <-time.After(webGuard):
		t.Fatal("the close did not start")
	}
	closed := make(chan struct{})
	go func() {
		r.stop() // Ctrl-C: the server stops, then the host closes
		close(closed)
	}()
	select {
	case <-closed:
		t.Fatal("the host closed while a tab was still closing")
	case <-time.After(500 * time.Millisecond):
	}
	unblock()
	select {
	case <-closed:
	case <-time.After(webGuard):
		t.Fatal("the host did not close")
	}
	if got := endReason(t, dir); got == "" {
		t.Error("the closing session was not closed")
	}
}

// A run that cannot bind its address (the port is taken) starts no session and leaves nothing in the state directory, even with a
// model configured and --continue.
func TestWebThatCannotListenStartsNoSession(t *testing.T) {
	m := startModel(t)
	w := newWorld(t, m.url())
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	res := w.run("", "web", "--addr", ln.Addr().String())
	assertRun(t, res, 1, []string{"!http://"}, []string{"already in use"})
	res = w.run("", "web", "--addr", ln.Addr().String(), "--continue")
	if res.code == 0 {
		t.Errorf("a run that cannot listen exited 0")
	}
	if ents, _ := os.ReadDir(filepath.Join(w.state, "sessions")); len(ents) != 0 {
		var names []string
		for _, e := range ents {
			names = append(names, e.Name())
		}
		t.Errorf("a run that could not listen left sessions behind: %v", names)
	}
	if _, err := os.Stat(filepath.Join(w.state, "workspace")); err == nil {
		t.Error("a run that could not listen made the default workspace")
	}
}

// /roles with several roles restarts the session once, with every role, as the terminal does.
func TestRolesLineRestartsOnceWithEveryRole(t *testing.T) {
	project := webWorld(t)
	_, base := newWebModel(t, sayScript("ok"))
	r := newWebRig(t, sessionDefaults(project), base)
	tab := r.ready("")
	var res wire.CommandResult
	r.json("POST", "/api/sessions/"+tab.ID+"/command", wire.CommandRequest{Line: "/roles judge=mock/mock-1 compactor=mock/mock-1"}, 200, &res)
	if res.Output != "" {
		t.Fatalf("/roles said %q", res.Output)
	}
	r.waitForSID(tab.ID, 2)
	wt := r.h.tab(tab.ID)
	wt.mu.Lock()
	got := append([]string(nil), wt.args...)
	gen := wt.gen
	wt.mu.Unlock()
	for _, want := range []string{"judge=mock/mock-1", "compactor=mock/mock-1"} {
		if i := slices.Index(got, want); i < 1 || got[i-1] != "--role-model" {
			t.Errorf("the restart's arguments %q lack --role-model %s", got, want)
		}
	}
	if gen != 2 {
		t.Errorf("one /roles line made %d generations", gen)
	}
}

// Requests with one client id that overlap make one session: the repeats wait for the first and return its answer.
func TestOverlappingRepeatsOfOneClientIDMakeOneSession(t *testing.T) {
	project := webWorld(t)
	_, base := newWebModel(t, sayScript("ok"))
	r := newWebRig(t, soloDefaults(project), base)
	r.ready("")
	for round := range 3 {
		before := len(r.h.tabList())
		var wg sync.WaitGroup
		ids := make([]string, 3)
		for i := range ids {
			wg.Add(1)
			go func() {
				defer wg.Done()
				var created struct{ Tab wire.TabSummary }
				r.json("POST", "/api/sessions", newSessionRequest{NewSessionRequest: wire.NewSessionRequest{Cwd: project}, ClientID: fmt.Sprintf("c-%d", round)}, 201, &created)
				ids[i] = created.Tab.ID
			}()
		}
		wg.Wait()
		if n := len(r.h.tabList()) - before; n != 1 || ids[0] != ids[1] || ids[1] != ids[2] {
			t.Fatalf("round %d: three overlapping requests with one client id made %d tabs (%v)", round, n, ids)
		}
	}
}

// Meta frames reach the pages in the order of what they describe: a page that applies them in order ends with the tab's meta, and
// their versions rise one by one.
func TestMetaFramesArriveInOrder(t *testing.T) {
	hub := web.NewHub(web.HubConfig{})
	defer hub.Close()
	st, err := hub.Subscribe(seam.Topic, web.SubscribeOpts{})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	h := &webHostImpl{hub: hub, logf: t.Logf, d: webDefaults{Cwd: t.TempDir()}}
	tab := &webTab{h: h, id: "t1", closedDone: make(chan struct{})}
	page := ""
	var lastV uint64
	set := func(v string) {
		tab.mu.Lock()
		tab.staged.Agents = &wire.AgentPolicy{Models: []wire.AgentModel{{Model: v}}}
		tab.mu.Unlock()
	}
	for i := range 2000 {
		var wg sync.WaitGroup
		set(fmt.Sprintf("a%d", i))
		wg.Add(1)
		go func() { defer wg.Done(); tab.publishMeta() }()
		set(fmt.Sprintf("b%d", i))
		wg.Add(1)
		go func() { defer wg.Done(); tab.publishMeta() }()
		wg.Wait()
		last := hub.LastID(seam.Topic)
		for got := uint64(0); got < last; {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			ev, err := st.Next(ctx)
			cancel()
			if err != nil {
				t.Fatal(err)
			}
			got = ev.ID
			var f struct {
				Patch wire.MetaPatch `json:"patch"`
				V     uint64         `json:"v"`
			}
			if json.Unmarshal(ev.Data, &f) != nil || f.V != lastV+1 {
				t.Fatalf("trial %d: a meta frame of version %d after %d: %s", i, f.V, lastV, ev.Data)
			}
			lastV = f.V
			if a := f.Patch.Agents; a != nil && len(a.Models) == 1 {
				page = a.Models[0].Model
			}
		}
		if want := fmt.Sprintf("b%d", i); page != want {
			t.Fatalf("trial %d: the page shows %q, the tab's meta is %q", i, page, want)
		}
	}
}

// A snapshot says which versions of the meta and roster frames it holds: a frame sent after it has a higher version.
func TestSnapshotsCarryTheVersionsOfTheirMetaAndRoster(t *testing.T) {
	project := webWorld(t)
	_, base := newWebModel(t, sayScript("ok"))
	r := newWebRig(t, soloDefaults(project), base)
	tab := r.ready("")
	path := "/api/sessions/" + tab.ID
	var snap tabSnapshot
	r.json("GET", path+"/snapshot", nil, 200, &snap)
	if snap.MetaV == 0 {
		t.Fatalf("the snapshot has no meta version: %+v", snap.MetaV)
	}
	r.json("POST", path+"/effort", wire.EffortRequest{Level: "high"}, 200, nil)
	f := r.waitFor("a meta frame with the effort", func(f frame) bool {
		return f.event == "meta" && strings.Contains(string(f.data), `"effort":"high"`)
	})
	var m struct{ V uint64 }
	if json.Unmarshal(f.data, &m) != nil || m.V <= snap.MetaV {
		t.Errorf("the frame after the snapshot has version %d, the snapshot %d", m.V, snap.MetaV)
	}
	var again tabSnapshot
	r.json("GET", path+"/snapshot", nil, 200, &again)
	if again.MetaV < m.V || again.Meta.Effort == nil || *again.Meta.Effort != "high" {
		t.Errorf("a later snapshot: version %d (the frame's %d), effort %v", again.MetaV, m.V, again.Meta.Effort)
	}
	var all struct{ Tabs []tabSnapshot }
	r.json("GET", "/api/snapshot", nil, 200, &all)
	if len(all.Tabs) != 1 || all.Tabs[0].MetaV < m.V {
		t.Errorf("/api/snapshot versions: %+v", all.Tabs)
	}
}

// /trust shows the trust of the session's project, not of the directory the server process runs in.
func TestTrustCommandShowsTheSessionsProject(t *testing.T) {
	project := webWorld(t)
	other := untrustedProject(t, project, "shop")
	_, base := newWebModel(t, sayScript("ok"))
	d := soloDefaults(project)
	d.Projects = []string{other}
	r := newWebRig(t, d, base)
	r.ready("")
	var created struct{ Tab wire.TabSummary }
	r.json("POST", "/api/sessions", wire.NewSessionRequest{Cwd: other}, 201, &created)
	tab := r.ready(created.Tab.ID)
	var res wire.CommandResult
	r.json("POST", "/api/sessions/"+tab.ID+"/command", wire.CommandRequest{Line: "/trust"}, 200, &res)
	if first, _, _ := strings.Cut(res.Output, "\n"); first != trust.Show(other) || !strings.Contains(res.Output, "AGENTS.md") {
		t.Errorf("/trust in a session of %s said:\n%s", other, res.Output)
	}
}

// Closing the sessions at Ctrl-C records them as interrupted, as the terminal does; closing a tab records an exit.
func TestCtrlCRecordsTheSessionsAsInterrupted(t *testing.T) {
	project := webWorld(t)
	_, base := newWebModel(t, sayScript("ok"))
	r := newWebRig(t, soloDefaults(project), base)
	a := r.ready("")
	var created struct{ Tab wire.TabSummary }
	r.json("POST", "/api/sessions", wire.NewSessionRequest{Cwd: project}, 201, &created)
	b := r.ready(created.Tab.ID)
	for _, id := range []string{a.ID, b.ID} { // a session that ran records its end
		r.json("POST", "/api/sessions/"+id+"/messages", wire.MessageRequest{Text: "one"}, 200, nil)
		r.waitEv(id, "final", nil)
	}
	aDir, bDir := r.h.tab(a.ID).session().Dir, r.h.tab(b.ID).session().Dir
	r.json("DELETE", "/api/sessions/"+b.ID, nil, 200, nil)
	if got := endReason(t, bDir); got != session.EndExit {
		t.Errorf("a closed tab's session ended %q, want %q", got, session.EndExit)
	}
	r.stop()
	if got := endReason(t, aDir); got != session.EndInterrupted {
		t.Errorf("a session closed at Ctrl-C ended %q, want %q", got, session.EndInterrupted)
	}
}

// When the server stops, every page's stream delivers bye, after what it held, before it ends.
func TestTheStreamSaysByeBeforeItEnds(t *testing.T) {
	project := webWorld(t)
	_, base := newWebModel(t, sayScript("ok"))
	r := newWebRig(t, soloDefaults(project), base)
	r.ready("")
	r.stop()
	r.waitFor("bye", func(f frame) bool { return f.event == "bye" })
}

// The real command: a page's stream gets bye when the server is interrupted.
func TestWebSaysByeOnInterrupt(t *testing.T) {
	w := newWorld(t, "")
	run := w.startWeb(t)
	req, _ := http.NewRequest("GET", run.base+"/api/stream?after=0", nil)
	req.Header.Set("Authorization", "Bearer "+run.token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	events := make(chan string, 64)
	go func() {
		sc := bufio.NewScanner(resp.Body)
		for sc.Scan() {
			if ev, ok := strings.CutPrefix(sc.Text(), "event: "); ok {
				events <- ev
			}
		}
		close(events)
	}()
	time.Sleep(200 * time.Millisecond) // the stream is open
	run.stop()
	for ev := range events {
		if ev == "bye" {
			return
		}
	}
	t.Error("the stream ended without bye")
}

// The goal route says when the action waits to run: a goal set on an idle tab runs as its next item.
func TestTheGoalRouteSaysWhenTheActionWaits(t *testing.T) {
	project := webWorld(t)
	_, base := newWebModel(t, sayScript("ok"))
	r := newWebRig(t, soloDefaults(project), base)
	tab := r.ready("")
	var res struct {
		OK     bool
		State  string
		Queued bool
	}
	r.json("POST", "/api/sessions/"+tab.ID+"/goal", wire.GoalRequest{Action: "set", Text: "make it so"}, 200, &res)
	if !res.OK || (!res.Queued && res.State == "none") {
		t.Errorf("goal set answered %+v: neither the new state nor that it waits", res)
	}
}

// The context of an item ends with the item.
func TestAnItemsContextEndsWithIt(t *testing.T) {
	project := webWorld(t)
	_, base := newWebModel(t, sayScript("ok"))
	r := newWebRig(t, soloDefaults(project), base)
	tab := r.ready("")
	wt := r.h.tab(tab.ID)
	got := make(chan context.Context, 1)
	if _, _, _, err := wt.enqueue(queued{text: "probe", op: func(ctx context.Context, _ *session.Session) { got <- ctx }}); err != nil {
		t.Fatal(err)
	}
	ctx := <-got
	deadline := time.Now().Add(webGuard)
	for ctx.Err() == nil && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if ctx.Err() == nil {
		t.Error("the context of an item that ended is still live")
	}
}

// A new session that resumes a recorded session another process uses is refused with 409 locked, as the resume route refuses it.
func TestANewSessionDoesNotResumeALockedOne(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the lock table is Linux's")
	}
	project := webWorld(t)
	_, base := newWebModel(t, sayScript("ok"))
	r := newWebRig(t, soloDefaults(project), base)
	r.ready("")
	var created struct{ Tab wire.TabSummary }
	r.json("POST", "/api/sessions", wire.NewSessionRequest{Cwd: project}, 201, &created)
	b := r.ready(created.Tab.ID)
	r.json("POST", "/api/sessions/"+b.ID+"/messages", wire.MessageRequest{Text: "one"}, 200, nil)
	r.waitEv(b.ID, "final", nil)
	dir := r.h.tab(b.ID).session().Dir
	r.json("DELETE", "/api/sessions/"+b.ID, nil, 200, nil)
	f, err := os.OpenFile(filepath.Join(dir, ".lock"), os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := holdLock(f); err != nil {
		t.Fatal(err)
	}
	before := len(r.h.tabList())
	code, body := r.do("POST", "/api/sessions", newSessionRequest{NewSessionRequest: wire.NewSessionRequest{Cwd: project}, Resume: b.SID})
	var e struct{ Code string }
	if code != 409 || json.Unmarshal(body, &e) != nil || e.Code != "locked" || len(r.h.tabList()) != before {
		t.Errorf("resuming a locked session = %d %s", code, body)
	}
}

// /goal pause typed while a turn runs stops the turn at once and pauses the goal; it does not wait behind the turn to interrupt itself.
func TestGoalPauseTypedDuringATurnActsAtOnce(t *testing.T) {
	project := webWorld(t)
	m, base := newWebModel(t, sayScript("ok"))
	r := newWebRig(t, soloDefaults(project), base)
	tab := r.ready("")
	path := "/api/sessions/" + tab.ID
	m.hold("make it so")
	r.json("POST", path+"/goal", wire.GoalRequest{Action: "set", Text: "make it so"}, 200, nil)
	r.waitEv(tab.ID, "turn", map[string]any{"s": "start"})
	var res wire.CommandResult
	r.json("POST", path+"/command", wire.CommandRequest{Line: "/goal pause"}, 200, &res)
	if strings.HasPrefix(res.Output, "queued") {
		t.Fatalf("/goal pause waits behind the turn: %q", res.Output)
	}
	m.release("make it so")
	deadline := time.Now().Add(webGuard)
	for r.h.tab(tab.ID).goalState() != "paused" && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if s := r.h.tab(tab.ID).goalState(); s != "paused" {
		t.Errorf("the goal is %q", s)
	}
	// the frames reach the rig a moment after the state changes: the turn's end is the last of what the pause does
	r.waitEv(tab.ID, "interrupt", map[string]any{"id": "turn"})
	r.waitEv(tab.ID, "turn", map[string]any{"s": "end"})
	n := 0
	r.mu.Lock()
	for _, f := range r.frames {
		if e := f.ev(); e != nil && e["k"] == "interrupt" && e["_tab"] == tab.ID {
			n++
		}
	}
	r.mu.Unlock()
	if n != 1 {
		t.Errorf("%d interrupt events, want 1", n)
	}
}

func TestWebDeliveryCommandReportsItsResult(t *testing.T) {
	project := webWorld(t)
	_, base := newWebModel(t, sayScript("ok"))
	r := newWebRig(t, soloDefaults(project), base)
	tab := r.ready("")
	for _, tc := range []struct{ line, want string }{
		{"/delivery both", "auto-fix and auto-merge need full GitHub access; this session's is Off (--git local): /restart --git github allows them"},
		{"/delivery off", "GitHub automation set: off, until changed"},
		{"/delivery resume", "no delivery workflow to resume"},
	} {
		var res wire.CommandResult
		r.json("POST", "/api/sessions/"+tab.ID+"/command", wire.CommandRequest{Line: tc.line}, 200, &res)
		if res.Output != tc.want {
			t.Errorf("%s: got %q, want %q", tc.line, res.Output, tc.want)
		}
	}
}

// A change of a service role's model restarts the session, and a goal that was active goes on in the next generation without being
// resumed by hand.
func TestModelChangesApplyTogetherAndTheGoalGoesOn(t *testing.T) {
	project := webWorld(t)
	_, base := newWebModel(t, sayScript("ok"))
	r := newWebRig(t, sessionDefaults(project), base)
	tab := r.ready("")
	wt := r.h.tab(tab.ID)
	s := wt.session()
	r.json("POST", "/api/sessions/"+tab.ID+"/messages", wire.MessageRequest{Text: "first"}, 200, nil)
	r.waitEv(tab.ID, "final", nil) // a session with a turn can be resumed
	wt.goals.set(s, goal.New("ship the shop"))
	var res struct{ Restarted bool }
	r.json("POST", "/api/sessions/"+tab.ID+"/model", wire.ModelRequest{Role: "judge", Ref: "mock/mock-1"}, 200, &res)
	if !res.Restarted {
		t.Error("a service role's model change did not restart the session")
	}
	if sid := r.waitForSID(tab.ID, 2); sid != tab.SID {
		t.Errorf("the restart did not carry the conversation: sid %s, want %s", sid, tab.SID)
	}
	wt.mu.Lock()
	got, gen := append([]string(nil), wt.args...), wt.gen
	wt.mu.Unlock()
	if gen != 2 {
		t.Errorf("one request made %d generations", gen)
	}
	if i := slices.Index(got, "judge=mock/mock-1"); i < 1 || got[i-1] != "--role-model" {
		t.Errorf("the restart's arguments %q lack --role-model judge=mock/mock-1", got)
	}
	r.waitEv(tab.ID, "sys", map[string]any{"text": "the goal goes on: it was active when the models changed"})

	// A role that is not a service role, or a model that is not one, changes nothing.
	if code, _ := r.do("POST", "/api/sessions/"+tab.ID+"/model", wire.ModelRequest{Role: "judge", Ref: " "}); code != 422 {
		t.Errorf("an empty model = %d", code)
	}
	if code, _ := r.do("POST", "/api/sessions/"+tab.ID+"/model", wire.ModelRequest{Role: "tester", Ref: "mock/mock-1"}); code != 422 {
		t.Errorf("a role that is not a service role = %d", code)
	}
}

// A restart that is not for a change of models leaves an active goal paused, as a resumed session does.
func TestOtherRestartsDoNotCarryTheGoal(t *testing.T) {
	if restartCarries["restart"] || restartCarries["new"] || !restartCarries["roles"] || !restartCarries["model"] {
		t.Errorf("restartCarries = %v", restartCarries)
	}
}

// The page's Apply posts the models it staged in one Roles map: the session's own model under "default" (what the catalogue's
// "choose for" stages) beside the service roles'. A session runs in place for its own model; with service roles' models the session
// restarts once, carrying the main agent's model (--model) and every role in that one restart. A change that names a role that is
// not a service role, or an empty model, is refused.
func TestModelRolesMapAppliesTogether(t *testing.T) {
	project := webWorld(t)
	_, base := newWebModel(t, sayScript("ok"))
	r := newWebRig(t, sessionDefaults(project), base)
	tab := r.ready("")
	wt := r.h.tab(tab.ID)
	r.json("POST", "/api/sessions/"+tab.ID+"/messages", wire.MessageRequest{Text: "first"}, 200, nil)
	r.waitEv(tab.ID, "final", nil) // a session with a turn can be resumed, and the restart carries its conversation
	var res struct{ Restarted bool }
	r.json("POST", "/api/sessions/"+tab.ID+"/model", wire.ModelRequest{Roles: map[string]string{"reranker": "mock/mock-1", "judge": "mock/mock-1"}}, 200, &res)
	if !res.Restarted {
		t.Error("a roles map did not restart the session")
	}
	if sid := r.waitForSID(tab.ID, 2); sid != tab.SID {
		t.Errorf("the restart did not carry the conversation: sid %s, want %s", sid, tab.SID)
	}
	wt.mu.Lock()
	got, gen := append([]string(nil), wt.args...), wt.gen
	wt.mu.Unlock()
	if gen != 2 {
		t.Errorf("one request made %d generations", gen)
	}
	for _, want := range []string{"reranker=mock/mock-1", "judge=mock/mock-1"} {
		if i := slices.Index(got, want); i < 1 || got[i-1] != "--role-model" {
			t.Errorf("the restart's arguments %q lack --role-model %s", got, want)
		}
	}

	// The catalogue's "choose for the session" (role default) is the session's own model: alone it moves in place, without a restart.
	r.json("POST", "/api/sessions/"+tab.ID+"/model", wire.ModelRequest{Roles: map[string]string{"default": "mock/mock-1"}}, 200, &res)
	if res.Restarted {
		t.Error("the session's own model changed with a restart, when it moves in place")
	}
	r.waitEv(tab.ID, "sys", map[string]any{"text": "model: mock/mock-1 (the conversation carries over; the prompt cache starts over)"})
	if sid := r.waitForSID(tab.ID, 2); sid != tab.SID {
		t.Errorf("an in-place model change restarted the session: sid %s, want %s", sid, tab.SID)
	}

	// The main agent's model beside the service roles' models: one restart carries --model and every role.
	r.json("POST", "/api/sessions/"+tab.ID+"/model", wire.ModelRequest{Roles: map[string]string{"default": "mock/mock-1", "judge": "mock/mock-1"}}, 200, &res)
	if !res.Restarted {
		t.Error("the main agent's model with a role's did not restart the session")
	}
	if sid := r.waitForSID(tab.ID, 3); sid != tab.SID {
		t.Errorf("the combined restart did not carry the conversation: sid %s, want %s", sid, tab.SID)
	}
	wt.mu.Lock()
	got, gen = append([]string(nil), wt.args...), wt.gen
	wt.mu.Unlock()
	if gen != 3 {
		t.Errorf("the combined change made %d generations", gen)
	}
	if i := slices.Index(got, "--model"); i < 0 || i+1 >= len(got) || got[i+1] != "mock/mock-1" {
		t.Errorf("the combined restart's arguments %q lack --model mock/mock-1", got)
	}
	if i := slices.Index(got, "judge=mock/mock-1"); i < 1 || got[i-1] != "--role-model" {
		t.Errorf("the combined restart's arguments %q lack --role-model judge=mock/mock-1", got)
	}

	// A role that is not a service role, or an empty model, changes nothing.
	if code, _ := r.do("POST", "/api/sessions/"+tab.ID+"/model", wire.ModelRequest{Roles: map[string]string{"tester": "mock/mock-1"}}); code != 422 {
		t.Errorf("a role that is not a service role = %d", code)
	}
	if code, _ := r.do("POST", "/api/sessions/"+tab.ID+"/model", wire.ModelRequest{Roles: map[string]string{"default": " "}}); code != 422 {
		t.Errorf("an empty model for the session = %d", code)
	}
	if code, _ := r.do("POST", "/api/sessions/"+tab.ID+"/model", wire.ModelRequest{Roles: map[string]string{"reranker": " "}}); code != 422 {
		t.Errorf("an empty model = %d", code)
	}
}
