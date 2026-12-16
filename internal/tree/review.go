package tree

import (
	"fmt"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/anemos-labs/sleipnir/internal/acp"
)

// Review modes of a policy (Policy.Review).
const (
	// ReviewCrossFamily requires code an agent changed to be reviewed, before it answers, by a child on a model of a family
	// that wrote none of it. It is the default: models of one family share blind spots, and a reviewer of another family finds
	// what the author's family does not see.
	ReviewCrossFamily = "cross-family"
	// ReviewAny requires a review by any child before the agent answers.
	ReviewAny = "any"
	// ReviewOff requires none.
	ReviewOff = "off"
)

// gateways are the first segment of model references that name a marketplace or router rather than the model's maker: the maker
// is the next segment ("heimdallm/deepseek/deepseek-v4.1-flash" is deepseek's), or the model's own name.
var gateways = map[string]bool{"heimdallm": true, "openrouter": true, "opencode-go": true, "together": true, "fireworks": true,
	"groq": true, "deepinfra": true, "chatgpt": true, "bedrock": true, "vertex": true, "azure": true}

// FamilyOf is the family of a model reference: who made the model, as far as the reference says. A rule's Family wins over it.
func FamilyOf(ref string) string {
	ref = strings.ToLower(strings.TrimSpace(ref))
	if name, ok := strings.CutPrefix(ref, ExternalPrefix); ok {
		return name
	}
	segs := strings.Split(ref, "/")
	switch {
	case len(segs) >= 3:
		return segs[1]
	case len(segs) == 2 && !gateways[segs[0]]:
		return segs[0]
	}
	name := segs[len(segs)-1]
	end := strings.IndexFunc(name, func(r rune) bool { return r == '-' || r == '.' || r == '_' || r == ':' || (r >= '0' && r <= '9') })
	if end > 0 {
		name = name[:end]
	}
	return name
}

// family is a rule's family: its Family when set, else what its reference says.
func (r ModelRule) family() string {
	if f := strings.ToLower(strings.TrimSpace(r.Family)); f != "" {
		return f
	}
	return FamilyOf(r.Ref)
}

// reviewMode is the policy's review mode, with the default.
func (p Policy) reviewMode() string {
	switch m := strings.ToLower(strings.TrimSpace(p.Review)); m {
	case ReviewAny, ReviewOff:
		return m
	}
	return ReviewCrossFamily
}

// changes is what an agent changed and no review covers yet: how many writes, which families wrote it, and how often the agent was asked
// for a review of it.
type changes struct {
	writes  int
	authors map[string]bool
	asked   int
}

// maxReviewAsks is how often an agent is asked for the review it owes: one that could not get it by then says so in its answer.
const maxReviewAsks = 3

// familyOfAgentLocked is the family of an agent's model (the root's is the session model's).
func (t *Tree) familyOfAgentLocked(id string) string {
	if n := t.nodes[id]; n != nil {
		return n.rule.family()
	}
	for _, r := range t.pol.Models {
		if r.Ref == t.d.RootModel {
			return r.family()
		}
	}
	return FamilyOf(t.d.RootModel)
}

// noteChangeLocked records writes of code in an agent's directory, and the families that wrote it.
func (t *Tree) noteChangeLocked(id string, writes int, families ...string) {
	if t.changed == nil {
		t.changed = map[string]*changes{}
	}
	c := t.changed[id]
	if c == nil {
		c = &changes{authors: map[string]bool{}}
		t.changed[id] = c
	}
	c.writes += writes
	for _, f := range families {
		if f != "" {
			c.authors[f] = true
		}
	}
}

// NoteWrite records that an agent wrote a file (an absolute path) in its directory: the agent's own work, which a review must
// then cover, and, in a child's tree, whose work the file is when it is merged.
func (t *Tree) NoteWrite(id, path string) {
	t.mu.Lock()
	t.noteChangeLocked(id, 1, t.familyOfAgentLocked(id))
	n := t.treeOfLocked(id)
	var root string
	if n != nil {
		root = n.wt.Path
	}
	t.mu.Unlock()
	if n == nil {
		return
	}
	if rel, ok := relIn(root, path); ok { // outside the lock: it reads the file system
		t.mu.Lock()
		n.wrote = noteAuthor(n.wrote, rel, id)
		t.mu.Unlock()
	}
}

// treeOfLocked is the node whose worktree an agent works in: itself, or the nearest ancestor with one; nil for the checkout.
func (t *Tree) treeOfLocked(id string) *Node {
	for n := t.nodes[id]; n != nil; n = t.nodes[n.Parent] {
		if n.wt != nil {
			return n
		}
	}
	return nil
}

// noteAuthor records agent as the last to write rel in m, which it returns (made when nil). The lists are replaced, never
// changed in place, so a copy of m taken for a merge stays as it was.
func noteAuthor(m map[string][]string, rel, agent string) map[string][]string {
	if m == nil {
		m = map[string][]string{}
	}
	m[rel] = append(slices.DeleteFunc(slices.Clone(m[rel]), func(a string) bool { return a == agent }), agent)
	return m
}

// relIn is p relative to root, slash-separated, when it lies inside it; symbolic links of root and of p's directory are
// resolved first, as a tool may have resolved them in the path it wrote.
func relIn(root, p string) (string, bool) {
	if r, err := filepath.EvalSymlinks(root); err == nil {
		root = r
	}
	if d, err := filepath.EvalSymlinks(filepath.Dir(p)); err == nil {
		p = filepath.Join(d, filepath.Base(p))
	}
	rel, err := filepath.Rel(root, p)
	if err != nil || !filepath.IsLocal(rel) {
		return "", false
	}
	return filepath.ToSlash(rel), true
}

