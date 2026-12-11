package state

import (
	"strconv"
	"strings"
	"time"

	"github.com/anemos-labs/sleipnir/internal/events"
)

// usageWire is core.Usage as model.response writes it.
type usageWire struct {
	Input     int64 `json:"input_tokens"`
	Read      int64 `json:"cache_read_tokens"`
	Write5m   int64 `json:"cache_write_5m_tokens"`
	Write1h   int64 `json:"cache_write_1h_tokens"`
	Output    int64 `json:"output_tokens"`
	Reasoning int64 `json:"reasoning_tokens"`
}

// tokens bounds every count to [0, maxTokens]: a hostile or broken endpoint's numbers must not overflow a sum.
func (u usageWire) tokens() Tokens {
	c := func(v int64) int64 { return max(0, min(v, maxTokens)) }
	return Tokens{Input: c(u.Input), CacheRead: c(u.Read), CacheWrite: c(u.Write5m) + c(u.Write1h), Output: c(u.Output), Reasoning: c(u.Reasoning)}
}

// requestWire is what model.request records (internal/agent/request.go recordRequest).
type requestWire struct {
	Req      string `json:"req"`
	Agent    string `json:"agent"`
	Role     string `json:"role"`
	Kind     string `json:"kind"`
	Model    string `json:"model"`
	Provider string `json:"provider"`
	Dialect  string `json:"dialect"`
	Sections []struct {
		Name   string `json:"name"`
		Hash   string `json:"hash"`
		Tokens int64  `json:"tokens"`
		BP     bool   `json:"bp"`
	} `json:"sections"`
	ThreadFrom  int64  `json:"thread_from"`
	ThreadTo    int64  `json:"thread_to"`
	Hot         string `json:"hot"`
	CacheKey    string `json:"cache_key"`
	PrefixKey   string `json:"prefix_key"`
	Breakpoints []struct {
		TTL   int64  `json:"ttl"`
		Label string `json:"label"`
	} `json:"breakpoints"`
	SharedBlocks int64  `json:"shared_blocks"`
	SharedTokens int64  `json:"shared_tokens"`
	Tools        int64  `json:"tools"`
	Renderer     string `json:"renderer"`
	Manifest     struct {
		Tools  string   `json:"tools"`
		System []string `json:"system"`
	} `json:"manifest"`
}

// responseWire is what model.response records.
type responseWire struct {
	Req          string    `json:"req"`
	Model        string    `json:"model"`
	Provider     string    `json:"provider"`
	Usage        usageWire `json:"usage"`
	CostUSD      *float64  `json:"cost_usd"`
	ListUSD      *float64  `json:"list_usd"` // present only for a model on a subscription plan
	ExpectedRead int64     `json:"expected_read"`
	Missed       int64     `json:"missed"`
	Anomaly      bool      `json:"anomaly"`
	ExpectedCold bool      `json:"expected_cold"`
	Stop         string    `json:"stop"`
	TotalMs      int64     `json:"total_ms"`
	Side         bool      `json:"side"`
}

