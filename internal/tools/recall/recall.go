// Package recall implements the tool that pages folded context back in.
//
// Compaction is only acceptable because it is reversible: spine lines point at
// turn ranges, truncated tool output points at blob handles, and this tool
// resolves both. Without it a lossy summary would be a one-way door.
package recall

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/anemos-labs/sleipnir/internal/core"
	"github.com/anemos-labs/sleipnir/internal/kv"
	"github.com/anemos-labs/sleipnir/internal/perm"
	"github.com/anemos-labs/sleipnir/internal/tools"
)

// Tool is the recall tool.
type Tool struct {
	Archive *kv.Archive
	// Past opens the archive of an agent of an earlier session of this project: session is "last" or a session id, agent an agent
	// id or "" for the agent the person talked to. It returns the archive and the agent key its turns are under. Nil: recall reads
	// this session only.
	Past func(session, agent string) (*kv.Archive, string, error)
	// PastSearch searches the turns of the most recent earlier sessions of this project together (session "all"): agent as in
	// Past. It returns at most limit hits, each scoped by its session's id, and how many sessions it searched. Nil: session
	// "all" is refused.
	PastSearch func(agent, query string, limit int) ([]kv.Hit, int, error)
}

// New returns a recall tool over an archive.
func New(a *kv.Archive) *Tool { return &Tool{Archive: a} }

const schema = `{"type":"object","properties":{
"turns":{"type":"string","description":"turn range from a history line, e.g. t12-t19"},
"handle":{"type":"string","description":"handle of truncated output, e.g. out_ab12cd34"},
"query":{"type":"string","description":"search words in your archived turns"},
"agent":{"type":"string","description":"another agent's id, to read its turns instead of yours (e.g. a child agent's, auth-tests-1)"},
"session":{"type":"string","description":"an earlier session of this project: last, or its id; all (with query) searches every recent one"},
"offset":{"type":"integer","description":"next byte offset for a handle, one turn or one result"},
"limit":{"type":"integer","description":"page budget in bytes"}}}`

// Spec implements tools.Tool.
func (t *Tool) Spec() core.ToolSpec {
	return core.ToolSpec{
		Name: "recall",
		Description: "Retrieve context that was folded out of your prompt. Use turns=\"t12-t19\" to reopen a range " +
			"listed in <history>; handle=\"out_…\" to page through truncated tool output; query=\"words\" to search " +
			"your archived turns. Output is capped; narrow the range or page with offset/limit. " +
			"To ask what another agent found or decided, add agent=\"auth-tests-1\" (another agent of this session, such as a child you started) or session=\"last\" " +
			"(an earlier session of this project; agent defaults to the one the person talked to) to turns or query. " +
			"session=\"all\" with query searches the recent earlier sessions of this project together, for what was " +
			"decided or tried before when you do not know which session it was in.",
		InputSchema: json.RawMessage(schema),
		ReadOnly:    true,
	}
}

type input struct {
	Turns   string `json:"turns"`
	Handle  string `json:"handle"`
	Query   string `json:"query"`
	Offset  int    `json:"offset"`
	Limit   int    `json:"limit"`
	Agent   string `json:"agent"`
	Session string `json:"session"`
}

// source is whose turns a call reads: an archive, the agent key in it, and the arguments that name it again in a hint.
type source struct {
	ar    *kv.Archive
	agent string
	args  string
}

