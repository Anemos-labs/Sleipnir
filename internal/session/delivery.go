package session

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/anemos-labs/sleipnir/internal/core"
	"github.com/anemos-labs/sleipnir/internal/delivery"
	"github.com/anemos-labs/sleipnir/internal/perm"
	"github.com/anemos-labs/sleipnir/internal/skills/mdfile"
)

// SetDelivery selects automation for the next objective. It keeps the standing delivery state (DeliverySettings) as well, so the
// page can compare a message's switches with the state it shows, and Run does not consume that state. Hosts serialize this
// with turns so queued messages cannot change the current objective's authority.
func (s *Session) SetDelivery(fix, merge bool) {
	s.mu.Lock()
	o := delivery.Options{AutoFix: fix, AutoMerge: merge}
	if o != s.deliveryIntent {
		s.deliveryChanged = true
	}
	s.deliveryOptions = o
	s.deliveryIntent = o
	s.mu.Unlock()
}

// DeliverySettings is the person's standing delivery state (the composer's switches): what Run's next objective is authorized
// with when no message carries its own. Run consumes deliveryOptions, not this.
func (s *Session) DeliverySettings() (fix, merge bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.deliveryIntent.AutoFix, s.deliveryIntent.AutoMerge
}

// DeliveryCommand sets the session's delivery state or explicitly resumes a paused workflow. The host executes commands between
// turns. The state stands until it is changed: every objective that follows runs with it unless its message carries switches of
// its own.
func (s *Session) DeliveryCommand(arg string) string {
	f := strings.Fields(arg)
	if len(f) == 0 {
		return "usage: /delivery fix|merge|both|off|resume (the choice stands until changed)"
	}
	switch f[0] {
	case "fix", "merge", "both":
		if s.Perm != nil && s.Perm.GitMode() != perm.GitHub {
			// The objective would run without them (Run says so then): say it now, when the person can still change the access.
			m := s.Perm.GitMode()
			return fmt.Sprintf("auto-fix and auto-merge need full GitHub access; this session's is %s (--git %s): /restart --git github allows them", perm.GitName(m), m)
		}
	}
	switch f[0] {
	case "fix":
		s.SetDelivery(true, false)
	case "merge":
		s.SetDelivery(false, true)
	case "both":
		s.SetDelivery(true, true)
	case "off":
		s.SetDelivery(false, false)
		c, err := delivery.Load(filepath.Join(s.Dir, "delivery.json"), s.deliveryExec(s.opts.Cwd))
		if err != nil {
			return err.Error()
		}
		if c.State.Objective != "" {
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			if err := c.Pause(ctx); err != nil {
				return err.Error()
			}
			// No merge request is pending any more: the saved objective is let go, so the next authorized objective starts fresh
			// instead of waiting behind it.
			c.State = delivery.State{}
			if err := c.Save(); err != nil {
				return err.Error()
			}
		}
		s.delivery = nil
	case "resume":
		c, err := delivery.Load(filepath.Join(s.Dir, "delivery.json"), s.deliveryExec(s.opts.Cwd))
		if err != nil {
			return err.Error()
		}
		if c.State.Objective == "" || c.State.Phase == "merged" || c.State.Phase == "ready" {
			return "no delivery workflow to resume"
		}
		// The opening bound counts failures inside one run; an explicit resume starts a new run and earns a fresh budget,
		// so the saved counter does not pause the resumed run on its first discovery.
		c.State.OpenAttempts = 0
		if err := c.Save(); err != nil {
			return err.Error()
		}
		s.delivery = c
		s.SetDelivery(c.State.AutoFix, c.State.AutoMerge)
		return "delivery restored; send a message to continue the saved objective"
	default:
		return "usage: /delivery fix|merge|both|off|resume"
	}
	return "GitHub automation set: " + f[0] + ", until changed"
}

// reviewGuide rides on a delivered objective while auto-fix is on: a review bot's comments are answered before the work ends --
// a finding with a thread by a reply in it, then resolving it; a finding without one (outside the diff, a nitpick) by a comment on
// the pull request naming its files, which is where those answers are read from. While auto-fix is off the controller's own
// read-only authority governs the review turns, and the guide is not added: resolving findings is not theirs to do.
const reviewGuide = "\n[Reviewers: answer every comment a review bot left on the pull request before the work ends. A finding that sits in a thread gets a reply in that thread (what changed, or why it does not apply) and is resolved there. A finding with no thread -- outside the diff, or a nitpick -- is answered in a comment on the pull request that mentions @coderabbitai and names each file path it is about; that comment is where those answers are read from. The review stays red until every thread is resolved and every threadless finding has its comment.]"

