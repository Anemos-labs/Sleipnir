// Package memtool is the model's long-term memory: short lists of notes that memory.Load puts in the shared layer of later
// sessions, in three scopes, and a search over them, the lessons of earlier goals and the agent's archived turns.
//
//   - user notes (~/.sleipnir/MEMORY.md) are shown in every project: how the user likes things done, a fact about their machine
//     or accounts;
//   - project notes are shown only in that project: a fact about this code base, a lesson that cost time here. The harness keeps
//     them under its state directory, keyed by the project's root (Files.Project), so nothing is written into the repository and
//     no trust is needed. The file an earlier version kept in the repository (.sleipnir/MEMORY.local.md, git-ignored by the
//     .sleipnir/.gitignore it wrote) is still read when the project is trusted (Files.Legacy), and listed and searched here, but
//     no longer written;
//   - session notes (Files.Session, in the session's directory) live with one session: its agents share them through list and
//     search at once, and they are shown again when the session is resumed.
//
// The search action ranks what it finds by meaning when the session has an embeddings model (and a reranker), by keyword otherwise
// (lessons.Search, Searcher). With scope code it searches the agent's working tree instead (Searcher.Code, internal/codeindex):
// code found by what it does, so an agent need not grep blindly for a name it does not know yet.
//
// What keeps it safe and small:
//   - a note is one line of at most MaxNoteRunes, with control characters removed; the file holds at most MaxNotes notes and
//     MaxBytes bytes. A full memory is not a silent loss and not a dead end: the answer lists the notes by number and asks the
//     model to remove or merge before it adds;
//   - a change is not put to the person: the file is the harness's own, never a path the model chose, so it is not judged as a write
//     to ~/.sleipnir. The permission engine still sees the change with the exact note in its summary, so a deny rule (memory) refuses
//     it and an ask rule (memory) puts each one to the person again. Instead the change is announced: the result's Meta says what
//     changed (MetaChange), the web interface counts it on the Memory item of the left bar, and the Memory page shows the note to
//     keep, edit or remove;
//   - the file says that its notes are the model's own and may be wrong; the user's instructions win.
//
// The prompt of the running session does not change when a note is saved (the shared layer is built at the start), so saving
// costs no cache; the note is there from the next session (a session note: from the session's resumption), and list and search
// find it at once.
package memtool

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/anemos-labs/sleipnir/internal/config"
	"github.com/anemos-labs/sleipnir/internal/core"
	"github.com/anemos-labs/sleipnir/internal/kv"
	"github.com/anemos-labs/sleipnir/internal/lessons"
	"github.com/anemos-labs/sleipnir/internal/perm"
	"github.com/anemos-labs/sleipnir/internal/tools"
)

const (
	// MaxNotes, MaxNoteRunes and MaxBytes are ceilings for memory only: a note is kept whole, on one line with its runs of
	// whitespace collapsed, and never cut. (Notes the
	// prompt cannot carry whole go the way of any long instructions section: the context policy archives the overflow.)
	MaxNotes     = 1000
	MaxNoteRunes = 1 << 14
	MaxBytes     = 1 << 20
	// header is plain text, not an HTML comment: the instruction loader removes comments, and this line must reach the model.
	header = "Notes the agent saved with its memory tool. They may be wrong or out of date; the user's own instructions win."
)

// MetaChange is the key of a result's Meta that says the call changed the notes: "added" or "removed". A UI counts it as news.
const MetaChange = "memory_change"

// Scopes of a note, and ScopeCode, the scope of a search of the code.
const (
	ScopeUser    = "user"
	ScopeProject = "project"
	ScopeSession = "session"
	ScopeCode    = "code"
)

// Files are the notes files of a session's memory tool, absolute paths; "" is a scope the session does not have.
type Files struct {
	// User is the user's notes (~/.sleipnir/MEMORY.md).
	User string
	// Project is the project's notes, kept by the harness outside the repository (<state>/projects/<key>/MEMORY.md).
	Project string
	// Legacy is the project's notes file of an earlier version, inside the repository (.sleipnir/MEMORY.local.md), set only for a
	// trusted project: listed and searched, never written.
	Legacy string
	// Session is the session's notes (<session directory>/MEMORY.md).
	Session string
	// State is the state directory, which holds the locks that keep two processes from changing one notes file at once
	// (LockNotes); "" orders the changes of this process alone.
	State string
}

// Tool is the memory tool over the user's notes file and, when known, the project's and the session's.
type Tool struct {
	path, project string
	// projectInRepo marks a project notes file inside the repository (NewScoped): it is git-ignored and refused through a link, and
	// saving is told of each change.
	projectInRepo   bool
	legacy, session string
	// state is the state directory of the notes files' locks (Files.State).
	state string
	// noProject is why scope project is refused when project is "" (WithoutProject); empty is the generic reason.
	noProject string
	// saving is called before a note of an in-repository project file is added or removed, and the function it returns once the
	// notes file changed (nil tells nobody).
	saving func() (saved func())
	search *Searcher
}