func (s *State) onRequest(e events.Event, t time.Time) {
	var p requestWire
	if !s.decode(e.Data, maxPayload, &p) {
		return
	}
	side := p.Kind != "" && p.Kind != "main"
	s.totals.Requests++
	if side {
		s.totals.Side++
	} else {
		s.totals.Main++
	}
	s.gov.noteRequest(t)
	a := s.agent(firstOf(p.Agent, e.Agent), t)
	if a == nil {
		return
	}
	model := clip(p.Model, textID)
	if side {
		a.Model = firstOf(a.Model, model) // a compaction or a judge may run on another model: the agent's stays
	} else {
		a.Model = firstOf(model, a.Model) // the model it runs on now, after a switch
	}
	a.active(t)
	a.failed = failure{} // it went on after a failed request: that one was not the end of it
	if len(a.reqs) >= MaxOpenRequests {
		a.reqs = append(a.reqs[:0], a.reqs[1:]...)
	}
	req := clip(p.Req, textID)
	a.takeReq(req) // the same request again (a resumed session restarts its counters): the later one stands
	a.reqs = append(a.reqs, openReq{req: req, t: t, seq: e.Seq, side: side, model: model})
	if side {
		a.refresh()
		return
	}
	a.Role = firstOf(a.Role, clip(p.Role, textID))
	first := a.mainReqs == 0
	a.mainReqs++
	a.run = runThinking
	st := &a.Stack
	st.Req, st.Seq, st.At = req, e.Seq, t
	st.Model, st.Provider, st.Dialect, st.Renderer = model, clip(p.Provider, textID), clip(p.Dialect, textID), clip(p.Renderer, textID)
	st.Sections, st.SectionTokens = nil, 0
	var sharedHash string
	var prefixTok int
	for i, sec := range p.Sections {
		if i >= MaxSections {
			break
		}
		tok := clampTokens(sec.Tokens)
		st.Sections = append(st.Sections, Section{Name: clip(sec.Name, textID), Hash: short(sec.Hash), Tokens: tok, Breakpoint: sec.BP})
		st.SectionTokens += tok
		switch sec.Name {
		case "shared":
			sharedHash, prefixTok = short(sec.Hash), prefixTok+tok
		case "role":
			prefixTok += tok
		}
	}
	st.Breakpoints = nil
	for i, b := range p.Breakpoints {
		if i >= MaxBreakpoints {
			break
		}
		st.Breakpoints = append(st.Breakpoints, Breakpoint{Label: clip(b.Label, textID), TTLSeconds: int(max(0, min(b.TTL/int64(time.Second), 30*24*3600)))})
	}
	st.Tools = clampTokens(p.Tools)
	st.ThreadFrom, st.ThreadTo = p.ThreadFrom, p.ThreadTo
	st.PrefixKey, st.CacheKey = short(p.PrefixKey), clip(p.CacheKey, textID)
	st.SharedBlocks, st.SharedTokens = clampTokens(p.SharedBlocks), clampTokens(p.SharedTokens)
	st.ToolsHash, st.HotHash = short(p.Manifest.Tools), short(p.Hot)
	st.SystemHashes = nil
	for i, h := range p.Manifest.System {
		if i >= 4 {
			break
		}
		st.SystemHashes = append(st.SystemHashes, short(h))
	}
	st.Answered = false
	if first {
		st.Inherited = s.sharedSeen(sharedHash)
	}
	s.noteShared(sharedHash)
	s.joinPrefix(a, st.PrefixKey, e.Seq, sharedHash, a.Role, model, prefixTok)
	a.refresh()
}

func (s *State) onResponse(e events.Event, t time.Time) {
	var p responseWire
	if !s.decode(e.Data, maxPayload, &p) {
		return
	}
	a := s.agent(e.Agent, t)
	var rq openReq
	var had bool
	if a != nil {
		rq, had = a.takeReq(clip(p.Req, textID))
	}
	side := p.Side || (had && rq.side)
	u := p.Usage.tokens()
	var cost, list float64
	if p.CostUSD != nil {
		cost = usd(*p.CostUSD)
	}
	plan := p.ListUSD != nil
	if plan {
		list = usd(*p.ListUSD)
	}

	tot := &s.totals
	tot.Responses++
	tot.CostUSD += cost
	tot.ListUSD += list
	tot.Plan = tot.Plan || plan
	addTokens(&tot.Tokens, u)
	var saved float64
	var model *modelState
	if a != nil {
		model = s.priceOf(rq.model, clip(p.Model, textID), a.Model, a.Stack.Model, s.sess.Model)
	} else {
		model = s.priceOf(rq.model, clip(p.Model, textID), s.sess.Model)
	}
	priced := false
	if usdv, ok := saving(model, u.CacheRead); ok {
		saved, priced = usdv, true
		tot.Savings.SavedUSD += usdv
		tot.Savings.PricedReadTokens += u.CacheRead
	} else {
		tot.Savings.UnpricedReadTokens += u.CacheRead
	}
	if a == nil {
		return
	}

	a.active(t)
	a.failed = failure{}
	addTokens(&a.Tokens, u)
	a.CostUSD += cost
	a.ListUSD += list
	a.Plan = a.Plan || plan
	a.SavedUSD += saved
	if !priced {
		a.UnpricedReadTokens = min(a.UnpricedReadTokens+u.CacheRead, maxTokens)
	}
	if side {
		a.SideRequests++
		a.refresh()
		s.touchCache(a, p, rq, had, t, u, false)
		return
	}
	a.Requests++

	prompt := u.Prompt()
	ratio := 0.0
	if prompt > 0 {
		ratio = float64(u.CacheRead) / float64(prompt)
	}
	a.hits.push(ratio)
	a.hitIdx++

	st := &a.Stack
	answered := had && rq.req == st.Req || (!had && p.Req != "" && p.Req == st.Req)
	st.Answered, st.RespReq, st.RespSeq = answered, clip(p.Req, textID), e.Seq
	st.Prompt, st.Read, st.Write, st.Fresh = clampTokens(prompt), clampTokens(u.CacheRead), clampTokens(u.CacheWrite), clampTokens(u.Input)
	st.Hit = ratio
	st.ExpectedRead, st.Missed = clampTokens(p.ExpectedRead), clampTokens(p.Missed)
	st.Miss, st.ExpectedCold = p.Anomaly, p.ExpectedCold
	st.Unsectioned = 0
	if answered {
		st.Unsectioned = max(st.Prompt-st.SectionTokens, 0)
	}

	if p.Stop != "tool_use" && a.run == runThinking && len(a.tools) == 0 {
		s.halt(a, runIdle) // a final answer: nothing follows but the end of the run
	}
	s.touchCache(a, p, rq, had, t, u, true)
	a.refresh()
}

