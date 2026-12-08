package main

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/anemos-labs/sleipnir/internal/perm"
	"github.com/anemos-labs/sleipnir/internal/provider/mock"
	"github.com/anemos-labs/sleipnir/internal/web/wire"
)

// A line that waits for the turn can be sent now (it reaches the running turn as a steer), taken back (its whole text comes back for
// the message box) or dropped, and /queue lists, drops and clears the lines as the terminal's chat does. A slash line cannot steer;
// a line that is gone is 404.
func TestWebHostQueuedLinesSendNowEditAndDrop(t *testing.T) {
	project := webWorld(t)
	m, base := newWebModel(t, sayScript("ok"))
	r := newWebRig(t, soloDefaults(project), base)
	tab := r.ready("")
	q := "/api/sessions/" + tab.ID + "/queue/"
	m.hold("slow")
	r.json("POST", "/api/sessions/"+tab.ID+"/messages", wire.MessageRequest{Text: "slow one"}, 200, nil)
	r.waitEv(tab.ID, "turn", map[string]any{"s": "start"})
	var a, b, c wire.SendResult
	r.json("POST", "/api/sessions/"+tab.ID+"/messages", wire.MessageRequest{Text: "second line\nwith more"}, 200, &a)
	r.json("POST", "/api/sessions/"+tab.ID+"/messages", wire.MessageRequest{Text: "third"}, 200, &b)
	r.json("POST", "/api/sessions/"+tab.ID+"/messages", wire.MessageRequest{Text: "fourth"}, 200, &c)
	var cmd wire.CommandResult
	r.json("POST", "/api/sessions/"+tab.ID+"/command", wire.CommandRequest{Line: "/budget 3"}, 200, &cmd)
	if !a.Queued || !b.Queued || !c.Queued || !strings.HasPrefix(cmd.Output, "queued") {
		t.Fatalf("queued %+v %+v %+v %+v", a, b, c, cmd)
	}
	var kinds []string
	r.waitFor("meta with four queued lines and their kinds", func(f frame) bool {
		var mf wire.MetaFrame
		if f.event != "meta" || json.Unmarshal(f.data, &mf) != nil || mf.Patch.Queued == nil || len(*mf.Patch.Queued) != 4 {
			return false
		}
		kinds = nil
		for _, l := range *mf.Patch.Queued {
			kinds = append(kinds, l.Kind)
		}
		return true
	})
	if strings.Join(kinds, ",") != "message,message,message,command" {
		t.Errorf("kinds %v", kinds)
	}

	var list wire.CommandResult
	r.json("POST", "/api/sessions/"+tab.ID+"/command", wire.CommandRequest{Line: "/queue"}, 200, &list)
	for _, want := range []string{"queued (4)", "1. second line", "3. fourth", "4. /budget 3"} {
		if !strings.Contains(list.Output, want) {
			t.Errorf("/queue lacks %q:\n%s", want, list.Output)
		}
	}

	// send now: the turn is told at once, as /steer tells it
	var now wire.QueuedDrop
	r.json("POST", q+b.ID+"/now", nil, 200, &now)
	if !now.Steered || now.Text != "third" || now.Kind != "message" {
		t.Errorf("send now %+v", now)
	}
	r.waitEv(tab.ID, "steer", map[string]any{"text": "third"})

	// the command cannot steer; the edit takes the whole line back; a line taken is gone
	var cmdID string
	for _, l := range *r.h.tab(tab.ID).meta().Queued {
		if l.Kind == "command" {
			cmdID = l.ID
		}
	}
	if code, body := r.do("POST", q+cmdID+"/now", nil); code != 409 || !strings.Contains(string(body), "not_message") {
		t.Errorf("a command sent now = %d %s", code, body)
	}
	var edit wire.QueuedDrop
	r.json("DELETE", q+a.ID, nil, 200, &edit)
	if edit.Text != "second line\nwith more" {
		t.Errorf("the edit took back %q", edit.Text)
	}
	if code, body := r.do("DELETE", q+a.ID, nil); code != 404 || !strings.Contains(string(body), "not_queued") {
		t.Errorf("a line taken twice = %d %s", code, body)
	}
	if code, _ := r.do("DELETE", q+"nope", nil); code != 400 {
		t.Errorf("a bad id = %d", code)
	}

	// /queue drop and clear, numbered as /queue lists them
	r.json("POST", "/api/sessions/"+tab.ID+"/command", wire.CommandRequest{Line: "/queue drop 2"}, 200, &list)
	if !strings.Contains(list.Output, "dropped 2: /budget 3") {
		t.Errorf("/queue drop 2: %s", list.Output)
	}
	r.json("POST", "/api/sessions/"+tab.ID+"/command", wire.CommandRequest{Line: "/queue clear"}, 200, &list)
	if !strings.Contains(list.Output, "cleared the queue (1 line)") {
		t.Errorf("/queue clear: %s", list.Output)
	}
	if n := len(*r.h.tab(tab.ID).meta().Queued); n != 0 {
		t.Errorf("%d lines still queued", n)
	}

	m.release("slow")
	r.waitEv(tab.ID, "turn", map[string]any{"s": "end"})
	time.Sleep(100 * time.Millisecond)
	if m.asked("second line") >= 0 || m.asked("fourth") >= 0 {
		t.Errorf("a line taken out of the queue reached the model: %q", m.seen)
	}
}