// New returns the tool for the user's notes file at path (the directory is created on the first note), without project notes.
func New(path string) *Tool { return &Tool{path: path} }

// NewScoped returns the tool over the user's notes at userPath and a project's notes file inside its repository at projectPath
// ("" for none: scope project is then refused with the reason), as an earlier version kept them.
func NewScoped(userPath, projectPath string) *Tool {
	return &Tool{path: userPath, project: projectPath, projectInRepo: projectPath != ""}
}

// NewFiles returns the tool over the notes files f.
func NewFiles(f Files) *Tool {
	return &Tool{path: f.User, project: f.Project, legacy: f.Legacy, session: f.Session, state: f.State}
}

// WithoutProject sets why this session keeps no project notes, the reason a call with scope project is refused (the project is
// not trusted, there is no project), and returns t. It has no effect on a tool that has a project notes file.
func (t *Tool) WithoutProject(why string) *Tool {
	t.noProject = strings.TrimSpace(why)
	return t
}

// OnProjectSave has fn called before each add or remove of a note in a project notes file inside the repository (NewScoped), and the
// function fn returns called once the write changed the notes file; it returns t.
func (t *Tool) OnProjectSave(fn func() func()) *Tool {
	t.saving = fn
	return t
}

// WithSearch gives the search action what it searches besides the notes and how it ranks, and returns t. Without it a search
// covers the notes alone, by keyword.
func (t *Tool) WithSearch(s *Searcher) *Tool {
	t.search = s
	return t
}

// Searcher is what the search action reads besides the notes, and the models that rank by meaning. Every field is optional.
type Searcher struct {
	// Lessons are the lessons of earlier goals (internal/lessons).
	Lessons func() ([]lessons.Lesson, error)
	// Archive finds the archived turns of an agent of this session that match query, by keyword, at most k.
	Archive func(agent, query string, k int) []kv.Hit
	// Emb and RR rank by meaning (lessons.Search); nil ranks by keyword.
	Emb lessons.Embedder
	RR  lessons.Reranker
	// Cache keeps the vectors of the notes for the session.
	Cache *lessons.VecCache
	// After is called once each search is done (to charge what the endpoints reported).
	After func()
	// Code searches the working tree at root for query, by meaning when it can (internal/codeindex), and returns the answer;
	// nil leaves scope code refused.
	Code func(ctx context.Context, root, query string) (string, error)
}

// Off returns the tool of a session started without the global memory: the same spec, so the tool list does not change, and every
// call answers that the memory is off, reading and writing nothing; a search of the code, which reads no memory, still works when
// WithSearch gives it a Searcher with Code.
func Off() *Tool { return &Tool{} }

// offText is what every call of the tool says in a session without the global memory.
const offText = "the global memory is off in this session (it was started with --no-memory): notes are neither shown nor saved"

const schema = `{"type":"object","properties":{` +
	`"action":{"type":"string","enum":["search","add","remove","list"]},` +
	`"scope":{"type":"string","enum":["user","project","session","code"],"description":"user (default): every project. project: this project only. session: this session only. code: search this repository's code"},` +
	`"text":{"type":"string","description":"add: the note, one fact in one sentence. remove: a few words that only that note contains"},` +
	`"query":{"type":"string","description":"search: what you want to know, in words"}},"required":["action"]}`

// Spec implements tools.Tool.
func (*Tool) Spec() core.ToolSpec {
	return core.ToolSpec{
		Name: perm.ToolMemory,
		Description: "Your long-term memory. search it when a task starts and before you grep for how something is done here: query finds " +
			"your notes, lessons from earlier goals and your archived turns, ranked by meaning; with scope code it finds the code that does what query says. " +
			"add a note when you learn something lasting, in one of three scopes: user (the default) for every project (how the user wants things done, a fact about their setup); " +
			"project for this project only (a fact about this code base, a mistake not to repeat here); session for this session only, shared with its other agents and kept when it is resumed. " +
			"Notes are shown at the start of later sessions. One fact per note, at most " + strconv.Itoa(MaxNoteRunes) + " characters. Never save task progress, anything the code or the project files already say, or secrets. " +
			"remove a note that is wrong or stale; list shows them all by scope. The user sees each change and can edit or remove it.",
		InputSchema: json.RawMessage(schema),
	}
}

type input struct {
	Action string `json:"action"`
	Scope  string `json:"scope"`
	Text   string `json:"text"`
	Query  string `json:"query"`
}

