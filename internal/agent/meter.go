package agent

import (
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/anemos-labs/sleipnir/internal/core"
	"github.com/anemos-labs/sleipnir/internal/cost"
)

// meter is the footer of every batch of tool results (withMeter): where the run stands, never what to do about it. A model plans
// around a limit it can see, so the line names the step (and the last one when the run has a fixed step limit), how full the
// context is, what has been spent against the budget that ends the run, and how long the run has taken. It goes into the newest
// turn and is never rewritten, so it costs a few tokens and leaves the cached prefix alone.
//
// step is the request that produced the batch, counted from 1; last is the step at which the run ends.
func (a *Agent) meter(step, last int) string {
	var parts []string
	if a.stepFinal {
		parts = append(parts, fmt.Sprintf("step %d of %d", step, last))
	} else {
		parts = append(parts, fmt.Sprintf("step %d", step))
	}
	a.mu.Lock()
	n, window := a.promptTokens, a.cfg.Model.ContextTokens
	share, model := a.hitShareLocked(), a.cfg.Model
	payback := a.comp.breakEven
	pending := a.comp.running || a.comp.ready != nil
	inferred := a.cfg.Model.WindowGuessed || (a.truncated && window == a.truncWindow)
	a.mu.Unlock()
	if n > 0 {
		if window > 0 && !inferred {
			parts = append(parts, fmt.Sprintf("context %d/%d tokens (%.0f%%)", n, window, 100*float64(n)/float64(window)))
		} else {
			parts = append(parts, "context "+meterTokens(n))
		}
	}
	if share > 0 {
		parts = append(parts, fmt.Sprintf("last input cached %.1f%%", 100*share))
	} else if share == 0 {
		// A provider that previously reported hits may omit the counter entirely.
		parts = append(parts, "last input: no cache reads reported")
	}
	if rates := meterRates(model); rates != "" {
		parts = append(parts, rates)
		if payback > 0 && !pending && share > 0 {
			parts = append(parts, fmt.Sprintf("est compaction break-even: %d cached requests", payback))
		}
	}
	if s := a.meterSpend(); s != "" {
		parts = append(parts, s)
	}
	parts = append(parts, meterElapsed(a.cfg.Now().Sub(a.runStart))+" elapsed")
	return "[meter] " + strings.Join(parts, " · ")
}

// meterRates shows estimated unit costs, not a bill. Omit placeholder prices,
// absent rates and explicit cache writes on automatically cached routes.
func meterRates(m cost.Model) string {
	if m.Provider == "unknown" || m.Plan {
		return ""
	}
	var rates []string
	add := func(label string, price float64) {
		if price > 0 {
			rates = append(rates, fmt.Sprintf("%s %g", label, price))
		}
	}
	p := m.Price
	add("input", p.InputPerM)
	// Gateway catalogues substitute the input rate for an unpublished read rate.
	if p.CacheReadPerM != p.InputPerM {
		add("read", p.CacheReadPerM)
	}
	add("output", p.OutputPerM)
	if m.Cache.Explicit {
		add("write5m", p.CacheWrite5mPerM)
		add("write1h", p.CacheWrite1hPerM)
	}
	if len(rates) == 0 {
		return ""
	}
	return "est USD/M tokens: " + strings.Join(rates, ", ")
}

// withMeter puts the meter line at the end of the batch's last tool result, as one more text part of its content. The turn keeps
// its shape: a route that renders tool results as messages of their own still ends the turn with a tool message, not with a
// message from the user that a model could read as a new request. A batch with no tool result is left as it is. The content is
// copied, never appended to in place, so a slice the event log or a spill still holds is not changed.
func withMeter(blocks []core.Block, line string) {
	for i := len(blocks) - 1; i >= 0; i-- {
		if blocks[i].Kind == core.BlockToolResult {
			content := make([]core.Block, 0, len(blocks[i].Result)+1)
			content = append(content, blocks[i].Result...)
			blocks[i].Result = append(content, core.Text("\n\n"+line))
			return
		}
	}
}

// IsMeter reports whether a block is the meter footer withMeter adds to a tool result's content.
func IsMeter(b core.Block) bool {
	return b.Kind == core.BlockText && strings.HasPrefix(b.Text, "\n\n[meter] ")
}

// meterSpend says what was spent, against the session's shared budget when it has one, else against the agent's own. Nothing is
// said when there is no budget and nothing billed (a plan's subscription, a local model), or when the cost is not a number.
func (a *Agent) meterSpend() string {
	limit, spent, whose := a.Budget(), 0.0, ""
	_, spent = a.Usage()
	if f := a.cfg.SharedBudget; f != nil {
		if l, s := f(); l > 0 {
			limit, spent, whose = l, s, " session"
		}
	}
	if math.IsNaN(spent) || math.IsInf(spent, 0) {
		return ""
	}
	switch {
	case limit > 0:
		return fmt.Sprintf("$%.2f of the $%.2f%s budget spent", spent, limit, whose)
	case spent > 0:
		return fmt.Sprintf("$%.2f spent", spent)
	}
	return ""
}

// meterTokens writes a token count the way the meter shows it: "850 tokens", "48k tokens", "1.2M tokens".
func meterTokens(n int) string {
	switch {
	case n >= 1_000_000:
		return fmt.Sprintf("%.1fM tokens", float64(n)/1e6)
	case n >= 1000:
		return fmt.Sprintf("%dk tokens", (n+500)/1000)
	}
	return fmt.Sprintf("%d tokens", n)
}

// meterElapsed writes a duration in whole minutes: "under a minute", "7 min", "1 h 05 min".
func meterElapsed(d time.Duration) string {
	m := int(d / time.Minute)
	switch {
	case m < 1:
		return "under a minute"
	case m < 60:
		return fmt.Sprintf("%d min", m)
	}
	return fmt.Sprintf("%d h %02d min", m/60, m%60)
}