// addTokens accumulates every displayed usage category into the destination.
func addTokens(dst *Tokens, u Tokens) {
	dst.Input += u.Input
	dst.CacheRead += u.CacheRead
	dst.CacheWrite += u.CacheWrite
	dst.Output += u.Output
	dst.Reasoning += u.Reasoning
}

// touchCache records that the agent's prompt, and the prefix it rides, were read from or written to the provider's cache by the
// request this response answers: the entry's clock restarts at the moment the request reached the provider (the response's time
// less the time the call took, not before the request was logged), which is when the provider refreshes it.
func (s *State) touchCache(a *agentState, p responseWire, rq openReq, had bool, t time.Time, u Tokens, main bool) {
	start := t
	if p.TotalMs > 0 && p.TotalMs <= 3_600_000 {
		start = t.Add(-time.Duration(p.TotalMs) * time.Millisecond)
	}
	if had && start.Before(rq.t) {
		start = rq.t
	}
	if start.After(t) {
		start = t
	}
	how := "sent"
	switch {
	case u.CacheRead > 0:
		how = "read"
	case u.CacheWrite > 0:
		how = "write"
	}
	model := firstOf(rq.model, a.Stack.Model, a.Model)
	if g := s.prefixes[a.prefix]; g != nil {
		ttl, dflt := s.ttlFor(model, a.Stack.Breakpoints, "shared", "role")
		if start.After(g.touch.last) || g.touch.last.IsZero() {
			g.touch = touchInfo{last: start, how: how, ttl: ttl, dflt: dflt, size: g.tokens}
		}
	}
	if !main {
		return
	}
	ttl, dflt := s.ttlFor(model, a.Stack.Breakpoints, "thread", "notes")
	a.touch = touchInfo{last: start, how: how, ttl: ttl, dflt: dflt, size: a.Stack.Prompt}
}

// isCancelText reports whether the error text of a model.error says that the request was cut off because its run was stopped, not
// that it failed: Go's own word for a cancelled context, which the agent reports for a request whose run was stopped, and the
// provider adapters' ("provider: network: request cancelled", which logs written before the agent reported the cancellation itself
// carry). It is a reading of text; agent.cancel is the authoritative word, and onCancel corrects a failure that this did not
// recognise.
func isCancelText(msg string) bool {
	m := strings.ToLower(msg)
	return strings.Contains(m, "context canceled") || strings.Contains(m, "context cancelled") || strings.Contains(m, "network: request cancelled")
}

// failure is a model request that failed for good, remembered until anything else of its agent's happens: if the next thing is the
// cancellation of the agent's run, the failure was the cancellation (see onCancel).
type failure struct {
	ok   bool
	seq  uint64
	req  string
	side bool
}