// Run implements tools.Tool.
func (t *Tool) Run(ctx context.Context, c *tools.Call) (*tools.Result, error) {
	var in input
	if err := json.Unmarshal(c.Input, &in); err != nil {
		return tools.Errorf("invalid arguments: %v", err), nil
	}
	if in.Scope == ScopeCode {
		if in.Action != "search" {
			return tools.Errorf(`scope code is for action search: notes are saved with scope user, project or session`), nil
		}
		return t.searchCode(ctx, c, in)
	}
	if t.path == "" {
		return &tools.Result{Text: offText}, nil
	}
	if in.Action == "search" {
		return t.searchAll(ctx, c, in)
	}
	if in.Action == "list" && in.Scope == "" {
		return t.listAll()
	}
	file := t.path
	switch in.Scope {
	case "", ScopeUser:
		in.Scope = ScopeUser
	case ScopeProject:
		if t.project == "" {
			if t.legacy != "" && in.Action == "list" {
				return t.listLegacy()
			}
			why := t.noProject
			if why == "" {
				why = "it has no project"
			}
			return tools.Errorf("this session keeps no project notes (%s). Save the note with scope user instead, naming the project in it", why), nil
		}
		file = t.project
	case ScopeSession:
		if t.session == "" {
			return tools.Errorf("this session keeps no session notes (it has no session directory). Save the note with scope project or user"), nil
		}
		file = t.session
	default:
		return tools.Errorf(`scope is "user", "project" or "session"`), nil
	}
	f := &Tool{path: file, state: t.state}
	inRepo := in.Scope == ScopeProject && t.projectInRepo
	if inRepo {
		if err := CheckProjectPath(file); err != nil {
			return tools.Errorf("memory: %v", err), nil
		}
	}
	notes, err := f.read()
	if err != nil {
		return tools.Errorf("memory: %v", err), nil
	}
	if in.Scope == ScopeProject && in.Action == "list" && t.legacy != "" {
		res, err := f.run(ctx, c, in, notes, inRepo)
		if err == nil && res != nil && !res.IsError {
			if old, lerr := t.listLegacy(); lerr == nil && old != nil && !old.IsError && old.Text != noLegacy {
				res.Text += "\n\n" + old.Text
			}
		}
		return res, err
	}
	var saved func()
	if inRepo && t.saving != nil && (in.Action == "add" || in.Action == "remove") {
		saved = t.saving()
	}
	res, err := f.run(ctx, c, in, notes, inRepo)
	if in.Scope == ScopeProject && in.Action == "remove" && t.legacy != "" && res != nil && res.IsError && strings.HasPrefix(res.Text, "no note contains") {
		if old, _ := ReadNotes(t.legacy); slices.ContainsFunc(old, func(n string) bool { return strings.Contains(strings.ToLower(n), strings.ToLower(clean(in.Text))) }) {
			return tools.Errorf("that note is in the repository's %s, where an earlier version kept project notes; the tool no longer writes there: the person edits it on the Memory page or in the file", legacyName), nil
		}
	}
	if saved != nil && err == nil && res != nil && !res.IsError && res.Meta[MetaChange] != nil {
		saved()
	}
	return res, err
}

// legacyName is how the project's notes file of an earlier version is named to the model.
const legacyName = ".sleipnir/MEMORY.local.md"

// noLegacy is listLegacy's answer when that file holds no note.
const noLegacy = "no notes in " + legacyName

// listLegacy lists the notes of the project's notes file of an earlier version, labelled.
func (t *Tool) listLegacy() (*tools.Result, error) {
	notes, err := t.legacyNotes()
	if err != nil {
		return tools.Errorf("memory: %v", err), nil
	}
	if len(notes) == 0 {
		return &tools.Result{Text: noLegacy}, nil
	}
	return &tools.Result{Text: "project notes in the repository (" + legacyName + ", where an earlier version kept them; read only here):\n" + numbered(notes)}, nil
}

// legacyNotes reads the project's notes file of an earlier version (none without one), refusing it through a link.
func (t *Tool) legacyNotes() ([]string, error) {
	if t.legacy == "" {
		return nil, nil
	}
	if err := CheckProjectPath(t.legacy); err != nil {
		return nil, err
	}
	return ReadNotes(t.legacy)
}

// scopeFile is one scope's notes file as list and search label it.
type scopeFile struct {
	scope, heading, path string
	legacy               bool
}

// files are t's notes files by scope, in the order list shows them: user, project (and its earlier file), session.
func (t *Tool) files() []scopeFile {
	out := []scopeFile{{scope: ScopeUser, heading: "user notes (every project):", path: t.path}}
	if t.project != "" {
		out = append(out, scopeFile{scope: ScopeProject, heading: "project notes (this project):", path: t.project})
	}
	if t.legacy != "" {
		out = append(out, scopeFile{scope: ScopeProject, heading: "project notes in the repository (" + legacyName + ", where an earlier version kept them; read only here):", path: t.legacy, legacy: true})
	}
	if t.session != "" {
		out = append(out, scopeFile{scope: ScopeSession, heading: "session notes (this session):", path: t.session})
	}
	return out
}

// readScope reads the notes of one scope's file.
func (t *Tool) readScope(f scopeFile) ([]string, error) {
	if f.legacy || (f.scope == ScopeProject && t.projectInRepo) {
		if err := CheckProjectPath(f.path); err != nil {
			return nil, err
		}
	}
	return ReadNotes(f.path)
}

