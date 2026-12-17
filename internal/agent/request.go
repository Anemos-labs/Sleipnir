package agent

import (
	"context"
	"errors"
	"fmt"
	"hash/fnv"
	"math/rand"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/anemos-labs/sleipnir/internal/core"
	"github.com/anemos-labs/sleipnir/internal/cost"
	"github.com/anemos-labs/sleipnir/internal/events"
	"github.com/anemos-labs/sleipnir/internal/kv"
	"github.com/anemos-labs/sleipnir/internal/provider"
)

// RetryBase is the first backoff step; tests shrink it.
var RetryBase = time.Second

// MaxRetryAfter caps how long a server's Retry-After may hold one request back.
var MaxRetryAfter = provider.DefaultMaxRetryAfter

const maxAttempts = 6

// request renders the agent's prompt and performs one model call, with retry,
// cache accounting, drift detection and the two recoveries a rejected prompt
// allows. It returns the rebase counter the prompt was rendered at, so the
// caller can tell whether the response's thinking is still bound to the thread
// it is appended to.
func (a *Agent) request(ctx context.Context) (*provider.Response, uint64, error) {
	retriedContext, retriedBinding, retriedImages := false, false, false
	effortRetries := 0
	var opt reqOpt
	for {
		params := a.requestParams(a.cfg.Provider, a.cfg.Model.ID)
		params.MaxTokens = a.requestOutputLimit()
		opt.params = params
		resp, epoch, err := a.requestOnce(ctx, opt)
		if err == nil {
			return resp, epoch, nil
		}
		if pe, ok := provider.AsError(err); ok {
			switch {
			case a.cfg.Effort != nil && effortRetries < 2 && a.cfg.Effort.Recover(a.cfg.Provider, a.cfg.Model.ID, params.Effort, err):
				effortRetries++
				next := a.requestParams(a.cfg.Provider, a.cfg.Model.ID).Effort
				if next == "" {
					next = "provider default"
				}
				a.cfg.Sink.Notice(a.cfg.ID, "info", "reasoning effort adjusted to "+next+" for this model")
				continue
			// A prompt over the window is a compaction problem, not a failure: fold
			// the thread mechanically (no model call needed) and try again once.
			case pe.Kind == provider.ErrContextLength && !retriedContext && !a.cfg.NoCompaction:
				retriedContext = true
				a.cfg.Sink.Notice(a.cfg.ID, "warn", "context window exceeded; compacting mechanically")
				if cerr := a.emergencyCompact(ctx, "provider reported context length exceeded"); cerr == nil {
					continue
				}
			// A rejected thinking block means the transcript changed under a
			// binding. Removing all thinking is always allowed: strip it durably (a
			// declared rebase, not a render-time toggle that would flip back) and
			// try once more, asking the endpoint to drop rather than reject if it can.
			// An endpoint that refuses the prompt's images is sent it again with every image described in text.
			case !retriedImages && imageRefusal(pe):
				retriedImages = true
				if a.refuseImages(ctx, pe) {
					continue
				}
			case pe.Kind == provider.ErrThinkingBinding && !retriedBinding:
				retriedBinding = true
				if a.recoverBinding(pe) {
					opt.dropBinding = true
					continue
				}
			}
		}
		return nil, 0, err
	}
}

// reqOpt carries per-attempt overrides.
type reqOpt struct {
	params core.Params
	// dropBinding asks the endpoint to drop mismatching thinking blocks instead
	// of failing (Request.BindingMode "drop_block"), when it has the control.
	dropBinding bool
}

// requestParams snapshots generation settings for one model request, including
// compaction on a different provider. The returned value stays stable in flight.
func (a *Agent) requestParams(p provider.Provider, model string) core.Params {
	params := a.cfg.Params
	if a.cfg.Effort != nil {
		params = a.cfg.Effort.Params(p, model, params)
	}
	return params
}

// recoverBinding strips thinking from the thread after the provider rejected a
// block and reports whether anything was removed (if nothing was, the rejection
// has another cause and retrying would only repeat it).
func (a *Agent) recoverBinding(pe *provider.Error) bool {
	a.mu.Lock()
	changed := a.thread.Rewrite(func(t core.Turn) (core.Turn, bool) { return kv.StripThinkingTurn(t) })
	if changed {
		a.epoch++
	}
	a.mu.Unlock()
	if !changed {
		return false
	}
	// The rejection is proof the route binds signatures. flagged=false means the
	// model table did not say so: the route is now treated as one that does.
	a.enforcing.Store(true)
	a.emit(events.TypeCacheAnomaly, map[string]any{
		"kind": "thinking_binding", "action": "stripped all thinking durably and retried once", "error": pe.Message,
		"flagged": a.cfg.Model.PreservedThinking,
	})
	a.emit(events.TypeLayerCommit, map[string]any{"scope": "thinking-strip", "reason": "provider rejected a thinking block"})
	a.cfg.Sink.Notice(a.cfg.ID, "warn", "provider rejected a thinking block; reasoning history dropped and the request retried")
	return true
}

