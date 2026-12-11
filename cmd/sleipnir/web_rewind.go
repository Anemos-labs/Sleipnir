package main

// Rewind and fork from a person's message (POST /api/sessions/{id}/rewind). Each message the person sent carries its point in the
// session's log (wire.Say.Point): the sequence number of the first event that belongs to it. From that point:
//
//   - plan says what a rewind would do: the checkpoint whose restore puts the files back as they were before the message (the
//     workspace's restore does that, with its preview, confirmation and safety checkpoint), and whether the conversation before
//     the message is empty;
//   - conversation starts the tab again on a copy of the log up to the point (session.ForkLog), resumed: the conversation of the
//     agent the person talks to is the one before the message, empty before the first. The session it leaves stays recorded, and Resume reaches it again;
//   - fork opens a new tab on such a copy, and this one runs on.

import (
	"context"
	"encoding/json"
	"net/http"
	"path/filepath"

	"github.com/anemos-labs/sleipnir/internal/events"
	"github.com/anemos-labs/sleipnir/internal/session"
	"github.com/anemos-labs/sleipnir/internal/web"
	"github.com/anemos-labs/sleipnir/internal/web/wire"
)

// logPoint is the point a message sent now takes in s's log: the sequence number the next event gets.
func logPoint(s *session.Session) uint64 {
	if s == nil || s.Log == nil {
		return 0
	}
	return s.Log.Seq() + 1
}

// rewindRoute registers POST /api/sessions/{id}/rewind.
func (h *webHostImpl) rewindRoute(srv *web.Server) {
	h.tabRoute(srv, "POST /api/sessions/{id}/rewind", web.RouteOpts{}, func(w http.ResponseWriter, r *http.Request, t *webTab) {
		var body wire.RewindRequest
		if !web.DecodeJSON(w, r, &body) {
			return
		}
		res, err := t.rewind(r.Context(), body)
		if err != nil {
			writeErr(w, err)
			return
		}
		ok(w, res)
	})
}

// rewind does what a RewindRequest asks; see the file's comment.
func (t *webTab) rewind(ctx context.Context, req wire.RewindRequest) (any, error) {
	s := t.session()
	t.mu.Lock()
	gen, starting := t.gen, t.starting || t.restarting
	t.mu.Unlock()
	switch {
	case s == nil || starting:
		return nil, werr(http.StatusConflict, "busy", "the session is starting: try again when it has started")
	case req.Gen != 0 && req.Gen != gen:
		return nil, werr(http.StatusConflict, "stale", "the session was started again since that message was shown: rewind from the conversation as it is now")
	case req.Point == 0 && req.What != "fork" || req.Point > logPoint(s):
		return nil, werr(http.StatusNotFound, "no_point", "that message has no place in this session's log")
	}
	if err := s.Log.Flush(); err != nil {
		return nil, werr(http.StatusInternalServerError, "log", "the session's log could not be written: "+clip(err.Error(), 300))
	}
	switch req.What {
	case "plan":
		return rewindPlan(s, req.Point), nil
	case "conversation":
		if t.busy() {
			return nil, errTabBusy
		}
		id, dir, fresh, err := forkAt(s, req.Point)
		if err != nil {
			return nil, err
		}
		t.mu.Lock()
		name := t.name
		t.mu.Unlock()
		_ = session.UpdateMeta(dir, func(m *session.Meta) { m.Name = name }) // the session it goes on in keeps its name, in every list
		webAction(s, "rewind", "conversation to "+id)
		text := "Rewound to before " + messageAt(s, req.Point) + ". "
		if fresh {
			text += "That was the first message, so the conversation is empty. "
		}
		t.setOrigin(originLine{text: text + "What was said after it is kept: Resume… in the sidebar reaches it.", continues: s.ID})
		if err := t.restart(ctx, "rewind", []string{"--resume", id}, false); err != nil {
			t.setOrigin(originLine{})
			return nil, err
		}
		return map[string]any{"session": id, "fresh": fresh}, nil
	case "fork":
		if req.Point == 0 { // the whole session: a copy of its log as it is now
			return t.forkTab(ctx, s, logPoint(s), true)
		}
		return t.forkTab(ctx, s, req.Point, false)
	}
	return nil, werr(http.StatusBadRequest, "bad_request", "what is plan, conversation or fork")
}

// originLine is the line that says what a conversation is a fork or a rewind of, and for a fork what the log it copied had spent
// (wire.Say.Carried) and the id of the session whose log it copied (wire.Say.CarriedFrom).
type originLine struct {
	text        string
	carried     float64
	carriedList float64
	from        string
	continues   string // a rewind's: the session it goes on from, which a fork of that session still counts as present
}

// setOrigin keeps the line that says what the tab's next start is a fork or a rewind of: the start shows it where the conversation goes on.
func (t *webTab) setOrigin(o originLine) {
	t.mu.Lock()
	t.origin = o
	t.mu.Unlock()
}