// noteMergeLocked records that a child's work (files of it) was merged into its parent: code the child's family wrote, and whatever
// families had written the child's own. Work that a review covered in the child is not the parent's to have reviewed again.
func (t *Tree) noteMergeLocked(child *Node, files int) {
	if t.coveredLocked(child.ID) {
		return
	}
	fams := []string{child.rule.family()}
	if c := t.changed[child.ID]; c != nil {
		for f := range c.authors {
			fams = append(fams, f)
		}
	}
	t.noteChangeLocked(child.Parent, files, fams...)
}

// coveredLocked reports whether a review covers what an agent changed: one that ended well and was read, by a family that wrote none of
// it (any family under ReviewAny). It covers the writes it saw and the fixes after it, which are no more than those: asking again for
// every fix of what a review found would never end.
func (t *Tree) coveredLocked(id string) bool {
	c := t.changed[id]
	if c == nil {
		return false
	}
	for _, cid := range t.order {
		n := t.nodes[cid]
		if n.Parent != id || n.Work != WorkReview || n.state != StateIdle && n.state != StateClosed || n.stop == "" || n.stop == acp.StopCancelled || n.unread || n.err != "" || n.saw == 0 || c.writes-n.saw > max(3, n.saw) {
			continue
		}
		if t.pol.reviewMode() == ReviewAny || !c.authors[n.rule.family()] {
			return true
		}
	}
	return false
}

// reviewerLocked is the model a review for caller runs on when it names none: the first allowed of a family that wrote none of the code
// caller has changed (or, with no change on record, not caller's own). "" leaves it to the policy.
func (t *Tree) reviewerLocked(caller string, vision bool) string {
	if t.pol.reviewMode() != ReviewCrossFamily {
		return ""
	}
	authors := map[string]bool{t.familyOfAgentLocked(caller): true}
	if c := t.changed[caller]; c != nil && len(c.authors) > 0 {
		authors = c.authors
	}
	for _, r := range t.allowedLocked(WorkReview) {
		if !authors[r.family()] && !(vision && r.Blind) {
			return r.Ref
		}
	}
	return ""
}

// countsNotLocked reports whether a model is of a family that wrote what caller changed.
func (t *Tree) countsNotLocked(caller, model string) bool {
	c := t.changed[caller]
	if c == nil {
		return false
	}
	for _, r := range t.pol.Models {
		if r.Ref == model {
			return c.authors[r.family()]
		}
	}
	return false
}

// scratch reports whether the agent works in a copy that is thrown away: a reviewer runs, writes and changes there what it needs to
// check the work, and nothing of it is merged.
func (n *Node) scratch() bool { return n.Work == WorkReview && n.Isolation == IsoWorktree }

// reviewNoteLocked is what an agent that changed code is told before it may answer while no review covers the change; "" when none is
// required, one covers it, or none can be had (broke: the session's budget is spent). Only the agent the person talks to is told:
// its review covers what its children's work became, once, instead of one review for every part.
func (t *Tree) reviewNoteLocked(id string, broke bool) string {
	mode := t.pol.reviewMode()
	if id != t.d.Root || mode == ReviewOff || t.pol.Off || broke || t.openCountLocked() >= t.pol.MaxTotal {
		return ""
	}
	c := t.changed[id]
	if c == nil || len(c.authors) == 0 || t.coveredLocked(id) {
		return ""
	}
	if c.asked >= maxReviewAsks {
		return ""
	}
	authors := make([]string, 0, len(c.authors))
	for f := range c.authors {
		authors = append(authors, f)
	}
	sort.Strings(authors)
	var eligible []string
	for _, r := range t.allowedLocked(WorkReview) {
		if mode == ReviewAny || !c.authors[r.family()] {
			eligible = append(eligible, r.Ref+" ("+r.family()+")")
		}
	}
	if len(eligible) == 0 {
		// The policy allows no reviewer of another family: a cross-family review cannot be had, so none is required (ReviewAny
		// asks for one from any family).
		return ""
	}
	c.asked++
	var b strings.Builder
	fmt.Fprintf(&b, "[harness] Before you answer: you changed code (written by models of the %s %s), and it has not been reviewed by a model of another family. Start a child with work review (leave model out: it gets %s",
		strings.Join(authors, ", "), plural(len(authors), "family", "families"), eligible[0])
	if len(eligible) > 1 {
		b.WriteString("; or name one of " + strings.Join(eligible[1:], ", "))
	}
	b.WriteString("), tell it what changed, why, and how to check it (the files, the requirements, the commands that test it); wait for its report and read it; then fix each finding that holds, or say in your answer why it does not. Your fixes need no second review. If it cannot be had, say so in your answer.")
	return b.String()
}

// allowedLocked lists the rules allowed for a kind of work: the policy's, or the session's model when it lists none.
func (t *Tree) allowedLocked(work string) []ModelRule {
	if len(t.pol.Models) == 0 {
		return []ModelRule{{Ref: t.d.RootModel}}
	}
	return t.pol.Allowed(work)
}

// plural picks a word by count.
func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

// familyCount is how many families the policy's models belong to.
func (p Policy) familyCount() int {
	seen := map[string]bool{}
	for _, r := range p.Models {
		seen[r.family()] = true
	}
	return len(seen)
}