func (a *Agent) requestOnce(ctx context.Context, opt reqOpt) (*provider.Response, uint64, error) {
	prof := a.cfg.Provider.Profile()
	caps := a.caps(prof)

	a.mu.Lock()
	stack := a.stack
	stack.Thread = a.thread.Snapshot()
	effortChanged := a.hasRenderedEffort && a.renderEffort != opt.params.Effort
	if effortChanged {
		a.epoch++ // generation settings can invalidate provider message caches
	}
	a.renderEffort, a.hasRenderedEffort = opt.params.Effort, true
	epoch := a.epoch + stack.Thread.Epoch
	first := a.mainReqs == 0
	a.reqN++
	n := a.reqN
	reqID := fmt.Sprintf("%s.%d", a.cfg.ID, n)
	a.markPendingLocked(reqID)
	var prevRolling *core.BlockRef
	if a.rollValid && a.rollEpoch == epoch {
		r := a.rollRef
		prevRolling = &r
	}
	rebased := !first && epoch != a.lastReqEpoch
	scale := a.tokenScaleLocked()
	a.mu.Unlock()
	defer a.clearPending(reqID)
	if effortChanged {
		a.emit(events.TypeLayerCommit, map[string]any{"scope": "params", "reason": "reasoning effort changed", "effort": opt.params.Effort})
	}

	var hot []core.Block
	if a.cfg.Hot != nil && caps.HotMode == kv.HotInline {
		hot = a.hotBlocks()
	}
	r := kv.Render(&stack, kv.RenderOpts{
		Hot: hot, Caps: caps, Policy: a.cfg.KVPolicy, Params: opt.params,
		CacheKey: a.cacheKey(&stack), Est: a.est, PrevRolling: prevRolling,
	})
	check := a.guard.Observe(r, epoch, a.est)
	if check.Drift {
		a.emit(events.TypeCacheAnomaly, map[string]any{
			"kind": "drift", "diverged": check.Diverged, "shared_blocks": check.SharedBlocks,
		})
		a.cfg.Sink.Notice(a.cfg.ID, "warn", "prompt prefix changed without a declared rebase (layer "+check.Diverged+"); cache will miss")
	}

	a.recordRequest(reqID, r, hot, check, prof, KindMain, true)

	req := &provider.Request{Prompt: r.Prompt, Label: reqID, Capture: a.cfg.CaptureTokens}
	if prof.BindingControls && (opt.dropBinding || rebased) {
		// Right after a declared rebase any thinking the strip missed would be a
		// hard failure; where the endpoint can drop it instead, say so.
		req.BindingMode = "drop_block"
	}
	start := a.cfg.Now()
	var (
		resp    *provider.Response
		err     error
		reps    repeatWatch
		callCtx context.Context
	)
	for attempt := 0; ; attempt++ {
		var cancelCall context.CancelCauseFunc
		callCtx, cancelCall = context.WithCancelCause(ctx)
		var stall *time.Timer
		if promptImages(req.Prompt) > 0 {
			// An endpoint that takes the images and never answers would hold the run for as long as its timeout: past ImageStall
			// without a start, the request counts as a refusal of its images (request sends it again with them described).
			stall = time.AfterFunc(ImageStall, func() { cancelCall(errImageStall) })
		}
		// A model that reasons on and on without writing anything (a reasoning loop: 32,000 reasoning tokens over 25 minutes, then
		// max_tokens) holds its agent and every agent waiting on it. Past ThinkingStall with nothing but reasoning, the call is
		// given up and asked once more; a fresh sample rarely loops again.
		think := time.AfterFunc(ThinkingStall, func() { cancelCall(errThinkingStall) })
		reps = repeatWatch{}
		resp, err = a.call(callCtx, req, a.cfg.Priority, func(e provider.Event) {
			a.forward(e)
			if stall != nil && e.Kind != provider.EvStart && e.Kind != provider.EvReset {
				stall.Stop() // the model is answering: headers alone are not an answer (a stalled gateway sends them)
			}
			switch e.Kind {
			case provider.EvText, provider.EvToolStart, provider.EvToolDelta:
				think.Reset(ThinkingStall) // something the model wrote, not reasoning: the stretch of reasoning alone starts again
			}
			if reps.observe(e) {
				cancelCall(nil)
			}
		})
		if err == nil && !reps.tripped && reps.finish() {
			err = &repeatedCallsError{tool: reps.name}
		}
		think.Stop()
		if stall != nil {
			stall.Stop()
		}
		stalled := err != nil && ctx.Err() == nil && errors.Is(context.Cause(callCtx), errThinkingStall)
		cancelCall(nil)
		if stalled && attempt == 0 {
			a.forward(provider.Event{Kind: provider.EvReset}) // what it reasoned is not part of the answer that follows
			a.emit(events.TypeModelError, map[string]any{"req": reqID, "kind": "thinking_stall", "error": thinkingStallError().Error()})
			a.cfg.Sink.Notice(a.cfg.ID, "warn", thinkingStallError().Error()+"; asking again")
			continue
		}
		if stalled {
			err = thinkingStallError()
		}
		break
	}
	if err != nil && ctx.Err() == nil && errors.Is(context.Cause(callCtx), errImageStall) {
		err = stallError()
	}
	if err != nil && reps.tripped && ctx.Err() == nil {
		err = &repeatedCallsError{tool: reps.name}
	}
	if err != nil {
		a.emit(events.TypeModelError, map[string]any{"req": reqID, "error": err.Error()})
		return nil, 0, err
	}

	u := resp.Usage
	estAll := kv.PromptTokens(r.Prompt, a.est)
	// An answer that reports no usage at all (an endpoint that never sends it, a stream cut between its finish and its usage
	// chunk) is not free: priced at nothing, a budget would never stop the run. It is counted at the estimated sizes instead.
	guessed := u == (core.Usage{}) && resp.CostUSD == nil && estAll > 0
	if guessed {
		u = core.Usage{InputTokens: estAll, OutputTokens: kv.TurnTokens(resp.Turn, a.est)}
	}
	usd := a.cfg.Model.Price.USD(u)
	if resp.CostUSD != nil {
		usd = *resp.CostUSD
	}
	list := a.cfg.Model.ListUSD(u) // a plan's usage at the API list price: shown, never budgeted
	totalIn := u.TotalInput()

	// What should the provider have read? The exact prefix shared with the
	// previous request, up to what its cache markers let it find, scaled by how far
	// off our estimator was on that request. A first request has no predecessor.
	expected := int(float64(check.ReadableTokens) * scale)

	a.mu.Lock()
	prevStart := a.lastStart
	ttl := a.ttl(prof)
	expectedCold := !first && ttl > 0 && a.cfg.Planner.IsCold(prevStart, start, ttl)
	a.usage = a.usage.Add(u)
	a.costUSD += usd
	a.listUSD += list
	a.planUsed = a.planUsed || a.cfg.Model.Plan
	delete(a.pendingRequests, reqID)
	a.lastStart = start
	a.mainReqs++
	a.promptTokens = totalIn
	a.reportsCache = a.reportsCache || u.CacheReadTokens > 0 || u.CacheWriteTokens() > 0
	reports := a.reportsCache
	a.lastReqEpoch, a.lastReqLen = epoch, len(stack.Thread.Turns)
	if r.Rolling != nil {
		a.rollRef, a.rollEpoch, a.rollValid = *r.Rolling, epoch, true
	} else {
		a.rollValid = false
	}
	if estAll > 0 && totalIn > 0 && !guessed {
		a.lastEstAll, a.lastTotalIn = estAll, totalIn
	}
	a.hotAge++
	missed := expected - u.CacheReadTokens
	// A miss is more than 5% of the prompt and at least 2,000 tokens that could
	// have been read (the rule Claude Code applies), where it can be judged at
	// all: the provider reports cache usage, the prefix was big enough to cache,
	// and the entry cannot be expected to have expired.
	judged := reports && !expectedCold && expected >= prof.Cache.MinPrefixTokens && expected > 0
	floor := totalIn / 20
	if floor < 2000 {
		floor = 2000
	}
	anomaly := judged && missed >= floor
	a.lastMiss = judged && u.CacheReadTokens*10 < expected*7
	// A share is known when the provider reported cache usage for a response that was not estimated: a write-only response then
	// reads 0, which is evidence (nothing was worth reading), not an absence of evidence.
	if reports && !guessed && totalIn > 0 {
		a.lastReadRatio = float64(u.CacheReadTokens) / float64(totalIn)
	} else {
		a.lastReadRatio = -1
	}
	streak := a.anomStreak
	if anomaly {
		a.anomStreak++
	} else {
		a.anomStreak = 0
	}
	a.mu.Unlock()
	// images are billed in the count but have no bytes in PromptBytes: the estimate is calibrated on the text's share alone, and a
	// prompt that is mostly pictures teaches it nothing
	if text := totalIn - kv.PromptImageTokens(r.Prompt); text > totalIn/4 {
		a.est.Observe(kv.PromptBytes(r.Prompt), text)
	}
	if !guessed && a.cfg.Model.Provider == "unknown" {
		a.noteTruncation(kv.PromptBytes(r.Prompt), totalIn)
	}

	if anomaly {
		imgTok := kv.PromptImageTokens(r.Prompt)
		a.emit(events.TypeCacheAnomaly, map[string]any{
			"kind": "low_hit", "req": reqID, "expected_read": expected, "actual_read": u.CacheReadTokens,
			"missed": missed, "diverged": check.Diverged, "image_tokens": imgTok,
		})
		if streak == 0 {
			why, level := cacheMissWhy(check.Drift, kv.PromptImageTokens(r.Prompt))
			a.cfg.Sink.Notice(a.cfg.ID, level, fmt.Sprintf(CacheMissNoticePrefix+" ~%d tokens read from cache, got %d%s", expected, u.CacheReadTokens, why))
		}
	}
	// The endpoint changed the request behind our back (dropped a thinking block
	// whose binding no longer matched): the transcript still holds it, so the
	// next request would drop it again and miss the cache from that block on.
	// Strip durably, once, before the response turn is appended.
	for _, tr := range resp.Transformations {
		if strings.Contains(strings.ToLower(tr.Type+" "+tr.Reason), "thinking") {
			a.mu.Lock()
			if a.thread.Rewrite(func(t core.Turn) (core.Turn, bool) { return kv.StripThinkingTurn(t) }) {
				a.epoch++
			}
			epoch = a.epoch + a.thread.Snapshot().Epoch
			a.mu.Unlock()
			a.emit(events.TypeCacheAnomaly, map[string]any{
				"kind": "thinking_dropped", "transformations": resp.Transformations, "action": "stripped all thinking durably",
			})
			break
		}
	}
	a.emit(events.TypeModelResponse, a.responsePayload(withList(map[string]any{
		"req": reqID, "id": resp.ID, "model": resp.Model, "provider": resp.Provider,
		"usage": u, "usage_estimated": guessed, "cost_usd": usd, "gateway_cost": resp.CostUSD != nil && !resp.CostEstimated,
		"hit_ratio": u.HitRatio(), "expected_read": expected, "missed": missed, "anomaly": anomaly,
		"expected_cold": expectedCold, "hot_mode": caps.HotMode.String(),
		"stop": resp.Stop, "ttfb_ms": resp.TTFB.Milliseconds(), "total_ms": resp.Total.Milliseconds(),
		"transformations": resp.Transformations,
	}, a.cfg.Model, list), resp))
	a.cfg.Sink.Response(a.cfg.ID, resp, u.HitRatio())
	if reps.tripped {
		// The stream ended before the cancellation reached it (a fast endpoint sends the whole response at once): its cost is
		// counted above, and its calls are dropped as a stopped response's are.
		err = &repeatedCallsError{tool: reps.name}
		a.emit(events.TypeModelError, map[string]any{"req": reqID, "error": err.Error()})
		return nil, 0, err
	}
	return resp, epoch, nil
}

