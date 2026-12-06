package session

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/anemos-labs/sleipnir/internal/agent"
	"github.com/anemos-labs/sleipnir/internal/core"
	"github.com/anemos-labs/sleipnir/internal/provider"
	"github.com/anemos-labs/sleipnir/internal/review"
	"github.com/anemos-labs/sleipnir/internal/tools"
)

// The command reviewer (permissions.review): before a shell command the rules let through runs, a small model reads it with the task
// and the agent's last turns, and a command it finds likely to destroy or expose more than intended is put to the person.

// buildReviewer makes the reviewer when permissions.review turns it on: its model is permissions.review.model, else the judge role's,
// else the session's.
func (s *Session) buildReviewer(ctx context.Context) error {
	rc := s.cfg.Permissions.Review
	level := strings.ToLower(strings.TrimSpace(rc.Level))
	if level == "" || level == review.LevelOff {
		return nil
	}
	j := &review.Judge{Reasoning: rc.Reasoning, Threshold: rc.Threshold}
	switch {
	case rc.Model != "":
		mr, err := ResolveModel(s.cfg, rc.Model)
		if err != nil {
			return fmt.Errorf("reviewer model %s: %w", rc.Model, err)
		}
		p, m, err := s.clientFor(mr)
		if err != nil {
			return fmt.Errorf("reviewer model %s: %w", rc.Model, err)
		}
		j.P, j.Model, s.reviewPrice = p, m.ID, m.Price
	case s.judgeP != nil:
		j.P, j.Model, s.reviewPrice = s.judgeP, s.judgeModel.ID, s.judgeModel.Price
	default:
		j.P, j.Model, s.reviewPrice = s.Provider, s.Model.ID, s.Model.Price
	}
	s.reviewer, s.reviewLevel = j, level
	return nil
}

// reviewCommand is the shell tool's review of a command an agent wants to run (shell.Options.Review): whether to put it to the
// person, and why in words. A command its level does not review, or one the reviewer could not judge, is not put (the rules already
// let it through); the second case says so in a notice.
func (s *Session) reviewCommand(ctx context.Context, agentID, command string) (bool, string) {
	j := s.reviewer
	if j == nil || !review.Reviews(s.reviewLevel, command) {
		return false, ""
	}
	v, resp, err := j.Assess(ctx, review.Context{Task: s.recent.task(), Recent: s.recent.of(agentID), Command: command})
	if resp != nil {
		usd := s.reviewPrice.USD(resp.Usage) // the reviewer's model, which need not be the session's
		if resp.CostUSD != nil {
			usd = *resp.CostUSD
		}
		s.mu.Lock()
		s.reviewUSD += usd
		s.mu.Unlock()
	}
	if err != nil {
		if ctx.Err() == nil {
			s.notice(agentID, "command review: the reviewer could not judge `"+clipLine(command, 80)+"` ("+clipLine(err.Error(), 160)+"); the rules let it through")
		}
		return false, ""
	}
	if !j.Flags(v) {
		return false, ""
	}
	why := fmt.Sprintf("the command reviewer finds it likely to do more than intended (%.0f%%)", v.Danger*100)
	if v.Reason != "" {
		why += ": " + v.Reason
	}
	return true, why
}

// recentTurns keeps what the command reviewer reads besides the command: the person's latest message and, per agent, its last few
// turns (its words and reasoning between two tool calls).
type recentTurns struct {
	mu   sync.Mutex
	ask  string
	cur  map[string]*strings.Builder
	done map[string][]string
}

// recentKept bounds what is kept of each agent: its last turns, each cut to recentTurnBytes.
const (
	recentKept      = 3
	recentTurnBytes = 1500
)

// setTask keeps the person's latest message.
func (r *recentTurns) setTask(text string) {
	r.mu.Lock()
	r.ask = text
	r.mu.Unlock()
}

// task is the person's latest message.
func (r *recentTurns) task() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.ask
}

// add keeps a piece of an agent's words or reasoning in its turn in progress.
func (r *recentTurns) add(agentID, text string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.cur == nil {
		r.cur = map[string]*strings.Builder{}
	}
	b := r.cur[agentID]
	if b == nil {
		b = &strings.Builder{}
		r.cur[agentID] = b
	}
	if b.Len() < recentTurnBytes {
		b.WriteString(text[:min(len(text), recentTurnBytes-b.Len())])
	}
}

// close ends an agent's turn in progress (a tool call began, a response ended).
func (r *recentTurns) close(agentID string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	b := r.cur[agentID]
	if b == nil || strings.TrimSpace(b.String()) == "" {
		return
	}
	delete(r.cur, agentID)
	if r.done == nil {
		r.done = map[string][]string{}
	}
	d := append(r.done[agentID], strings.TrimSpace(b.String()))
	if len(d) > recentKept {
		d = d[len(d)-recentKept:]
	}
	r.done[agentID] = d
}

// reset drops an agent's turn in progress (a failed attempt the retry replaces); its finished turns stay.
func (r *recentTurns) reset(agentID string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.cur, agentID)
}

// of is an agent's last turns, oldest first.
func (r *recentTurns) of(agentID string) []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := append([]string(nil), r.done[agentID]...)
	if b := r.cur[agentID]; b != nil && strings.TrimSpace(b.String()) != "" {
		out = append(out, strings.TrimSpace(b.String()))
	}
	return out
}

// recentSink is a sink that keeps an agent's words and reasoning for the command reviewer and passes everything on to next, the optional
// interfaces of a sink included.
type recentSink struct {
	next agent.Sink
	r    *recentTurns
}

var (
	_ agent.Sink      = recentSink{}
	_ agent.Resetter  = recentSink{}
	_ agent.SpendSink = recentSink{}
)

// Text keeps and passes on a piece of an agent's words.
func (s recentSink) Text(a, d string) { s.r.add(a, d); s.next.Text(a, d) }

// Thinking keeps and passes on a piece of the model's reasoning.
func (s recentSink) Thinking(a, d string) { s.r.add(a, d); s.next.Thinking(a, d) }

// ToolStart ends the agent's turn in progress and passes the call on.
func (s recentSink) ToolStart(a string, c core.Block) { s.r.close(a); s.next.ToolStart(a, c) }

// ToolEnd passes a finished call on.
func (s recentSink) ToolEnd(a string, c core.Block, res *tools.Result, took time.Duration) {
	s.next.ToolEnd(a, c, res, took)
}

// Response ends the agent's turn in progress and passes the response on.
func (s recentSink) Response(a string, r *provider.Response, hit float64) {
	s.r.close(a)
	s.next.Response(a, r, hit)
}

// Notice passes a notice on.
func (s recentSink) Notice(a, level, msg string) { s.next.Notice(a, level, msg) }

// Reset drops the agent's turn in progress, which the retry replaces, and passes the reset on to a sink that can take back what it
// showed.
func (s recentSink) Reset(a string) {
	s.r.reset(a)
	if r, ok := s.next.(agent.Resetter); ok {
		r.Reset(a)
	}
}

// Spent passes a side request's spend on to a sink that watches it.
func (s recentSink) Spent(a string) {
	if sp, ok := s.next.(agent.SpendSink); ok {
		sp.Spent(a)
	}
}