// A queued message sent now when nothing runs starts its turn at once: the line does not wait, and the model reads it. The idle
// case is driven on the tab directly (a message sent to an idle tab runs at once, so nothing would otherwise wait in its queue).
func TestWebHostSendNowStartsATurnWhenIdle(t *testing.T) {
	project := webWorld(t)
	m, base := newWebModel(t, sayScript("ok"))
	r := newWebRig(t, soloDefaults(project), base)
	tab := r.ready("")
	wt := r.h.tab(tab.ID)
	q := "/api/sessions/" + tab.ID + "/queue/"
	// the tab is idle: nothing runs and nothing waits, so a line the page holds is delivered by its own turn at once
	wt.mu.Lock()
	idleID := "q999"
	wt.queue = append(wt.queue, queued{id: idleID, text: "idle one", prompt: "idle one", display: "idle one", echo: true})
	wt.mu.Unlock()
	idle, err := wt.SendQueuedNow(context.Background(), idleID)
	if err != nil {
		t.Fatalf("send now on an idle tab: %v", err)
	}
	if idle.Steered {
		t.Errorf("an idle send now steered: %+v", idle)
	}
	if !idle.Started {
		t.Errorf("an idle send now did not say it started: %+v", idle)
	}
	for i := 0; i < 200 && m.asked("idle one") < 0; i++ {
		time.Sleep(20 * time.Millisecond)
	}
	if m.asked("idle one") < 0 {
		t.Errorf("the idle line never reached the model: %q", m.seen)
	}
	// a line whose id is not a queued line's shape is 400; one that is queued but gone is 404
	if code, _ := r.do("POST", q+"nope"+"/now", nil); code != 400 {
		t.Errorf("a bad queued id = %d, want 400", code)
	}
	if code, _ := r.do("POST", q+"q1"+"/now", nil); code != 404 {
		t.Errorf("a line that is not queued = %d, want 404", code)
	}
	// a line queued behind a running turn is steered when sent now (the running case still works)
	m.hold("wait for me")
	r.json("POST", "/api/sessions/"+tab.ID+"/messages", wire.MessageRequest{Text: "wait for me"}, 200, nil)
	// the SECOND turn's start, not the idle case's: the frame log is scanned from the beginning, and the idle turn's start frame
	// is already in it — matching that one returns before this turn runs, and the send-now below then lands in the window
	// between turns, where nothing runs and the queue is not empty yet (neither steered nor started).
	r.waitEvN(2, tab.ID, "turn", map[string]any{"s": "start"})
	var sent wire.SendResult
	r.json("POST", "/api/sessions/"+tab.ID+"/messages", wire.MessageRequest{Text: "second"}, 200, &sent)
	if !sent.Queued {
		t.Fatalf("the line queued behind the turn: %+v", sent)
	}
	var now wire.QueuedDrop
	r.json("POST", q+sent.ID+"/now", nil, 200, &now)
	if !now.Steered || now.Kind != "message" {
		t.Errorf("send now while a turn runs = %+v, want steered", now)
	}
	r.waitEv(tab.ID, "steer", map[string]any{"text": "second"})
	m.release("wait for me")
	r.waitEv(tab.ID, "turn", map[string]any{"s": "end"})
}