// listAll lists the notes of every scope the session has, user first; a session with the user's notes alone lists them unlabelled.
func (t *Tool) listAll() (*tools.Result, error) {
	fs := t.files()
	if len(fs) == 1 {
		user, err := t.read()
		if err != nil {
			return tools.Errorf("memory: %v", err), nil
		}
		if len(user) == 0 {
			return &tools.Result{Text: "no notes yet"}, nil
		}
		return &tools.Result{Text: numbered(user)}, nil
	}
	var b strings.Builder
	found := false
	for i, f := range fs {
		notes, err := t.readScope(f)
		if err != nil {
			return tools.Errorf("memory: %v", err), nil
		}
		if f.legacy && len(notes) == 0 {
			continue // an empty earlier file is not worth a heading
		}
		found = found || len(notes) > 0
		if i > 0 {
			b.WriteString("\n\n")
		}
		b.WriteString(f.heading + "\n")
		if len(notes) == 0 {
			b.WriteString("(none)")
		} else {
			b.WriteString(numbered(notes))
		}
	}
	if !found {
		return &tools.Result{Text: "no notes yet"}, nil
	}
	return &tools.Result{Text: b.String()}, nil
}

// Bounds of a search's answer.
const (
	searchHits      = 8   // hits an answer lists
	searchTurns     = 8   // archived turns a search takes from the archive's keyword search
	maxHitRunes     = 600 // runes of one hit's text in the answer
	maxSearchLesson = lessons.MaxLessons
)

// searchCode answers the search action with scope code: the calling agent's working tree (its root, else its directory) searched
// for the query. The permission engine is asked as for a grep of that tree, so the rules that keep an agent out of a directory keep
// this search out of it too.
func (t *Tool) searchCode(ctx context.Context, c *tools.Call, in input) (*tools.Result, error) {
	if t.search == nil || t.search.Code == nil {
		return tools.Errorf("this session cannot search code by meaning (its memory plugin has no code search); use grep"), nil
	}
	q := strings.TrimSpace(in.Query)
	if q == "" {
		q = strings.TrimSpace(in.Text)
	}
	if q == "" {
		return tools.Errorf(`give "query": what the code you are looking for does, in words or names`), nil
	}
	root := c.Env.Root
	if root == "" {
		root = c.Env.Cwd
	}
	if root == "" {
		return tools.Errorf("this agent has no working directory to search"), nil
	}
	d := c.Env.Perm.Check(ctx, perm.Request{
		Agent: c.Env.Agent, Role: c.Env.Role, Tool: "grep", Input: c.Input, Paths: []string{root}, Risk: perm.RiskLow,
		Summary: "search the code in " + root + " for " + strconv.Quote(clean(q)),
	})
	if !d.Allow {
		reason := strings.TrimSpace(d.Reason)
		if reason == "" {
			reason = "not allowed by the permission policy"
		}
		return tools.Errorf("permission denied (search the code): %s", reason), nil
	}
	text, err := t.search.Code(ctx, root, q)
	if t.search.After != nil {
		t.search.After()
	}
	if err != nil {
		return tools.Errorf("code search: %v", err), nil
	}
	return &tools.Result{Text: text}, nil
}

// searchAll answers the search action: the notes of every scope (or of the one asked for), and with no scope the lessons and the
// calling agent's archived turns, ranked together by lessons.Search.
func (t *Tool) searchAll(ctx context.Context, c *tools.Call, in input) (*tools.Result, error) {
	q := strings.TrimSpace(in.Query)
	if q == "" {
		q = strings.TrimSpace(in.Text)
	}
	if q == "" {
		return tools.Errorf(`give "query": what you want to know, in words`), nil
	}
	switch in.Scope {
	case "", ScopeUser, ScopeProject, ScopeSession:
	default:
		return tools.Errorf(`scope is "user", "project" or "session"`), nil
	}
	var docs []lessons.Doc
	notes := 0
	for _, f := range t.files() {
		if in.Scope != "" && f.scope != in.Scope {
			continue
		}
		ns, err := t.readScope(f)
		if err != nil {
			continue // one unreadable file does not hide the others; list says what is wrong with it
		}
		for _, n := range ns {
			docs = append(docs, lessons.Doc{Kind: "note", Label: f.scope, Text: n})
		}
		notes += len(ns)
	}
	s := t.search
	if s == nil {
		s = &Searcher{}
	}
	nLessons, turns := 0, false
	if in.Scope == "" && s.Lessons != nil {
		if ls, err := s.Lessons(); err == nil {
			for _, l := range ls[:min(len(ls), maxSearchLesson)] {
				docs = append(docs, lessons.Doc{Kind: "lesson", Label: l.Kind, Text: l.Text, Vec: l.Vec})
			}
			nLessons = len(ls)
		}
	}
	if in.Scope == "" && s.Archive != nil && c.Env.Agent != "" {
		turns = true
		for _, h := range s.Archive(c.Env.Agent, q, searchTurns) {
			docs = append(docs, lessons.Doc{Kind: "turn", Label: fmt.Sprintf("t%d", h.Turn), Text: h.Snippet})
		}
	}
	hits, info, err := lessons.Search(ctx, q, docs, lessons.SearchOptions{Emb: s.Emb, RR: s.RR, Cache: s.Cache, K: searchHits})
	if s.After != nil {
		s.After()
	}
	if err != nil {
		return tools.Errorf("memory search: %v", err), nil
	}
	how := "by keyword"
	switch {
	case info.Semantic && info.Reranked:
		how = "by meaning and a reranker"
	case info.Semantic:
		how = "by meaning"
	case info.Reranked:
		how = "by keyword and a reranker"
	}
	what := fmt.Sprintf("%d notes", notes)
	if in.Scope != "" {
		what = fmt.Sprintf("%d %s notes", notes, in.Scope)
	} else {
		what += fmt.Sprintf(", %d lessons", nLessons)
		if turns {
			what += " and your archived turns"
		}
	}
	var b strings.Builder
	if len(hits) == 0 {
		fmt.Fprintf(&b, "nothing in memory matches (searched %s, ranked %s)", what, how)
	} else {
		fmt.Fprintf(&b, "%d found in %s, ranked %s:\n", len(hits), what, how)
		turnHit := ""
		for i, h := range hits {
			text := h.Text
			if r := []rune(text); len(r) > maxHitRunes {
				text = string(r[:maxHitRunes]) + "…"
			}
			fmt.Fprintf(&b, "%d. [%s, %s] %s\n", i+1, h.Kind, h.Label, text)
			if h.Kind == "turn" && turnHit == "" {
				turnHit = h.Label
			}
		}
		if turnHit != "" {
			fmt.Fprintf(&b, "Read a turn in full with recall(turns=%q).", turnHit)
		}
	}
	if info.Fallback != "" {
		b.WriteString("\n(" + info.Fallback + ")")
	}
	return &tools.Result{Text: strings.TrimRight(b.String(), "\n")}, nil
}