// forward relays streaming events to the UI sink.
func (a *Agent) forward(e provider.Event) {
	switch e.Kind {
	case provider.EvText:
		a.cfg.Sink.Text(a.cfg.ID, e.Text)
	case provider.EvThinking:
		a.cfg.Sink.Thinking(a.cfg.ID, e.Text)
	case provider.EvReset:
		if r, ok := a.cfg.Sink.(Resetter); ok {
			r.Reset(a.cfg.ID)
		}
	}
}

// Request kinds recorded in model.request: what a call was for.
const (
	KindMain      = "main"
	KindCompactor = "compactor"
)

// recordRequest logs the request as a recipe (layer hashes and sizes, thread
// range, hot-block hash) and as a manifest: the exact model-visible prompt as
// content hashes, delta-encoded against this agent's previous request. Layer and
// message texts are stored once in the blob store, so a session with dozens of
// agents sharing a pinned prefix logs that prefix once, and any prompt can be
// rebuilt byte for byte (and checked against its wire hash) for training data.
//
// advance says whether this request becomes the base of the next one's delta:
// side requests (compactor forks) are recorded against the last main request but
// do not replace it.
func (a *Agent) recordRequest(reqID string, r *kv.Rendered, hot []core.Block, c kv.Check, prof provider.Profile, kind string, advance bool) {
	type sec struct {
		Name   string    `json:"name"`
		Hash   core.Hash `json:"hash"`
		Tokens int       `json:"tokens"`
		BP     bool      `json:"bp,omitempty"`
	}
	secs := make([]sec, 0, len(r.Sections)+1)
	for _, s := range r.Sections {
		secs = append(secs, sec{s.Name, s.Hash, s.Tokens, s.Breakpoint})
	}
	var from, to core.TurnID
	for _, m := range r.Prompt.Messages {
		if m.Turn != 0 {
			if from == 0 || m.Turn < from {
				from = m.Turn
			}
			if m.Turn > to {
				to = m.Turn
			}
		}
	}
	var hotHash core.Hash
	if len(hot) > 0 {
		txt := ""
		for _, b := range hot {
			txt += b.Text + "\n"
		}
		hotHash, _ = a.trainingPut([]byte(txt))
	}
	a.storeLayerTexts(r)

	a.mu.Lock()
	prev := a.man
	a.mu.Unlock()
	man, next, err := core.BuildManifest(r.Prompt, prev, reqID, a.trainingPut)
	if err != nil {
		// Logging must never stop the agent; the recipe below is still recorded.
		a.cfg.Sink.Notice(a.cfg.ID, "warn", "could not record prompt manifest: "+err.Error())
	}
	role := a.cfg.Role
	if kind == KindCompactor {
		role = "compactor"
	}
	a.emit(events.TypeModelRequest, map[string]any{
		"req": reqID, "agent": a.cfg.ID, "role": role, "kind": kind,
		"model": r.Prompt.Model, "provider": prof.Name, "dialect": prof.Dialect,
		"sections": secs, "thread_from": from, "thread_to": to, "hot": hotHash,
		"cache_key": r.Prompt.CacheKey, "prefix_key": r.PrefixKey, "params": r.Prompt.Params,
		"breakpoints": r.Prompt.Breakpoints, "shared_blocks": c.SharedBlocks, "shared_tokens": c.SharedTokens,
		"tools": len(r.Prompt.Tools), "renderer": kv.RendererVersion,
		"manifest": man, "wire_hash": man.Wire,
	})
	// The next request is encoded against this one only once this one is in the log: a compaction fork that starts on its own goroutine
	// reads a.man, and with it advanced first it could log a request whose base is not in the log yet (seen under the race detector on a
	// loaded machine). A reader that follows the log as it grows then always meets a request's base before the request.
	if err == nil && advance {
		a.mu.Lock()
		a.man = next
		a.mu.Unlock()
	}
}