// A message sent while the goal's own turn runs reaches that turn as a steer instead of waiting for its end, which for an agent waiting on its children
// can be hours away; the transcript shows its display, the agent reads its text. A slash line still waits, and so does a message sent
// while the judge rules on a turn: no run would read a steer then, so it queues and the goal yields to it.
func TestWebHostAMessageDuringTheGoalsTurnSteersIt(t *testing.T) {
	project := webWorld(t)
	var mu sync.Mutex
	judged := 0
	judging, ruling := make(chan struct{}), make(chan struct{})
	m, base := newWebModel(t, func(c *mock.Call) mock.Reply {
		if strings.Contains(c.System, "You judge whether") {
			if strings.Contains(c.LastUser(), "Your verdict came before any evidence request") {
				return mock.Reply{Text: `{"verdict":"continue","reason":"no build ran","left":["run the build"]}`} // it stands by its verdict
			}
			mu.Lock()
			judged++
			n := judged
			mu.Unlock()
			if n == 1 {
				close(judging)
				<-ruling
				return mock.Reply{Text: `{"verdict":"continue","reason":"no build ran","left":["run the build"]}`}
			}
			return mock.Reply{Text: `{"verdict":"done","reason":"the build ran","left":[]}`}
		}
		return mock.Reply{Text: "working on it"}
	})
	r := newWebRig(t, soloDefaults(project), base)
	tab := r.ready("")
	m.hold("make it build")
	r.json("POST", "/api/sessions/"+tab.ID+"/goal", wire.GoalRequest{Action: "set", Text: "make it build"}, 200, nil)
	r.waitEv(tab.ID, "turn", map[string]any{"s": "start"})
	var res wire.SendResult
	r.json("POST", "/api/sessions/"+tab.ID+"/messages", wire.MessageRequest{Text: "use make, not go build", Display: "[paste]"}, 200, &res)
	if !res.Steered || res.Queued {
		t.Fatalf("a message during the goal's turn = %+v, want steered", res)
	}
	r.waitEv(tab.ID, "steer", map[string]any{"text": "[paste]"})
	var cmd wire.CommandResult
	r.json("POST", "/api/sessions/"+tab.ID+"/command", wire.CommandRequest{Line: "/budget 3"}, 200, &cmd)
	if !strings.HasPrefix(cmd.Output, "queued") {
		t.Errorf("a slash line during the goal's turn: %q", cmd.Output)
	}
	r.json("POST", "/api/sessions/"+tab.ID+"/command", wire.CommandRequest{Line: "/queue clear"}, 200, &cmd)

	m.release("make it build")
	<-judging
	var later wire.SendResult
	r.json("POST", "/api/sessions/"+tab.ID+"/messages", wire.MessageRequest{Text: "while judging"}, 200, &later)
	if later.Steered || !later.Queued {
		t.Errorf("a message while the judge rules = %+v, want queued", later)
	}
	close(ruling)
	r.waitEv(tab.ID, "goal", map[string]any{"s": "met"})
	if m.asked("use make, not go build") < 0 || m.asked("while judging") < 0 {
		t.Errorf("a message never reached the model: %q", m.seen)
	}
}

// The composer's sticky switches ride with every message: during the goal's own turn, a message carrying the switches as they are
// (both off, the session's state) still steers, while one that changes delivery (auto-fix on) waits for the turn to end.
func TestWebHostTheStickySwitchesStillSteer(t *testing.T) {
	project := webWorld(t)
	m, base := newWebModel(t, func(c *mock.Call) mock.Reply {
		if strings.Contains(c.System, "You judge whether") {
			return mock.Reply{Text: `{"verdict":"done","reason":"done","left":[]}`}
		}
		return mock.Reply{Text: "working on it"}
	})
	r := newWebRig(t, soloDefaults(project), base)
	tab := r.ready("")
	m.hold("make it build")
	r.json("POST", "/api/sessions/"+tab.ID+"/goal", wire.GoalRequest{Action: "set", Text: "make it build"}, 200, nil)
	r.waitEv(tab.ID, "turn", map[string]any{"s": "start"})
	off := false
	var res wire.SendResult
	r.json("POST", "/api/sessions/"+tab.ID+"/messages", wire.MessageRequest{Text: "use make, not go build", AutoFix: &off, AutoMerge: &off}, 200, &res)
	if !res.Steered || res.Queued {
		t.Fatalf("a message carrying the unchanged switches = %+v, want steered", res)
	}
	on := true
	var later wire.SendResult
	r.json("POST", "/api/sessions/"+tab.ID+"/messages", wire.MessageRequest{Text: "and turn auto-fix on", AutoFix: &on}, 200, &later)
	if later.Steered || !later.Queued {
		t.Errorf("a message that changes delivery = %+v, want queued", later)
	}
	m.release("make it build")
	r.waitEv(tab.ID, "goal", map[string]any{"s": "met"})
	if m.asked("use make, not go build") < 0 {
		t.Errorf("the steered message never reached the model")
	}
}