// run carries out one action on the notes of t's one file; inRepo says it is a project's file inside the repository, which the
// first note git-ignores.
func (t *Tool) run(ctx context.Context, c *tools.Call, in input, notes []string, inRepo bool) (*tools.Result, error) {
	switch in.Action {
	case "list":
		if len(notes) == 0 {
			return &tools.Result{Text: "no " + in.Scope + " notes yet"}, nil
		}
		return &tools.Result{Text: numbered(notes)}, nil
	case "add":
		note := clean(in.Text)
		switch {
		case note == "":
			return tools.Errorf(`give the note in "text": one fact in one sentence`), nil
		case utf8.RuneCountInString(note) > MaxNoteRunes:
			return tools.Errorf("that note is %d characters; the limit is %d. Say it shorter, or as two notes", utf8.RuneCountInString(note), MaxNoteRunes), nil
		}
		for _, n := range notes {
			if strings.EqualFold(n, note) {
				return &tools.Result{Text: "already saved"}, nil
			}
		}
		if len(notes) >= MaxNotes || size(append(notes, note)) > MaxBytes {
			return tools.Errorf("memory is full (%d notes). Remove or merge notes that are stale or say the same thing (action remove), then add again:\n%s", len(notes), numbered(notes)), nil
		}
		what, msg := "remember: ", "saved; it will be in front of you from the next session on"
		switch in.Scope {
		case ScopeProject:
			what, msg = "remember for this project: ", "saved for this project; it will be in front of you from the next session in it on"
		case ScopeSession:
			what, msg = "remember for this session: ", "saved for this session; list and search find it now, and it is in front of you again when the session is resumed"
		}
		if inRepo {
			msg = "saved for this project; it will be in front of you from the next session on, when the project is trusted"
		}
		if r := t.authorize(ctx, c, what+note); r != nil {
			return r, nil
		}
		if inRepo {
			if err := CheckProjectPath(t.path); err != nil {
				return tools.Errorf("memory: %v", err), nil
			}
			if err := ignoreBeside(t.path); err != nil {
				return tools.Errorf("memory: %v", err), nil
			}
		}
		return t.write(notes, append(slices.Clone(notes), note), msg, "added")
	case "remove":
		key := strings.ToLower(clean(in.Text))
		if utf8.RuneCountInString(key) < 3 {
			return tools.Errorf(`give "text": a few words that only the note to remove contains (see action list)`), nil
		}
		var keep, gone []string
		for _, n := range notes {
			if strings.Contains(strings.ToLower(n), key) {
				gone = append(gone, n)
			} else {
				keep = append(keep, n)
			}
		}
		switch {
		case len(gone) == 0:
			return tools.Errorf("no note contains %q:\n%s", key, numbered(notes)), nil
		case len(gone) > 1 && len(gone) == len(notes) && len(notes) > 1:
			return tools.Errorf("%q matches every note; use words that only one contains:\n%s", key, numbered(notes)), nil
		}
		if r := t.authorize(ctx, c, "forget: "+strings.Join(gone, " | ")); r != nil {
			return r, nil
		}
		if inRepo {
			if err := CheckProjectPath(t.path); err != nil { // again: the parent may have become a link while the person was asked
				return tools.Errorf("memory: %v", err), nil
			}
		}
		return t.write(notes, keep, fmt.Sprintf("removed %d note(s)", len(gone)), "removed")
	}
	return tools.Errorf(`action is "search", "add", "remove" or "list"`), nil
}