// responsePayload adds the action itself to a model.response: the assistant turn
// as a blob (provider-native blocks intact) and, when the endpoint returned
// them, the token ids and logprobs.
func (a *Agent) responsePayload(p map[string]any, resp *provider.Response) map[string]any {
	if a.cfg.TrainingLogs {
		if b, err := core.MarshalStable(resp.Turn); err == nil {
			if h, err := a.cfg.Blobs.Put(b); err == nil {
				p["completion"] = h
			}
		}
	}
	if resp.Tokens != nil {
		if b, err := core.MarshalStable(resp.Tokens); err == nil {
			if h, err := a.cfg.Blobs.Put(b); err == nil {
				p["tokens"] = h
			}
		}
	}
	return p
}

// withList adds list_usd to a model.response payload when the model is reached through a subscription plan: the usage priced at
// the API's list price (0 when that price is not known), which the interfaces show in place of the plan's nothing, marked as the plan's.
// cost_usd stays what was billed. A response of any other model has no list_usd: its cost_usd already is the figure shown, and the
// logs of every other session keep their shape.
func withList(p map[string]any, m cost.Model, list float64) map[string]any {
	if m.Plan {
		p["list_usd"] = list
	}
	return p
}

// storeLayerTexts persists nonempty stable layer text from the current stack to blob storage,
// ignoring storage errors. Only training logs keep it: nothing a resume reads refers to it.
func (a *Agent) storeLayerTexts(r *kv.Rendered) {
	if !a.cfg.TrainingLogs {
		return
	}
	s := a.Stack()
	for _, l := range []*kv.Layer{s.Const, s.Shared, s.RoleL, s.Notes, s.Spine} {
		if !l.Empty() {
			_, _ = a.cfg.Blobs.Put([]byte(l.Text()))
		}
	}
}