// Run implements tools.Tool.
func (t *Tool) Run(ctx context.Context, c *tools.Call) (*tools.Result, error) {
	env := c.Env.Defaults()
	var in input
	if err := json.Unmarshal(c.Input, &in); err != nil {
		return tools.Errorf("invalid arguments: %v", err), nil
	}
	in.Turns = strings.TrimSpace(in.Turns)
	in.Handle = strings.TrimSpace(in.Handle)
	in.Query = strings.TrimSpace(in.Query)
	// The policy is asked before anything is read: a rule that denies recall, or asks about it, holds for every source.
	if d := env.Perm.Check(ctx, perm.Request{Agent: env.Agent, Role: env.Role, Tool: "recall", Input: c.Input, Summary: recallSummary(in)}); !d.Allow {
		reason := strings.TrimSpace(d.Reason)
		if reason == "" {
			reason = "not allowed by the permission policy"
		}
		return tools.Errorf("permission denied (recall): %s", reason), nil
	}
	selectors := 0
	for _, value := range []string{in.Turns, in.Handle, in.Query} {
		if value != "" {
			selectors++
		}
	}
	if selectors != 1 {
		return tools.Errorf("give exactly one of: turns, handle, query"), nil
	}
	limit := in.Limit
	if limit < 0 {
		return tools.Errorf("limit cannot be negative; use a positive byte count or omit it for the default"), nil
	}
	if limit == 0 || limit > env.Limits.MaxOutputChars {
		limit = env.Limits.MaxOutputChars
	}
	if in.Handle != "" {
		agent := strings.TrimSpace(in.Agent)
		if strings.TrimSpace(in.Session) != "" || (agent != "" && agent != env.Agent) {
			return tools.Errorf("a handle is your own: page it without agent or session"), nil
		}
		return t.handle(env, in, limit), nil
	}
	if in.Turns != "" && in.Offset < 0 {
		return tools.Errorf("byte offset %d cannot be negative; start at 0 or use the offset from the preceding page", in.Offset), nil
	}
	if in.Query != "" && in.Offset != 0 {
		return tools.Errorf("offset cannot page search results; omit it or use turns to read a matching turn"), nil
	}
	if strings.TrimSpace(in.Session) == "all" {
		return t.searchAll(in, limit, env.Limits.MaxOutputChars), nil
	}
	if in.Turns != "" {
		return t.turns(env, in, limit), nil
	}
	src, bad := t.source(env, in)
	if bad != nil {
		return bad, nil
	}
	return t.search(src, in, limit, env.Limits.MaxOutputChars), nil
}

// recallSummary says what a recall call reads, for a question about it.
func recallSummary(in input) string {
	what := "recall"
	switch {
	case in.Handle != "":
		what += " handle " + in.Handle
	case in.Turns != "":
		what += " turns " + in.Turns
	case in.Query != "":
		what += " " + strconv.Quote(in.Query)
	}
	if a := strings.TrimSpace(in.Agent); a != "" {
		what += " of agent " + a
	}
	if s := strings.TrimSpace(in.Session); s != "" {
		what += " in session " + s
	}
	return what
}

// source resolves agent and session to the turns a call reads: the caller's own by default.
func (t *Tool) source(env *tools.Env, in input) (source, *tools.Result) {
	agent, session := strings.TrimSpace(in.Agent), strings.TrimSpace(in.Session)
	if session != "" {
		if t.Past == nil {
			return source{}, tools.Errorf("earlier sessions cannot be read here")
		}
		ar, key, err := t.Past(session, agent)
		if err != nil {
			return source{}, tools.Errorf("%v", err)
		}
		args := fmt.Sprintf(", session=%q", session)
		if agent != "" {
			args += fmt.Sprintf(", agent=%q", agent)
		}
		return source{ar: ar, agent: key, args: args}, nil
	}
	if agent == "" || agent == env.Agent {
		return source{ar: t.Archive, agent: env.Agent}, nil
	}
	if t.Archive.Len(agent) == 0 {
		return source{}, tools.Errorf("no archived turns of an agent %q in this session: use an agent's id as the agent tool's status or your live view shows it", cleanID(agent))
	}
	return source{ar: t.Archive, agent: agent, args: fmt.Sprintf(", agent=%q", agent)}, nil
}

// cleanID is an agent id as given, cut short, for a refusal.
func cleanID(s string) string {
	if r := []rune(s); len(r) > 40 {
		return string(r[:40]) + "…"
	}
	return s
}

// maxHandleBytes bounds the result a handle reads back: far more than a tool result is kept.
const maxHandleBytes = 256 << 20

// pageBoundary rounds a byte offset down only if a valid rune crosses it.
func pageBoundary(raw []byte, pos int) int {
	if pos < len(raw) && !utf8.RuneStart(raw[pos]) {
		for i := pos - 1; i >= 0 && pos-i < utf8.UTFMax; i-- {
			if _, size := utf8.DecodeRune(raw[i:]); i+size > pos {
				return i
			}
		}
	}
	return pos
}