// authorize asks the permission engine about one change. The request names no path: the file is the tool's own, so the
// protection of ~/.sleipnir and .sleipnir (which guards what an agent could write there to steer later sessions) does not ask about
// it, and only the person's rules for the memory tool decide.
func (t *Tool) authorize(ctx context.Context, c *tools.Call, summary string) *tools.Result {
	d := c.Env.Perm.Check(ctx, perm.Request{
		Agent: c.Env.Agent, Role: c.Env.Role, Tool: perm.ToolMemory, Summary: summary, Input: c.Input,
	})
	if d.Allow {
		return nil
	}
	reason := strings.TrimSpace(d.Reason)
	if reason == "" {
		reason = "not allowed by the permission policy"
	}
	return tools.Errorf("permission denied (%s): %s", summary, reason)
}

// clean makes s one line of single-spaced words without control characters.
func clean(s string) string {
	return strings.Join(strings.Fields(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) && !unicode.IsSpace(r) {
			return -1
		}
		return r
	}, s)), " ")
}

// numbered formats notes as a one-based numbered list without a final newline.
func numbered(notes []string) string {
	var b strings.Builder
	for i, n := range notes {
		fmt.Fprintf(&b, "%d. %s\n", i+1, n)
	}
	return strings.TrimRight(b.String(), "\n")
}

// size estimates serialized note bytes from the header and per-note overhead.
func size(notes []string) int {
	n := len(header) + 1
	for _, s := range notes {
		n += len(s) + 3
	}
	return n
}

// read returns the notes of the tool's file.
func (t *Tool) read() ([]string, error) { return ReadNotes(t.path) }

// write replaces the tool's file with notes, made from was, and answers msg with the count; the answer's Meta[MetaChange] is change
// (added or removed). The file is read again under its lock
// first (the Memory page of the web interface, /memory and the agents of other sessions change the same file): when it no longer
// holds was, nothing is written and the model is told to look again. The lock is not held while the person is asked, so a page's
// write never waits on an answer.
func (t *Tool) write(was, notes []string, msg, change string) (*tools.Result, error) {
	unlock, notice := LockNotes(t.state, t.path)
	defer unlock()
	if cur, err := ReadNotes(t.path); err != nil || !slices.Equal(cur, was) {
		return tools.Errorf("the notes changed meanwhile (the person or another session edited them); nothing was saved: list them and try again"), nil
	}
	if err := WriteNotes(t.path, notes); err != nil {
		return tools.Errorf("%v", err), nil
	}
	text := fmt.Sprintf("%s (%d notes)", msg, len(notes))
	if notice != "" {
		text += "\n" + notice
	}
	return &tools.Result{Text: text, Meta: map[string]any{MetaChange: change}}, nil
}

// LockNotes takes the lock of the notes file at path for one read-modify-write, in this process and across processes
// (config.SharedWriteLock, its lock file under the state directory state), and returns the function that gives it back. A lock
// another process holds too long, or one that cannot be taken at all, does not hang the caller: it goes on under the lock of this
// process alone, and notice says so, for the person to be told; it is "" when the lock was had.
func LockNotes(state, path string) (unlock func(), notice string) {
	unlock, err := config.SharedWriteLock(state, path)
	if err != nil {
		notice = "notice: " + err.Error() + "; the change was made without it, so a note another Sleipnir process saved to the same file at this moment may be lost"
	}
	return unlock, notice
}