func (s *State) onModelError(e events.Event, t time.Time) {
	var p struct {
		Req     string `json:"req"`
		Kind    string `json:"kind"`
		Error   string `json:"error"`
		Status  int    `json:"status"`
		Attempt int    `json:"attempt"`
		DelayMs int64  `json:"delay_ms"`
	}
	if !s.decode(e.Data, maxPayload, &p) {
		return
	}
	a := s.agent(e.Agent, t)
	if p.Attempt > 0 || p.DelayMs > 0 {
		// A retry notice: the request goes on.
		s.totals.Retries++
		s.gov.retries++
		limited := p.Kind == "rate_limit" || p.Status == 429
		if limited {
			s.totals.RateLimited++
			s.gov.rateLimited++
		}
		if a != nil {
			a.Retries++
			a.active(t)
			req := clip(p.Req, textID)
			if a.Outage.Req != req || !a.Outage.Active() {
				a.Outage = Outage{Req: req, Since: t}
			}
			a.Outage.Attempts, a.Outage.Next = p.Attempt, t.Add(time.Duration(max(min(p.DelayMs, 3_600_000), 0))*time.Millisecond)
			a.Outage.Kind, a.Outage.Status = clip(p.Kind, textID), p.Status
			a.refresh()
		}
		what := clip(p.Kind, textID)
		if p.Status != 0 {
			what += " (http " + strconv.Itoa(p.Status) + ")"
		}
		s.line(e.Seq, t, e.Agent, FeedRetry, GlyphWarn, "retrying: "+firstOf(what, "request failed"), "in "+fmtDur(p.DelayMs))
		return
	}
	if isCancelText(p.Error) {
		// A request that was cancelled because its run was stopped (a parent cancelled it, the person interrupted, the session ended)
		// did not fail: it is not an error of the endpoint or of the agent, and must not turn the agent red.
		s.totals.Cancelled++
		if a != nil {
			rq, had := a.takeReq(clip(p.Req, textID))
			if !(had && rq.side) && a.run == runThinking && len(a.tools) == 0 {
				s.halt(a, runIdle) // the run is over (a compactor's side request that is cancelled does not say the run is)
			}
			a.active(t)
			a.refresh()
		}
		s.line(e.Seq, t, e.Agent, FeedNote, GlyphInfo, cancelledRequestText, clip(p.Req, textID))
		return
	}
	s.totals.Errors++
	side := false
	if a != nil {
		a.Errors++
		rq, had := a.takeReq(clip(p.Req, textID))
		side = had && rq.side
		if !side {
			s.halt(a, runError)
		}
		a.failed = failure{ok: true, seq: e.Seq, req: clip(p.Req, textID), side: side}
		a.active(t)
		a.refresh()
	}
	s.line(e.Seq, t, e.Agent, FeedError, GlyphFail, "model request failed: "+firstOf(clean(p.Error, textLine), "no reason given"), "")
}

// onModelRecover is model.recover: the endpoint answers the request that was being repeated.
func (s *State) onModelRecover(e events.Event, t time.Time) {
	if a := s.agent(e.Agent, t); a != nil {
		a.Outage = Outage{}
		a.active(t)
	}
}

// cancelledRequestText is the feed line of a request that was cut off with its run.
const cancelledRequestText = "request cancelled: the run was stopped"

// reclassify turns the model request that failed last into a cancelled one, because the run it belonged to has been reported
// cancelled: the error text was the transport's own wording of the cancellation, one isCancelText does not know. The counts, the
// agent's state and the line of the feed are what they would have been had the request been recognised at once.
func (s *State) reclassify(a *agentState) {
	f := a.failed
	a.failed = failure{}
	s.totals.Errors = max(s.totals.Errors-1, 0)
	s.totals.Cancelled++
	a.Errors = max(a.Errors-1, 0)
	if a.run == runError {
		a.run = runIdle
	}
	s.feed.revise(func(l *FeedLine) bool { return l.Seq == f.seq && l.Kind == FeedError }, func(l *FeedLine) {
		l.Kind, l.Glyph, l.Text, l.Detail = FeedNote, GlyphInfo, cancelledRequestText, clean(f.req, textShort)
	})
}