// handle pages the original blob by byte offset, copying only the requested page.
func (t *Tool) handle(env *tools.Env, in input, limit int) *tools.Result {
	ref, _, ok := env.Handles.Resolve(in.Handle)
	if !ok || env.Blobs == nil {
		return tools.Errorf("unknown handle %q", in.Handle)
	}
	raw, err := env.Blobs.GetMax(ref, maxHandleBytes) // the store's file may have been swapped for a far larger one
	if err != nil {
		return tools.Errorf("handle %s is no longer available", in.Handle)
	}
	off := in.Offset
	if off < 0 || off > len(raw) {
		return tools.Errorf("byte offset %d is outside this handle; use an offset from 0 to %d", off, len(raw))
	}
	off = pageBoundary(raw, off)
	end := pageBoundary(raw, off+min(limit, len(raw)-off))
	if end == off && off < len(raw) {
		_, size := utf8.DecodeRune(raw[off:])
		end += size
	}
	out := strings.ToValidUTF8(string(raw[off:end]), "�")
	if end < len(raw) {
		out += fmt.Sprintf("\n[bytes %d-%d of %d; call again with offset=%d]", off, end, len(raw), end)
	}
	// A page is returned as-is: it is already the size the model asked for.
	return &tools.Result{Text: out}
}

// resultRef matches "t13.7": the 7th tool result of turn 13, the form the mask and
// excerpt placeholders in the thread name.
var resultRef = regexp.MustCompile(`(?i)^\s*t?(\d+)\s*[.#]\s*(\d+)\s*$`)

// maxRangeTurns bounds how many archived turns one call reads. The output is capped
// at the limit anyway; reading a whole archive to show its first page would only cost
// memory (S47). The budget in bytes follows the output limit.
const maxRangeTurns = 64

// turns validates the requested page before opening a potentially large archive.
func (t *Tool) turns(env *tools.Env, in input, limit int) *tools.Result {
	spec := in.Turns
	if m := resultRef.FindStringSubmatch(spec); m != nil {
		return t.result(env, in, m, limit)
	}
	from, to, err := parseRange(spec)
	if err != nil {
		return tools.Errorf("bad turn range %q (use e.g. t12-t19, or t13.7 for one tool result)", spec)
	}
	if from != to && in.Offset != 0 {
		return tools.Errorf("offset requires a single turn or result, not a turn range")
	}
	src, bad := t.source(env, in)
	if bad != nil {
		return bad
	}
	got, more, err := src.ar.RangeLimit(src.agent, from, to, maxRangeTurns, 4*limit)
	if err != nil {
		return tools.Errorf("archive read failed: %v", err)
	}
	if len(got) == 0 {
		return tools.Errorf("no archived turns in %s%s", spec, src.nearby(from))
	}
	if from == to {
		return archivePage(src, got[0], nil, in.Offset, limit)
	}
	// The archive read budget can cover more turns than fit on the page.
	// Keep later turns whole so the next range never skips a partial turn.
	var out strings.Builder
	shown := 0
	for _, turn := range got {
		page, partial, err := kv.FormatArchivePage(turn, nil, 0, limit)
		if err != nil {
			return tools.Errorf("%v", err)
		}
		if shown > 0 && (partial || len(page) > limit-out.Len()) {
			break
		}
		out.WriteString(page)
		shown++
		if partial {
			fmt.Fprintf(&out, "\n… [truncated; finish with turns=\"t%d\"%s, offset=%d]", turn.ID, src.args, len(page))
			break
		}
	}
	if shown < len(got) || more {
		next := got[shown-1].ID + 1
		if shown < len(got) {
			next = got[shown].ID
		}
		fmt.Fprintf(&out, "\n[the range holds more turns: call again with turns=\"t%d-t%d\"%s]", next, to, src.args)
	}
	return &tools.Result{Text: out.String()}
}

// result serves "t13.7": one tool result of one archived turn, in full up to the limit.
func (t *Tool) result(env *tools.Env, in input, m []string, limit int) *tools.Result {
	id, err1 := strconv.ParseInt(m[1], 10, 64)
	idx, err2 := strconv.Atoi(m[2])
	if err1 != nil || err2 != nil {
		return tools.Errorf("bad tool result reference %q (use e.g. t13.7)", in.Turns)
	}
	src, bad := t.source(env, in)
	if bad != nil {
		return bad
	}
	got, err := src.ar.Range(src.agent, core.TurnID(id), core.TurnID(id))
	if err != nil {
		return tools.Errorf("archive read failed: %v", err)
	}
	if len(got) == 0 {
		return tools.Errorf("no archived turn t%d%s", id, src.nearby(core.TurnID(id)))
	}
	return archivePage(src, got[0], &idx, in.Offset, limit)
}

