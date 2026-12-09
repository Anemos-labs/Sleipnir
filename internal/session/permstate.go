package session

import (
	"encoding/json"
	"path/filepath"

	"github.com/anemos-labs/sleipnir/internal/events"
	"github.com/anemos-labs/sleipnir/internal/perm"
)

// keepPermissions writes the permission mode, the git mode (which sessionGitMode reads back) and the allow rules given so far into the log when a turn ends and they are not what was written
// last. A resumed session reads them back (restorePermissions): what a person said yes to once is not asked again after --continue.
func (s *Session) keepPermissions() {
	if s.Perm == nil || s.Log == nil || s.opts.Delegated {
		return // a delegated run neither gains rules nor rewrites what the person's own session recorded
	}
	// The state is read and written in one step: two changes saved at once (a rule added from the web while another is taken back)
	// write their states in the order they were read, so the last one in the log is the state after both.
	s.permMu.Lock()
	defer s.permMu.Unlock()
	st := map[string]any{"mode": string(s.Perm.Mode()), "allow": s.Perm.Granted(), "git": s.Perm.GitMode()}
	// The deny and ask rules added while the session ran come back with the grants: a resume must not lift a restriction.
	if d := s.Perm.Added(perm.Deny); len(d) > 0 {
		st["deny"] = d
	}
	if a := s.Perm.Added(perm.Ask); len(a) > 0 {
		st["ask"] = a
	}
	b, _ := json.Marshal(st)
	s.mu.Lock()
	same := s.lastPerm == string(b)
	s.lastPerm = string(b)
	s.mu.Unlock()
	if !same {
		s.Log.Emit("", events.TypePermState, st)
	}
}

// restorePermissions gives a resumed session the rules its log ends with. A mode the person chose on this command line (anything but the default)
// wins over the one in the log, and bypass and yolo are never brought back: they are said again, on purpose, each time.
// A delegated run gets back only what restricts it: plan mode and the deny and ask rules. What it may do was fixed by the program
// that started it, and the session it names is that program's choice.
func (s *Session) restorePermissions() {
	type state struct {
		Mode  string   `json:"mode"`
		Allow []string `json:"allow"`
		Deny  []string `json:"deny"`
		Ask   []string `json:"ask"`
	}
	var last state
	found := false
	_ = events.ScanFilter(filepath.Join(s.Dir, "events.jsonl"), events.Types(events.TypePermState), func(e events.Event) error {
		if e.Type == events.TypePermState {
			// a state that does not decode is skipped: the last one that does stands, not a half-read mix of the two
			var st state
			if json.Unmarshal(e.Data, &st) == nil {
				last, found = st, true
			}
		}
		return nil
	})
	if !found {
		return
	}
	if m := perm.Mode(last.Mode); s.Perm.Mode() == perm.ModeDefault && m != perm.ModeBypass && m != perm.ModeYolo && m != "" && m != perm.ModeDefault && (!s.opts.Delegated || m == perm.ModePlan) {
		s.Perm.SetMode(m)
		s.restoredMode = last.Mode
	}
	for _, set := range []struct {
		a     perm.Action
		rules []string
	}{{perm.Deny, last.Deny}, {perm.Ask, last.Ask}, {perm.Allow, last.Allow}} {
		if set.a == perm.Allow && s.opts.Delegated {
			continue
		}
		for _, r := range set.rules {
			if rule, err := perm.ParseRule(set.a, r); err == nil {
				s.Perm.AddRule(perm.ScopeSession, rule)
				s.restoredRules++
			}
		}
	}
}

// SavePermissions writes the permission state into the log now, not at the end of the turn: a rule taken back must stay taken
// back for a session resumed before the turn ends.
func (s *Session) SavePermissions() { s.keepPermissions() }

// SetMode changes the permission mode and records it in the log at once, so that a page or a terminal that follows the log shows the
// mode in force from the moment it changed, not from the end of the next turn.
func (s *Session) SetMode(m perm.Mode) {
	s.Perm.SetMode(m)
	s.keepPermissions()
	if s.Log != nil {
		_ = s.Log.Flush()
	}
}

// RestoredPermissions says what a resumed session got back from its log: the mode (when it was not the default) and how many allow rules.
func (s *Session) RestoredPermissions() (mode string, rules int) {
	return s.restoredMode, s.restoredRules
}