// ReadNotes returns the notes of the file at path: its lines that start with "- ". A missing file holds none.
func ReadNotes(path string) ([]string, error) {
	_, notes, err := LoadNotes(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	return notes, err
}

// MaxFileBytes bounds what is read of a notes file. The tool writes at most MaxBytes; a file longer than this was not written as
// notes, and reading it all (a link to an endless device, say) would only cost memory.
const MaxFileBytes = 2 << 20

// LoadNotes reads the notes file at path: its bytes and its notes. A missing file holds none; anything but a regular file of at
// most MaxFileBytes is an error (fs.ErrNotExist for a missing one).
func LoadNotes(path string) ([]byte, []string, error) {
	return loadNotes(func() (*os.File, os.FileInfo, error) {
		fi, err := os.Stat(path)
		if err != nil || !fi.Mode().IsRegular() {
			return nil, fi, err
		}
		f, err := os.OpenFile(path, os.O_RDONLY|noWait, 0)
		return f, fi, err
	})
}

// LoadNotesIn is LoadNotes for rel inside the directory root: rel is resolved within root, so no link in it leads outside.
func LoadNotesIn(root, rel string) ([]byte, []string, error) {
	r, err := os.OpenRoot(root)
	if err != nil {
		return nil, nil, err
	}
	defer r.Close()
	return loadNotes(func() (*os.File, os.FileInfo, error) {
		fi, err := r.Stat(rel)
		if err != nil || !fi.Mode().IsRegular() {
			return nil, fi, err
		}
		f, err := r.OpenFile(rel, os.O_RDONLY|noWait, 0)
		return f, fi, err
	})
}

// loadNotes reads what open opens (nil when the stat it made shows no regular file), bounded.
func loadNotes(open func() (*os.File, os.FileInfo, error)) ([]byte, []string, error) {
	f, fi, err := open()
	if err != nil {
		return nil, nil, err
	}
	if f == nil {
		return nil, nil, fmt.Errorf("the notes file is not a regular file (%v)", fi.Mode().Type())
	}
	defer f.Close()
	if st, err := f.Stat(); err != nil || !st.Mode().IsRegular() {
		return nil, nil, errors.New("the notes file is not a regular file")
	}
	b, err := io.ReadAll(io.LimitReader(f, MaxFileBytes+1))
	if err != nil {
		return nil, nil, err
	}
	if len(b) > MaxFileBytes {
		return nil, nil, fmt.Errorf("the notes file is larger than %d bytes", MaxFileBytes)
	}
	var notes []string
	for _, l := range strings.Split(string(b), "\n") {
		if n, ok := strings.CutPrefix(l, "- "); ok && strings.TrimSpace(n) != "" {
			notes = append(notes, strings.TrimSpace(n))
		}
	}
	return b, notes, nil
}

// CheckNotes returns notes as the tool would keep them, for an editor that replaces the whole list: each note made one line of
// single-spaced words without control characters, empty ones dropped and repeats (ignoring case) kept once. A note over
// MaxNoteRunes, more than MaxNotes notes or more than MaxBytes in all is an error that says which limit was passed.
func CheckNotes(notes []string) ([]string, error) {
	return CheckEdit(nil, notes)
}

// CheckEdit is CheckNotes for an edit of the notes prev the file holds now: what the file already breaks is no reason to refuse
// an edit that does not make it worse. A note over MaxNoteRunes that prev already has is kept as it is, and more than MaxNotes notes
// or MaxBytes in all is refused only when the edit grows past what prev has, so a file written by hand past the limits can still
// have a note removed or corrected.
func CheckEdit(prev, notes []string) ([]string, error) { return CheckEditKeeping(prev, notes, nil) }

// CheckEditKeeping is CheckEdit where kept[i] marks notes[i] as one of prev's notes left as it is: it is written back byte for
// byte (it is not cleaned), even when it repeats another note, and is never refused for its length. Only the notes an edit
// brings are cleaned and checked.
func CheckEditKeeping(prev, notes []string, kept []bool) ([]string, error) {
	had := map[string]bool{}
	for _, n := range prev {
		had[strings.ToLower(clean(n))] = true
	}
	out := make([]string, 0, len(notes))
	seen := map[string]bool{}
	for i, n := range notes {
		keep := i < len(kept) && kept[i]
		key := clean(n)
		if !keep {
			n = key
		}
		key = strings.ToLower(key)
		// A kept note goes back whatever it repeats: prev may hold notes that differ only in case or spacing, and a save that
		// leaves them in place must not drop one. Only what the edit brings is checked for repeats.
		if !keep && (key == "" || seen[key]) {
			continue
		}
		if c := utf8.RuneCountInString(n); !keep && c > MaxNoteRunes && !had[key] {
			return nil, fmt.Errorf("note %d is %d characters; the limit is %d", i+1, c, MaxNoteRunes)
		}
		seen[key] = true
		out = append(out, n)
	}
	if len(out) > MaxNotes && len(out) > len(had) {
		return nil, fmt.Errorf("%d notes; the memory holds at most %d", len(out), MaxNotes)
	}
	if size(out) > MaxBytes && size(out) > size(prev) {
		return nil, fmt.Errorf("the notes come to %d bytes; the memory holds at most %d", size(out), MaxBytes)
	}
	return out, nil
}

// WriteNotes replaces the notes of the file at path with notes, one "- " line each, atomically and readable by the user only; the
// directory is created when it is missing. The other lines of the file (its header, headings and text written by hand) are kept
// where they are: the notes take the place of the first note line, or follow the text when it has none. A new file starts with the
// header.
func WriteNotes(path string, notes []string) error {
	old, err := readRegular(path)
	if err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("memory: %w", err)
	}
	var b strings.Builder
	put := func() {
		for _, n := range notes {
			b.WriteString("- " + n + "\n")
		}
	}
	if strings.TrimSpace(string(old)) == "" {
		b.WriteString(header + "\n")
		put()
	} else {
		placed := false
		for _, l := range strings.Split(strings.TrimRight(string(old), "\n"), "\n") {
			if n, ok := strings.CutPrefix(l, "- "); ok && strings.TrimSpace(n) != "" {
				if !placed {
					put()
					placed = true
				}
				continue
			}
			b.WriteString(l + "\n")
		}
		if !placed {
			put()
		}
	}
	if b.Len() > MaxFileBytes { // text written by hand counts too: a file over this would not be read again
		return fmt.Errorf("memory: the notes file would be %d bytes, over the %d-byte ceiling of a notes file (its text besides the notes counts too); nothing was saved", b.Len(), MaxFileBytes)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("memory: %w", err)
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".memory-*")
	if err != nil {
		return fmt.Errorf("memory: %w", err)
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.WriteString(b.String()); err != nil {
		tmp.Close()
		return fmt.Errorf("memory: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("memory: %w", err)
	}
	if err := os.Chmod(tmp.Name(), 0o600); err != nil {
		return fmt.Errorf("memory: %w", err)
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return fmt.Errorf("memory: %w", err)
	}
	return nil
}

// CheckProjectPath refuses a project's notes file at path that a link would send elsewhere: its directory (.sleipnir), the file
// or the .gitignore beside it being a symbolic link. The project is the repository's to shape, and its notes are written without
// a question, so they are written only where they appear to be.
func CheckProjectPath(path string) error {
	dir := filepath.Dir(path)
	for _, q := range []string{dir, path, filepath.Join(dir, ".gitignore")} {
		if fi, err := os.Lstat(q); err == nil && fi.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("%s is a link: the project's notes are not written through it", filepath.Base(q))
		}
	}
	return nil
}

// WriteProjectNotes is WriteNotes for a project's notes file: the .gitignore beside it keeps the file out of git first. A path a
// link would send elsewhere is refused (CheckProjectPath).
func WriteProjectNotes(path string, notes []string) error {
	if err := CheckProjectPath(path); err != nil {
		return fmt.Errorf("memory: %w", err)
	}
	if err := ignoreBeside(path); err != nil {
		return fmt.Errorf("memory: %w", err)
	}
	return WriteNotes(path, notes)
}

// ignoreLineMatches judges one line of a .gitignore against a file name in its directory, as git does: leading blanks are part of
// the pattern and trailing ones are not, a backslash escapes a leading ! or #, a pattern ending in / names directories only, one
// with a / inside names a path below the directory, and a leading **/ matches in any directory, this one too. sure is false for a
// line it cannot judge (a malformed pattern).
func ignoreLineMatches(line, name string) (match, neg, sure bool) {
	line = strings.TrimSuffix(line, "\r")
	for strings.HasSuffix(line, " ") && !strings.HasSuffix(line, "\\ ") {
		line = line[:len(line)-1]
	}
	if line == "" || line[0] == '#' {
		return false, false, true
	}
	if neg = line[0] == '!'; neg {
		line = line[1:]
	}
	if strings.HasPrefix(line, "\\!") || strings.HasPrefix(line, "\\#") {
		line = line[1:]
	}
	if line == "" || strings.HasSuffix(line, "/") {
		return false, neg, true
	}
	line = strings.TrimPrefix(line, "/")
	for strings.HasPrefix(line, "**/") {
		line = line[3:]
	}
	if strings.Contains(line, "/") {
		return false, neg, true
	}
	ok, err := path.Match(line, name)
	if err != nil {
		return false, neg, false
	}
	return ok, neg, true
}

// readRegular reads the file at path, which must be a regular file: a FIFO planted there is refused at once instead of holding
// the caller (and the notes lock) until something writes to it.
func readRegular(path string) ([]byte, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|noWait, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if fi, err := f.Stat(); err != nil || !fi.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular file", path)
	}
	return io.ReadAll(f)
}