// trainingPut is the blob store's Put for what only a trajectory export reads (prompt manifests, the hot frame): with training
// logs off it returns the hash the content would have, and stores nothing.
func (a *Agent) trainingPut(data []byte) (core.Hash, error) {
	if a.cfg.TrainingLogs {
		return a.cfg.Blobs.Put(data)
	}
	return core.HashBytes(data), nil
}

// shard is this agent's routing shard.
func (a *Agent) shard() int {
	shard := 0
	if a.cfg.AffinityShards > 1 {
		h := fnv.New32a()
		h.Write([]byte(a.cfg.ID))
		shard = int(h.Sum32()) % a.cfg.AffinityShards
		if shard < 0 {
			shard = -shard
		}
	}
	return shard
}

// cacheKey groups related requests for providers that use routing hints. A key
// does not guarantee placement or cache reuse. Hash the whole session ID: its
// first eight characters are a date shared by otherwise independent sessions.
func (a *Agent) cacheKey(s *kv.Stack) string {
	sid := a.cfg.SessionID
	if sid != "" {
		sid = core.HashString(sid).Short()
	}
	return fmt.Sprintf("sl:%s:%s:%d", sid, s.GlobalKey().Short(), a.shard())
}

// retryNotice is the line a person sees while a request is being repeated: what failed (the kind of
// failure, the HTTP status and what the endpoint said, bounded) and when the next attempt is. "server;
// retrying in 877ms" says nothing to someone who has to decide whether to wait or to change model.
func retryNotice(pe *provider.Error, delay time.Duration) string {
	what := pe.Kind.String()
	if pe.Status != 0 {
		what += fmt.Sprintf(" (http %d)", pe.Status)
	}
	if m := provider.SanitizeText(pe.Message, 160); m != "" {
		what += ": " + m
	}
	return fmt.Sprintf("%s; retrying in %s", what, delay.Round(time.Millisecond))
}