// messageAt quotes the person's message that starts at point in s's log, shortened; "that message" when the log has none.
func messageAt(s *session.Session, point uint64) string {
	said := ""
	_ = events.Scan(filepath.Join(s.Dir, "events.jsonl"), func(e events.Event) error {
		var p struct {
			Text string `json:"text"`
		}
		if said == "" && e.Seq >= point && e.Type == events.TypeUserInput && json.Unmarshal(e.Data, &p) == nil {
			said = oneLineCLI(p.Text, 120)
		}
		return nil
	})
	if said == "" {
		return "that message"
	}
	return "“" + said + "”"
}

// rewindPlan is the plan of a rewind to point: the checkpoint whose restore puts back every file changed since (checkpointFrom), and
// whether the conversation before it is empty (no turn of the agent the person talks to precedes it).
func rewindPlan(s *session.Session, point uint64) wire.RewindPlan {
	plan := wire.RewindPlan{Fresh: true}
	if cp := checkpointFrom(s, point); cp != "" {
		if _, n, refused, err := filesPlan(s, cp); err != nil || n+refused > 0 {
			plan.Ckpt = cpUI(cp)
		}
	}
	_ = events.Scan(filepath.Join(s.Dir, "events.jsonl"), func(e events.Event) error {
		if e.Seq < point && e.Type == events.TypeTurnAppend && e.Agent == session.RootAgent {
			plan.Fresh = false
		}
		return nil
	})
	return plan
}

// cpUI is the page's name of a checkpoint of the store (cp_0003 is c03), as the workspace names it.
func cpUI(id string) string {
	n := 0
	for _, c := range id[min(len(id), 3):] {
		if c < '0' || c > '9' {
			return id
		}
		n = n*10 + int(c-'0')
	}
	if len(id) < 4 || id[:3] != "cp_" || n <= 0 {
		return id
	}
	if n < 10 {
		return "c0" + itoaInt(n)
	}
	return "c" + itoaInt(n)
}

// itoaInt formats a non-negative int.
func itoaInt(n int) string {
	if n == 0 {
		return "0"
	}
	var d []byte
	for ; n > 0; n /= 10 {
		d = append([]byte{byte('0' + n%10)}, d...)
	}
	return string(d)
}

// forkAt copies s's log up to point into a new recorded session whose snapshot holds the conversation before point (fresh: it is empty),
// with the permissions s has now and its name, and returns its id and directory.
func forkAt(s *session.Session, point uint64) (id, dir string, fresh bool, err error) {
	s.SavePermissions()
	if err := s.Log.Flush(); err != nil {
		return "", "", false, werr(http.StatusInternalServerError, "log", "the session's log could not be written: "+clip(err.Error(), 300))
	}
	id, dir, fresh, err = session.ForkLog(s.Home(), s.Dir, point)
	if err != nil {
		return "", "", false, werr(http.StatusConflict, "fork", clip(err.Error(), 300))
	}
	if m, err := session.LoadMeta(s.Dir); err == nil && m.Name != "" {
		_ = session.UpdateMeta(dir, func(n *session.Meta) { n.Name = m.Name }) // the conversation it goes on is named as the one it left
	}
	return id, dir, fresh, nil
}

// forkTab opens a new tab that continues from point, with the flags this session runs with (and what was allowed while it ran,
// which is raised as a resume raises it), in the same folder. whole says point is the end of the log: the fork carries the whole
// conversation, and its origin line says so instead of naming a message.
func (t *webTab) forkTab(ctx context.Context, s *session.Session, point uint64, whole bool) (any, error) {
	id, dir, fresh, err := forkAt(s, point)
	if err != nil {
		return nil, err
	}
	args, err := restartArgs(s, []string{"--resume", id}, false)
	if err != nil {
		return nil, werr(http.StatusBadRequest, "bad_flags", clip(err.Error(), 400))
	}
	args = append(args, "--cwd", s.Cwd())
	f, err := parseChatFlags(args)
	if err != nil {
		return nil, werr(http.StatusBadRequest, "bad_flags", clip(err.Error(), 400))
	}
	p := raised(f, baselineOfSession(s), cleanDir(s.Cwd()))
	if err := authorize(ctx, "fork:"+t.id+":"+d16(p), p.reasons()); err != nil {
		return nil, err
	}
	t.mu.Lock()
	name := t.name
	t.mu.Unlock()
	nt, err := t.h.addTab(clip(name, 40)+" fork", s.Cwd(), t.h.base)
	if err != nil {
		return nil, err
	}
	webAction(s, "fork", "to tab "+nt.id)
	text := "A fork of " + name + ", from just before " + messageAt(s, point) + ". "
	switch {
	case whole && fresh:
		text = "A fork of " + name + ", which had no finished turn yet, so this conversation starts empty. "
	case whole:
		text = "A fork of " + name + ", with its whole conversation. "
	case fresh:
		text += "That was its first message, so this conversation starts empty. "
	}
	carried := session.Summarize(eventsPath(dir)) // what the copy had spent: the fork's figures include it, the source's too
	nt.setOrigin(originLine{text: text + "The folder is the same one, and " + name + " runs on.", carried: carried.CostUSD, carriedList: carried.ListUSD, from: s.ID})
	spec := startSpec{args: args, name: nt.name}
	t.h.track(func() { _ = nt.startGen(spec) })
	return map[string]any{"tab": nt.Summary(), "fresh": fresh}, nil
}