// Run executes a turn and, when explicitly enabled, the durable GitHub lifecycle.
// Waiting on remote checks consumes no model requests. The process owns the loop,
// so disconnecting a browser does not cancel it; cancellation pauses it.
func (s *Session) Run(ctx context.Context, objective string) (*Result, error) {
	s.mu.Lock()
	o := s.deliveryOptions
	s.deliveryOptions = delivery.Options{} // the one-shot authorization is spent; the standing intent stays
	if o.AutoFix || o.AutoMerge {
		s.deliveryIntent = o // a message carried its own state: it becomes the standing one
	}
	o = delivery.Options{AutoFix: s.deliveryIntent.AutoFix || o.AutoFix, AutoMerge: s.deliveryIntent.AutoMerge || o.AutoMerge}
	fresh := s.deliveryChanged
	s.deliveryChanged = false
	s.mu.Unlock()
	enabled := o.AutoFix || o.AutoMerge
	if enabled && s.Perm != nil && s.Perm.GitMode() != perm.GitHub {
		// Auto-fix and auto-merge push and change the pull request: the git mode decides whether anything may leave the machine,
		// and the objective runs without them, unchanged.
		s.notice("", fmt.Sprintf("delivery: auto-fix and auto-merge need the github git mode; this session's is %s, so this objective runs locally (--git github, or permissions.git, allows them)", s.Perm.GitMode()))
		enabled = false
	}
	if !enabled {
		return s.runTurn(ctx, objective)
	}
	c, objective, err := s.claimDelivery(ctx, objective, o, fresh)
	if err != nil {
		if fresh {
			// No objective was selected (revoking the paused one's merge request failed, say): the change made after the pause
			// still stands, so a retry with the same switches starts the new objective instead of keeping the paused one.
			s.mu.Lock()
			s.deliveryChanged = true
			s.mu.Unlock()
		}
		return nil, err
	}
	if c == nil {
		return s.runTurn(ctx, objective)
	}
	s.delivery = c
	completed := false
	defer func() {
		if !completed {
			if s.opts.Sink != nil {
				s.opts.Sink.Notice("", "delivery", "GitHub delivery paused; use /delivery resume, then send a message to continue the saved objective.")
			}
			pause, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			if err := c.Pause(pause); err != nil && s.opts.Sink != nil {
				s.opts.Sink.Notice("", "warn", "Could not pause GitHub automation: "+err.Error())
			}
		}
		s.delivery = nil // subsequent objectives require fresh authorization or explicit resume
	}()
	var result *Result
	// A post-merge checkpoint needs verification, not a second implementation or PR.
	if c.State.ReleaseCommit == "" {
		prompt := objective + fmt.Sprintf("\n[GitHub delivery for this objective: auto-fix=%t, auto-merge=%t. Implement and verify the work, then directly commit, push and create or reuse its pull request. Inspect CI and reviews including CodeRabbit. Preserve the objective and repair existing tasks. The harness handles waiting and merging; do not enable auto-merge or merge through tools yourself.]", o.AutoFix, o.AutoMerge)
		if o.AutoFix {
			prompt += reviewGuide
		}
		result, err = s.runTurn(ctx, prompt+delivery.WorktreeHint)
		if err != nil {
			return result, err
		}
		if result != nil {
			if err := c.RecordWorktree(ctx, result.Text); err != nil {
				return result, err
			}
		}
	}
	for {
		if ctx.Err() != nil {
			return result, ctx.Err()
		}
		if budget := s.Budget(); budget > 0 && s.Cost() >= budget {
			return result, fmt.Errorf("delivery paused: budget reached")
		}
		d, err := c.Step(ctx)
		if err != nil {
			c.State.Phase = "paused"
			_ = c.Save()
			return result, fmt.Errorf("delivery paused: %w", err)
		}
		s.Log.Emit("", "delivery.state", map[string]any{"phase": d.Phase, "pr": c.State.PR, "head": c.State.Head, "auto_fix": o.AutoFix, "auto_merge": o.AutoMerge})
		if s.opts.Sink != nil {
			s.opts.Sink.Notice("", "delivery", d.Phase+": "+c.State.PR)
		}
		if d.Done {
			completed = true
			if result == nil {
				result, _ = s.result(nil, nil)
				if s.Agent != nil {
					result.Usage, _ = s.Agent.Usage()
					result.CostUSD = s.Cost()
				}
				result.Text = "Delivery complete: " + c.State.PR
			}
			return result, nil
		}
		if d.Prompt != "" {
			if d.ReadOnly {
				// remote review text steers this turn: with auto-fix off it holds no authority to change code
				result, err = s.runPlanTurn(ctx, d.Prompt)
			} else {
				result, err = s.runTurnWith(ctx, d.Prompt, "", core.OriginTask)
			}
			if err != nil {
				return result, err
			}
			if d.Phase == "opening" && result != nil {
				if err := c.RecordWorktree(ctx, result.Text); err != nil {
					return result, err
				}
			}
			if d.AssessRelease && result != nil {
				if err := c.RecordRelease(result.Text); err != nil {
					return result, err
				}
			}
			if d.AssessReview && result != nil {
				if err := c.RecordReview(result.Text); err != nil {
					return result, err
				}
			}
			continue
		}
		timer := time.NewTimer(d.Wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return result, ctx.Err()
		case <-timer.C:
		}
	}
}