// nearby adds available turn references to a miss in a nonempty archive.
func (src source) nearby(id core.TurnID) string {
	var refs []string
	for _, turn := range src.ar.NearbyTurns(src.agent, id) {
		refs = append(refs, fmt.Sprintf("t%d", turn))
	}
	if len(refs) == 0 {
		return ""
	}
	return "; nearby turns: " + strings.Join(refs, ", ")
}

// archivePage keeps the source selectors in the next request, including for a child or past session.
func archivePage(src source, turn core.Turn, idx *int, offset, limit int) *tools.Result {
	text, more, err := kv.FormatArchivePage(turn, idx, offset, limit)
	if err != nil {
		return tools.Errorf("%v", err)
	}
	if more {
		spec := fmt.Sprintf("t%d", turn.ID)
		if idx != nil {
			spec += fmt.Sprintf(".%d", *idx)
		}
		text += fmt.Sprintf("\n… [truncated; call again with turns=%q%s, offset=%d]", spec, src.args, offset+len(text))
	}
	return &tools.Result{Text: text}
}

// search returns ranked hits from a single archive.
func (t *Tool) search(src source, in input, limit, ceiling int) *tools.Result {
	hits := src.ar.Search(src.agent, in.Query, 8)
	if len(hits) == 0 {
		if src.args != "" {
			return &tools.Result{Text: "no matches in " + src.agent + "'s archived turns"}
		}
		return &tools.Result{Text: "no matches in your archived turns"}
	}
	hint := fmt.Sprintf("Use recall(turns=\"tN\"%s) to read a hit in full.", src.args)
	return searchPage(hits, limit, ceiling, hint)
}

// searchAll serves session="all": a query over the recent earlier sessions of this project, ranked together.
func (t *Tool) searchAll(in input, limit, ceiling int) *tools.Result {
	if t.PastSearch == nil {
		return tools.Errorf("earlier sessions cannot be read here")
	}
	if in.Query == "" {
		return tools.Errorf("session=\"all\" takes a query; read a hit with turns and the session id it names")
	}
	agent := strings.TrimSpace(in.Agent)
	hits, n, err := t.PastSearch(agent, in.Query, 8)
	if err != nil {
		return tools.Errorf("%v", err)
	}
	if n == 0 {
		return &tools.Result{Text: "no earlier sessions of this project to search"}
	}
	scope := "the most recent earlier session"
	if n > 1 {
		scope = fmt.Sprintf("the %d most recent earlier sessions", n)
	}
	if len(hits) == 0 {
		return &tools.Result{Text: "no matches in " + scope + " of this project"}
	}
	args := ""
	if agent != "" {
		args = fmt.Sprintf(", agent=%q", agent)
	}
	hint := fmt.Sprintf("Searched %s. Use recall(turns=\"tN\", session=\"ID\"%s) to read a hit in full.", scope, args)
	return searchPage(hits, limit, ceiling, hint)
}

// searchPage budgets whole ranked rows, leaving navigation hints outside the byte limit.
func searchPage(hits []kv.Hit, limit, ceiling int, hint string) *tools.Result {
	var sb strings.Builder
	for i, h := range hits {
		prefix := ""
		if h.Scope != "" {
			prefix = "session " + h.Scope + " "
		}
		unit := "terms"
		if h.Score == 1 {
			unit = "term"
		}
		row := fmt.Sprintf("%st%d (%d %s): …%s…\n", prefix, h.Turn, h.Score, unit, h.Snippet)
		if sb.Len()+len(row) > limit {
			if sb.Len()+len(row) > ceiling {
				fmt.Fprintf(&sb, "[preview omitted at %d-byte output cap; next hit: %st%d]\n", ceiling, prefix, h.Turn)
				break
			}
			if i == 0 {
				return tools.Errorf("first search hit needs %d bytes; increase limit or omit it", len(row))
			}
			fmt.Fprintf(&sb, "[showing %d of %d hits; increase limit for more]\n", i, len(hits))
			break
		}
		sb.WriteString(row)
	}
	sb.WriteString(hint)
	return &tools.Result{Text: sb.String()}
}

func parseRange(s string) (core.TurnID, core.TurnID, error) {
	for _, sep := range []string{"-", "–", "—", ":"} {
		if a, b, ok := strings.Cut(s, sep); ok {
			from, err1 := kv.ParseTurnID(a)
			to, err2 := kv.ParseTurnID(b)
			if err1 != nil || err2 != nil || to < from {
				return 0, 0, fmt.Errorf("bad range")
			}
			return from, to, nil
		}
	}
	id, err := kv.ParseTurnID(s)
	return id, id, err
}