// CacheMissNoticePrefix starts the notice an agent gives when a response read much less from the cache than its prompt promised. A
// program that draws cache breaks from the log (the chat on a terminal) leaves the notice out: it says what the break line says.
const CacheMissNoticePrefix = "cache miss: expected"

// cacheMissWhy is the ending of a cache miss notice for a stable internal prefix (a miss the guard cannot attribute to a changed
// block): when the prompt carries images the estimate is unreliable too (the estimator counts an image at a fixed token guess,
// while the provider bills by its dimensions), so the notice says the cache availability and the estimate are unverified rather
// than blaming the endpoint; a text-only prompt says its prefix is stable. A drifted prefix has its own cause and gets no ending.
func cacheMissWhy(drifted bool, imageTokens int) (why, level string) {
	if drifted {
		return "", "warn"
	}
	if imageTokens > 0 {
		return " (prompt contains images; cache availability and estimate accuracy are unverified)", "info"
	}
	return " (internal prefix is stable; cache availability and API rendering are unverified)", "info"
}

// outage says whether a failure is the endpoint being down or overloaded, which OutagePatience waits out: it answered with a
// status of 500 or more, or with 429. A failure in which nothing answered (provider.OutageUnanswered) is one only when unreachable
// (Config.WaitUnreachable, or the endpoint has answered the agent before: Agent.reached) says the endpoint is known to exist: otherwise it may
// be an endpoint that is not there.
func outage(pe *provider.Error, unreachable bool) bool {
	switch pe.Outage() {
	case provider.OutageAnswered:
		return true
	case provider.OutageUnanswered:
		return unreachable
	}
	return false
}

// maxOutageDelay is the longest wait between two attempts of a request that keeps failing for an outage: often enough to
// notice when the endpoint is back, rarely enough that many agents waiting together are not a load on it.
const maxOutageDelay = 30 * time.Second

// retryDelay says whether a request that failed on attempt (counting from 0) is tried again, and after how long. Every failure gets
// maxAttempts attempts, with a wait that doubles. A failure that is an outage (down, see outage) gets more while less than patience
// has passed since the request first failed (waited): the waits stop growing at maxOutageDelay, what the endpoint asked for
// (Retry-After, bounded by MaxRetryAfter) is still a floor, and the last wait is cut to what is left of the patience.
func retryDelay(attempt int, pe *provider.Error, down bool, waited, patience time.Duration) (delay time.Duration, again bool) {
	patient := patience > 0 && down && waited < patience
	if attempt >= maxAttempts-1 && !patient {
		return 0, false
	}
	delay = backoff(attempt, pe.RetryAfter)
	if patient {
		if attempt >= maxAttempts-1 {
			delay = max(min(backoff(attempt, 0), maxOutageDelay), min(pe.RetryAfter, MaxRetryAfter))
		}
		delay = max(min(delay, patience-waited), 0)
	}
	return delay, true
}

// sayRetry says whether the retry after attempt (counted from 0) is announced to the person: each of the usual attempts is, and while an outage is
// waited out after them, the first and then one in each half minute of waiting. announced is the half minute of the last such notice (-1: none).
func sayRetry(attempt int, waited time.Duration, announced int) (say bool, half int) {
	if attempt < maxAttempts-1 {
		return true, -1 // the usual attempts are all said, and do not use up a half minute
	}
	half = int(waited / (30 * time.Second))
	return half > announced, half
}