// ignoreBeside makes git ignore the notes file at p with a .gitignore in its directory: created when missing, and given the
// file's name when it does not ignore it yet (the last line whose pattern matches the name decides, as in git). A .gitignore the tool
// creates lists itself too, so the directory leaves no untracked file behind: a run with --commit needs a clean checkout, and
// a resumed one was refused for it.
func ignoreBeside(p string) error {
	dir, name := filepath.Dir(p), filepath.Base(p)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	gi := filepath.Join(dir, ".gitignore")
	b, err := readRegular(gi)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	if os.IsNotExist(err) {
		return os.WriteFile(gi, []byte(".gitignore\n"+name+"\n"), 0o644)
	}
	// The last line about the name decides, as in git: a later "!name" undoes an earlier "name", and the name is then
	// listed again at the end.
	// A pattern counts as well as the name itself: "*.md" ignores it, and a later "!*.md" includes it again.
	// A line read wrong only ever adds the name once more: a pattern this cannot judge does not count as ignoring it, and a
	// negation it cannot judge counts as taking it back.
	ignored := false
	for _, l := range strings.Split(string(b), "\n") {
		match, neg, sure := ignoreLineMatches(l, name)
		switch {
		case sure && match:
			ignored = !neg
		case !sure && neg:
			ignored = false
		}
	}
	if ignored {
		return nil
	}
	f, err := os.OpenFile(gi, os.O_APPEND|os.O_CREATE|os.O_WRONLY|noWait, 0o644)
	if err != nil {
		return err
	}
	line := name + "\n"
	if len(b) > 0 && !strings.HasSuffix(string(b), "\n") {
		line = "\n" + line
	}
	if _, err := f.WriteString(line); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}