// A queued message that would change the delivery state cannot be sent now: a steer joins the running turn and never reaches the
// dispatch that applies the switches, so the message is retained for its own turn. A message that changes nothing steers.
func TestWebHostSendNowKeepsTheItemThatChangesDelivery(t *testing.T) {
	project := webWorld(t)
	m, base := newWebModel(t, func(c *mock.Call) mock.Reply {
		if strings.Contains(c.System, "You judge whether") {
			return mock.Reply{Text: `{"verdict":"done","reason":"done","left":[]}`}
		}
		return mock.Reply{Text: "working on it"}
	})
	base.Config.Permissions.Git = perm.GitHub
	r := newWebRig(t, soloDefaults(project), base)
	tab := r.ready("")
	q := "/api/sessions/" + tab.ID + "/queue/"
	m.hold("slow one")
	r.json("POST", "/api/sessions/"+tab.ID+"/messages", wire.MessageRequest{Text: "slow one"}, 200, nil)
	r.waitEv(tab.ID, "turn", map[string]any{"s": "start"})
	// /delivery fix queues behind the turn; a message naming auto-fix on queues behind it, as does a plain one.
	var cmd wire.CommandResult
	r.json("POST", "/api/sessions/"+tab.ID+"/command", wire.CommandRequest{Line: "/delivery fix"}, 200, &cmd)
	if !strings.HasPrefix(cmd.Output, "queued") {
		t.Fatalf("the command queued: %+v", cmd)
	}
	on := true
	var res, plain wire.SendResult
	r.json("POST", "/api/sessions/"+tab.ID+"/messages", wire.MessageRequest{Text: "delivery change", AutoFix: &on}, 200, &res)
	if !res.Queued {
		t.Fatalf("the message queued: %+v", res)
	}
	r.json("POST", "/api/sessions/"+tab.ID+"/messages", wire.MessageRequest{Text: "plain line"}, 200, &plain)
	if !plain.Queued {
		t.Fatalf("the plain message queued: %+v", plain)
	}
	// the ids come from the queue listing, which reads the session as it is now
	var list wire.CommandResult
	r.json("POST", "/api/sessions/"+tab.ID+"/command", wire.CommandRequest{Line: "/queue"}, 200, &list)
	ids := map[string]string{}
	for _, l := range *r.h.tab(tab.ID).meta().Queued {
		ids[l.Text] = l.ID
	}
	fixID, plainID := ids["delivery change"], ids["plain line"]
	if fixID == "" || plainID == "" {
		t.Fatalf("the queued lines are not listed: %s", list.Output)
	}
	// the message that would change delivery is retained, not steered: its switches apply when it runs as its own turn
	var now wire.QueuedDrop
	r.json("POST", q+fixID+"/now", nil, 200, &now)
	if now.Steered || now.ID != fixID || now.Started {
		t.Errorf("send now of the delivery-changing message = %+v, want retained, not steered and not started", now)
	}
	// a message that changes nothing steers as before
	var now2 wire.QueuedDrop
	r.json("POST", q+plainID+"/now", nil, 200, &now2)
	if !now2.Steered || now2.ID != plainID {
		t.Errorf("send now of the unchanged message = %+v, want steered", now2)
	}
	r.json("POST", "/api/sessions/"+tab.ID+"/stop", nil, 200, nil)
	m.releaseAll()
}