// unfinishedDelivery reports whether a checkpoint holds an objective whose delivery neither merged nor settled: one that
// /delivery resume can continue.
func unfinishedDelivery(st delivery.State) bool {
	return st.Objective != "" && st.Phase != "merged" && st.Phase != "ready"
}

// pausedDeliveryNotice tells the person that a message ran without delivery because a saved objective waits, and how to
// continue it or let it go.
const pausedDeliveryNotice = "delivery: a saved objective is paused and unfinished, so this message runs without GitHub delivery and the saved objective is kept; /delivery resume, then a message, continues it; /delivery off drops it"

// claimDelivery picks the controller an authorized objective runs under and the objective text its first turn carries. A
// workflow restored by /delivery resume continues its saved objective. Otherwise the checkpoint starts a new objective, unless
// it holds an unfinished one and the delivery state was not changed since (fresh false): that objective is never replaced by
// the standing state left as it was. Its outstanding merge request is revoked, the person is told, and the controller
// returned is nil, so the message runs without delivery. A state chosen after the pause (fresh) starts the new objective.
func (s *Session) claimDelivery(ctx context.Context, objective string, o delivery.Options, fresh bool) (*delivery.Controller, string, error) {
	dir := s.opts.Cwd
	if c := s.delivery; c != nil {
		c.Exec = s.deliveryExec(dir)
		c.State.Options = o
		return c, c.State.Objective, nil
	}
	c, err := delivery.Load(filepath.Join(s.Dir, "delivery.json"), s.deliveryExec(dir))
	if err != nil {
		return nil, objective, err
	}
	if c.State.MergeEnabled {
		if err := c.Pause(ctx); err != nil {
			return nil, objective, err
		}
	}
	if unfinishedDelivery(c.State) && !fresh {
		if c.State.Phase != "paused" {
			// a run that ended without pausing (the process stopped mid-objective) is checkpointed as what it is now
			if err := c.Pause(ctx); err != nil {
				return nil, objective, err
			}
		}
		s.notice("", pausedDeliveryNotice)
		return nil, objective, nil
	}
	if err := c.Start(objective, o); err != nil {
		return nil, objective, err
	}
	return c, objective, nil
}

// deliveryExec applies explicit session restrictions to objective-authorized GitHub
// commands. Checkbox authority covers the default ask policy, never a deny rule.
func (s *Session) deliveryExec(dir string) delivery.Exec {
	run := delivery.Command
	if s.deliveryCommand != nil {
		run = s.deliveryCommand
	}
	exec := run(dir)
	return func(ctx context.Context, name string, args ...string) ([]byte, error) {
		words := []string{name}
		for _, arg := range args {
			words = append(words, mdfile.ShellQuote(arg))
		}
		command := strings.Join(words, " ")
		if s.Perm != nil {
			req := perm.Request{Agent: RootAgent, Role: agentRole, Tool: "bash", Command: command, Cwd: dir, Writes: len(args) > 1 && args[0] == "pr" && args[1] == "merge"}
			c := s.Perm.Classify(req)
			if c.Verdict == perm.Deny && !c.NoOneToAsk {
				return nil, fmt.Errorf("delivery permission denied: %s", c.Why)
			}
			if c.Verdict != perm.Allow && c.Rule != "" {
				if d := s.Perm.Check(ctx, req); !d.Allow {
					return nil, fmt.Errorf("delivery permission denied: %s", d.Reason)
				}
			}
		}
		out, err := exec(ctx, name, args...)
		ref, storeErr := s.Blobs.Put(out)
		if storeErr != nil {
			return out, errors.Join(err, fmt.Errorf("save delivery evidence: %w", storeErr))
		}
		data := map[string]any{"command": command, "cwd": dir, "ref": ref, "error": err != nil}
		if err != nil {
			data["reason"] = err.Error()
		}
		if _, logErr := s.Log.Emit("", "delivery.evidence", data); logErr != nil {
			return out, errors.Join(err, logErr)
		}
		return out, err
	}
}

// runPlanTurn runs one turn that may only read (perm.ReadOnly), whatever the session's mode and rules; the mode itself is left
// alone, so a change the person makes meanwhile stays. The engine is held read-only for the turn too, so child agents, which run
// under their own contexts, cannot write on its behalf.
func (s *Session) runPlanTurn(ctx context.Context, goal string) (*Result, error) {
	if s.Perm != nil {
		defer s.Perm.HoldReadOnly()()
	}
	return s.runTurnWith(perm.ReadOnly(ctx), goal, "", core.OriginTask)
}
