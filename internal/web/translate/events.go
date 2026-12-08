package translate

import (
	"reflect"
	"sync"

	"github.com/anemos-labs/sleipnir/internal/web/wire"
)

// The events of this file extend the vocabulary of package wire additively: an existing kind with optional fields (a reader that does
// not know them ignores them), or a new kind (tally). Each embeds the wire type it extends, so it encodes as that type's
// fields plus its own, and it is a wire.Event through the embedded Base.

// StateX is a state event with reqSince: the session time at which the agent's oldest unanswered main request was sent (the page
// shows "waiting for the model" from it), absent when no request is in flight.
type StateX struct {
	wire.State
	ReqSince *float64 `json:"reqSince,omitempty"`
	// Down is the provider not answering the agent's request, which is being sent again (state.Outage); absent otherwise.
	Down *DownX `json:"down,omitempty"`
}

// DownX is a provider outage as an agent meets it: what the provider does ("fails with HTTP 503"), the session times of
// the first failed attempt and of the next one, and how many have failed.
type DownX struct {
	Why   string  `json:"why"`
	Since float64 `json:"since"`
	Next  float64 `json:"next"`
	N     int     `json:"n"`
}

// UseX is a use event with SavedPartial (some of the agent's cache reads were at a price nobody knows, so Saved is a lower bound) and
// Unpriced, the number of those cache-read tokens.
type UseX struct {
	wire.Use
	SavedPartial bool  `json:"savedPartial,omitempty"`
	Unpriced     int64 `json:"unpriced,omitempty"`
	// List is what the agent's usage that a subscription plan covered comes to at the API list price, and Plan says it had such
	// usage (state.Agent.ListUSD and Plan): Cost has nothing of it, and a page shows Cost+List marked as the plan's.
	List float64 `json:"list,omitempty"`
	Plan bool    `json:"plan,omitempty"`
}

// CompactX is a compact event with Moment and Mode. Moment says whether the shared prefix's cache was "warm" when the planner decided
// on the compaction (a declared, priced rebase) or "cold" (the rewrite costs nothing extra), as the compact.plan before the commit
// said; it is absent for a compaction with no plan before it (an emergency compaction, or one a person asked for), whose moment nobody
// chose and whose price the log does not tell. Mode is how the thread was folded, in the State's words: "fork" (the compactor model's
// patch), "mask" (bulky results folded without a model) or "emergency" (the harness's own safety net); absent when the State does not
// know the commit. Fallback says the compactor's patch could not be used and the harness folded the thread with its own.
// HitWorth is false when the previous request's cache hit was too small for the free rewrite to be worth a note; it is absent
// (and so true, as before) for events recorded without it.
type CompactX struct {
	wire.Compact
	Moment   string `json:"moment,omitempty"`
	Mode     string `json:"mode,omitempty"`
	Fallback bool   `json:"fallback,omitempty"`
	HitWorth *bool  `json:"hit_worth,omitempty"`
}

// ReqX is a req event with Mark: "epoch" when the agent took a new shared prefix before the request (layer.commit shared-sync, the
// terminal's new epoch on the hit-ratio line) or "rebase" when its thinking blocks were dropped before it (layer.commit
// thinking-strip); absent otherwise. A request answered after the mark is the one it affects.
type ReqX struct {
	wire.Req
	Mark string `json:"mark,omitempty"`
}

// ToolX is a tool event with Ms, the time the tool worked, and Waited, how long a person's answer to a question of it took (Ms is
// without it, and without any wait in line behind another agent's question).
type ToolX struct {
	wire.Tool
	Ms     int64 `json:"ms,omitempty"`
	Waited int64 `json:"waited,omitempty"`
}

// Tally is a new kind, sent only in a keyframe: how many events of the kinds whose number a page shows the keyframe stands for
// without carrying them. A keyframe carries only the newest cache breaks and compactions (the mirror's caps), so a page that counts
// the events it reduces adds these to its counts: Breaks cache breaks, Loud of them not quiet (wire.Break.Quiet) and Compacts
// compactions. Each is a number to add, never a total, so the order a page reduces a keyframe in does not matter.
type Tally struct {
	wire.Base
	Breaks   int `json:"breaks"`
	Loud     int `json:"loud"`
	Compacts int `json:"compacts"`
}

// extKinds names the kind of each extension type.
var extKinds = map[reflect.Type]string{
	reflect.TypeOf(&StateX{}): "state", reflect.TypeOf(&UseX{}): "use", reflect.TypeOf(&ToolX{}): "tool",
	reflect.TypeOf(&CompactX{}): "compact", reflect.TypeOf(&ReqX{}): "req", reflect.TypeOf(&Tally{}): "tally",
}

// kindOf names the kind of any event of the vocabulary, the extensions included ("" for an unknown type).
func kindOf(e wire.Event) string {
	if k := wire.KindOf(e); k != "" {
		return k
	}
	return extKinds[reflect.TypeOf(e)]
}

// baseIndex caches, per event type, the field index of its Base.
var baseIndex sync.Map // reflect.Type -> []int

// baseOf returns a pointer to the head of an event, of any type of the vocabulary, so that the journal can stamp t, k, seq and at.
func baseOf(e wire.Event) *wire.Base {
	v := reflect.ValueOf(e)
	if v.Kind() != reflect.Pointer || v.IsNil() {
		return nil
	}
	el := v.Elem()
	t := el.Type()
	idx, ok := baseIndex.Load(t)
	if !ok {
		f, found := t.FieldByName("Base")
		if !found || f.Type != reflect.TypeOf(wire.Base{}) {
			return nil
		}
		idx = f.Index
		baseIndex.Store(t, idx)
	}
	return el.FieldByIndex(idx.([]int)).Addr().Interface().(*wire.Base)
}

// class is how the hub treats an event's frame for a slow page.
type class struct {
	critical    bool
	coalescable bool
	key         string
}

// criticalKinds are never coalesced and never dropped.
var criticalKinds = map[string]bool{
	"ask": true, "answer": true, "state": true, "agent": true, "goal": true, "final": true, "turn": true, "tool": true, "say": true,
	"stream": true, "sys": true, "refuse": true, "interrupt": true, "steer": true, "break": true, "compact": true, "req": true,
}

// classOf is the class of an event of the tab: critical, coalescable with its key, or ordinary (more). firstCkpt says whether a
// checkpoint event is the first of its id.
func classOf(tab, kind string, e wire.Event, firstCkpt bool) class {
	switch {
	case criticalKinds[kind]:
		return class{critical: true}
	case kind == "ckpt":
		if firstCkpt {
			return class{critical: true}
		}
		if c, ok := e.(*wire.Ckpt); ok {
			return class{coalescable: true, key: "ckpt/" + tab + "/" + c.CID}
		}
	case kind == "use":
		return class{coalescable: true, key: "use/" + tab + "/" + agentOf(e)}
	case kind == "layers":
		return class{coalescable: true, key: "layers/" + tab + "/" + agentOf(e)}
	case kind == "diff":
		if d, ok := e.(*wire.Diff); ok {
			return class{coalescable: true, key: "diff/" + tab + "/" + d.File}
		}
	case kind == "gov", kind == "warm", kind == "plan", kind == "verdict":
		return class{coalescable: true, key: kind + "/" + tab}
	}
	return class{}
}

// agentOf is the agent an event of a per-agent kind is about.
func agentOf(e wire.Event) string {
	switch v := e.(type) {
	case *wire.Use:
		return v.ID
	case *UseX:
		return v.ID
	case *wire.Layers:
		return v.ID
	}
	return ""
}