// call performs a provider request with retry and rate-limit gating.
func (a *Agent) call(ctx context.Context, req *provider.Request, prio int, on func(provider.Event)) (*provider.Response, error) {
	return a.callOn(ctx, a.cfg.Provider, req, prio, on, &a.reached)
}

// callOn is call on a named provider: the compactor's, when the session gives it a model of its own.
// reached is the endpoint's flag of having answered (Agent.reached): nil for another endpoint than the agent's own.
func (a *Agent) callOn(ctx context.Context, prov provider.Provider, req *provider.Request, prio int, on func(provider.Event), reached *atomic.Bool) (*provider.Response, error) {
	if mp := a.withMedia(req.Prompt); mp != req.Prompt {
		r := *req
		r.Prompt = mp
		req = &r
	}
	var last error
	var failed time.Time // when the request first failed: OutagePatience counts from there
	announced := -1      // the half-minute of waiting that the last notice of the patient phase was made in
	for attempt := 0; ; attempt++ {
		var rel Release
		var err error
		if kl, ok := a.cfg.Limiter.(KeyedLimiter); ok {
			model := ""
			if req.Prompt != nil {
				model = req.Prompt.Model
			}
			rel, err = kl.AcquireFor(ctx, LimiterKey(prov, model), prio)
		} else {
			rel, err = a.cfg.Limiter.Acquire(ctx, prio)
		}
		if err != nil {
			return nil, err
		}
		began := time.Now()
		heard := on
		if !failed.IsZero() && on != nil {
			heard = a.recovered(on, req.Label, attempt, failed)
		}
		resp, err := prov.Do(ctx, req, heard)
		if resp != nil {
			rel(&resp.Usage, err)
		} else {
			rel(nil, err)
		}
		if err == nil {
			if reached != nil {
				reached.Store(true)
			}
			return resp, nil
		}
		if ctx.Err() != nil { // the caller stopped it: that is the error, whatever the endpoint or the transport said meanwhile
			return nil, ctx.Err()
		}
		pe, ok := provider.AsError(err)
		if !ok {
			return nil, err
		}
		if failed.IsZero() {
			failed = time.Now()
		}
		// The time an outage lasts, not the sum of the waits: an endpoint that answers nothing takes the whole of each attempt's
		// timeout to say so.
		waited := time.Since(failed)
		down := outage(pe, a.cfg.WaitUnreachable || reached != nil && reached.Load())
		// What repeating does not cure ends here, except a silence (an endpoint that swallowed the request again) that the agent is
		// still waiting out as an outage.
		if !pe.Retryable() && !(down && a.cfg.OutagePatience > 0 && waited < a.cfg.OutagePatience) {
			return nil, err
		}
		last = err
		delay, again := retryDelay(attempt, pe, down, waited, a.cfg.OutagePatience)
		if !again {
			break // that was the last one: nothing follows it, so there is nothing to wait for or to announce
		}
		waited += delay // by the next attempt
		of := fmt.Sprintf("attempt %d of %d", attempt+2, maxAttempts)
		if attempt >= maxAttempts-1 {
			of = fmt.Sprintf("attempt %d, waited %s of %s for the endpoint", attempt+2, waited.Round(time.Second), a.cfg.OutagePatience.Round(time.Second))
		}
		// The first six attempts are each said; while an outage is waited out after them, a line a half minute is enough (a person watching saw
		// seven lines of the same 503 in a minute, and the status line already says how long the model has not answered).
		if say, half := sayRetry(attempt, waited, announced); say {
			a.cfg.Sink.Notice(a.cfg.ID, "warn", fmt.Sprintf("%s (%s)", retryNotice(pe, delay), of))
			announced = half
		}
		a.emit(events.TypeModelError, map[string]any{
			"req": req.Label, "kind": pe.Kind.String(), "status": pe.Status, "attempt": attempt + 1, "delay_ms": delay.Milliseconds(),
			// What failed and after how long, so that a log tells a connection cut after minutes of streaming from a refusal at once.
			"error": clipError(err.Error()), "after_ms": time.Since(began).Milliseconds(),
		})
		if on != nil {
			on(provider.Event{Kind: provider.EvReset})
		}
		select {
		case <-time.After(delay):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return nil, last
}

// recovered is on for an attempt that follows failed ones: the first piece of the response it passes on is recorded as the endpoint
// answering again (model.recover), so that nobody is told of an outage while a long answer streams.
func (a *Agent) recovered(on func(provider.Event), label string, attempts int, failed time.Time) func(provider.Event) {
	var once sync.Once
	return func(e provider.Event) {
		if e.Kind != provider.EvReset {
			once.Do(func() {
				a.emit(events.TypeModelRecover, map[string]any{"req": label, "attempts": attempts, "down_ms": time.Since(failed).Milliseconds()})
			})
		}
		on(e)
	}
}

// clipError is an error's text as a retry's event keeps it: at most 300 bytes, cut at a rune boundary.
func clipError(s string) string {
	if len(s) <= 300 {
		return s
	}
	cut := 300
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + "…"
}

// backoff computes bounded exponential retry delay with jitter and honors a larger Retry-After
// value up to MaxRetryAfter; attempt must be nonnegative.
func backoff(attempt int, retryAfter time.Duration) time.Duration {
	d := RetryBase << min(attempt, 16) // the shift is bounded: a request that is retried for minutes must not overflow it
	if d > 60*time.Second || d <= 0 {
		d = 60 * time.Second
	}
	jitter := 0.75 + rand.Float64()*0.5
	d = time.Duration(float64(d) * jitter)
	if retryAfter > MaxRetryAfter {
		retryAfter = MaxRetryAfter // providers clamp too; the loop does not rely on it
	}
	if retryAfter > d {
		d = retryAfter
	}
	return d
}

// noteTruncation notices a server that reads less of the prompt than it was sent (Ollama's OpenAI-compatible endpoint cuts the prompt to the
// model's window, 4096 tokens on a small graphics card, without a word). The sign is in the usage it reports: the prompt grew between two
// requests (by 5% of its bytes or more) and the tokens it reports did not (within 1%), at a size of 512 tokens or more. The window is then
// that many tokens, rounded up to 256: the agent plans its compactions against it from now on, and says so once.
//
// The sign can mislead: a server whose token counts wobble between two requests looks the same. A server that cuts the prompt off never
// reports more than its window, so a later prompt read past the guessed window proves the guess wrong: it is withdrawn (the window it
// replaced is back), the agent says so once, and no window is guessed again, so the planner does not keep compacting against a limit the
// server does not have.
func (a *Agent) noteTruncation(bytes, totalIn int) {
	// An unlisted subscription model also has provider "unknown". It isn't
	// a local server silently clipping prompts; keep its supplied window.
	if a.cfg.Model.Plan {
		return
	}
	a.mu.Lock()
	prevBytes, prevIn, done := a.truncBytes, a.truncIn, a.truncated || a.truncWithdrawn
	a.truncBytes, a.truncIn = bytes, totalIn
	peak := max(a.truncPeak, totalIn)
	a.truncPeak = peak
	if a.truncated && !a.truncWithdrawn && a.truncWindow > 0 && totalIn > a.truncWindow {
		guessed := a.truncWindow
		a.truncated, a.truncWithdrawn = false, true
		if a.cfg.Model.ContextTokens == guessed {
			a.cfg.Model.ContextTokens = a.truncPrior
		}
		a.mu.Unlock()
		a.emit(events.TypeCacheAnomaly, map[string]any{"kind": "truncated_prompt_withdrawn", "reported_tokens": totalIn, "window": guessed})
		a.cfg.Sink.Notice(a.cfg.ID, "info", fmt.Sprintf("the server has now read %d tokens of one prompt, more than the %d-token window guessed from an earlier one: "+
			"it does not cut the prompt off at that size, so the guess is withdrawn and the conversation is no longer kept inside it", totalIn, guessed))
		return
	}
	a.mu.Unlock()
	if done || prevIn == 0 || totalIn < 512 {
		return
	}
	diff := totalIn - prevIn
	if diff < 0 {
		diff = -diff
	}
	if float64(bytes) < 1.05*float64(prevBytes) || diff*100 > prevIn {
		return
	}
	window := (totalIn + 255) / 256 * 256
	// After a fold the server may already have disproved this ceiling. Waiting
	// for another larger request can trap every step in emergency compaction.
	if window < peak {
		return
	}
	a.mu.Lock()
	a.truncated = true
	if a.cfg.Model.ContextTokens == 0 || window < a.cfg.Model.ContextTokens {
		a.truncWindow, a.truncPrior = window, a.cfg.Model.ContextTokens
		a.cfg.Model.ContextTokens = window
	}
	a.mu.Unlock()
	a.emit(events.TypeCacheAnomaly, map[string]any{"kind": "truncated_prompt", "reported_tokens": totalIn, "window": window})
	a.cfg.Sink.Notice(a.cfg.ID, "warn", fmt.Sprintf("the server read only about %d tokens of a prompt that grew: its context window is probably that small (Ollama's default is 4096 on a small card, and it cuts the rest off without telling anyone). "+
		"Raise it in the server (OLLAMA_CONTEXT_LENGTH, or num_ctx in a Modelfile) and say so with providers.<name>.options.context_window. Meanwhile the conversation is kept inside %d tokens", totalIn, window))
}
