package kv

import (
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/anemos-labs/sleipnir/internal/core"
	"github.com/anemos-labs/sleipnir/internal/events"
)

// Archive keeps every turn an agent ever had, whether or not compaction has
// since folded it out of the prompt. This is what makes compaction reversible:
// a spine line points at turn ids, and recall pages the originals back in.
//
// Turns are stored content-addressed in the blob store and read back on demand. The
// in-memory index holds one small fixed-size entry per turn (id, role, blob
// reference, stored size and a capped search preview), never the turn: a long
// session keeps a few hundred bytes per turn in RAM however large its tool output
// was. The index is append-ordered (turn ids arrive ascending), so a Put is O(1);
// it is rebuilt by whoever replays the event log on resume, and released when its
// agent is retired (Release) or the session ends (Close).
type Archive struct {
	blobs events.Blobs

	mu      sync.RWMutex
	byAgent map[string]*agentIndex
	pending map[string][]func() // Defer: what fills an agent's index on its first read; under mu

	loadMu sync.Mutex // held while a deferred fill runs, so that a reader that comes meanwhile waits for it
}

// agentIndex is one agent's entries in ascending turn-id order.
type agentIndex struct {
	entries []archiveEntry
}

// archiveEntry is everything the archive keeps in memory about a turn.
type archiveEntry struct {
	id   core.TurnID
	ref  core.Hash // the stored turn in the blob store
	role core.Role
	// size is the length of the stored turn in bytes: what reading it costs, known
	// before it is read, so a Range can stay inside its budget without decoding.
	size    uint32
	preview string // lower-cased search text, capped and cut from the ends of the turn
}

const (
	// previewHead and previewTail are how many bytes of a turn's text (from its start
	// and from its end, where results and errors usually are) the search index keeps.
	previewHead = 320
	previewTail = 96

	// MaxRangeTurns and MaxRangeBytes bound what one Range call reads: a request for
	// "t1-t99999999" is answered with the first turns that fit, not with the whole
	// archive, and the caller is told there is more (RangeLimit).
	MaxRangeTurns = 200
	MaxRangeBytes = 1 << 20
)

// NewArchive returns an archive over a blob store.
func NewArchive(b events.Blobs) *Archive {
	return &Archive{blobs: b, byAgent: map[string]*agentIndex{}}
}

// Put stores a turn.
func (a *Archive) Put(agent string, t core.Turn) error {
	raw, err := core.MarshalStable(t)
	if err != nil {
		return err
	}
	ref, err := a.blobs.Put(raw)
	if err != nil {
		return err
	}
	e := archiveEntry{id: t.ID, ref: ref, role: t.Role, size: sizeU32(len(raw)), preview: buildPreview(searchText(t))}
	a.mu.Lock()
	defer a.mu.Unlock()
	ix := a.byAgent[agent]
	if ix == nil {
		ix = &agentIndex{}
		a.byAgent[agent] = ix
	}
	n := len(ix.entries)
	if n == 0 || t.ID > ix.entries[n-1].id {
		ix.entries = append(ix.entries, e) // the ordinary case: ids arrive ascending
		return nil
	}
	pos := sort.Search(n, func(i int) bool { return ix.entries[i].id >= t.ID })
	if pos < n && ix.entries[pos].id == t.ID {
		ix.entries[pos] = e // idempotent re-put
		return nil
	}
	ix.entries = append(ix.entries, archiveEntry{})
	copy(ix.entries[pos+1:], ix.entries[pos:])
	ix.entries[pos] = e
	return nil
}

// sizeU32 saturates an integer size into the uint32 range, mapping negative values to zero.
func sizeU32(n int) uint32 {
	if n < 0 {
		return 0
	}
	if n > 1<<32-1 {
		return 1<<32 - 1
	}
	return uint32(n)
}

// Defer registers fill to fill an agent's index the first time it is read (Range, RangeLimit, Search, Len), instead of now:
// re-indexing a long session's turns on resume reads its whole log, and most sessions never recall a folded turn. fill runs
// once, without the archive's lock held (it calls Put), and every reader of that agent waits until it has run. Turns Put
// meanwhile are kept: entries are ordered by turn id and a re-put of a turn replaces it. Release and Close drop fills that
// have not run.
func (a *Archive) Defer(agent string, fill func()) {
	a.mu.Lock()
	if a.pending == nil {
		a.pending = map[string][]func(){}
	}
	a.pending[agent] = append(a.pending[agent], fill)
	a.mu.Unlock()
}

// load runs the deferred fills of an agent, once, before a read of its index.
func (a *Archive) load(agent string) {
	a.mu.RLock()
	n := len(a.pending[agent])
	a.mu.RUnlock()
	if n == 0 {
		return
	}
	a.loadMu.Lock()
	defer a.loadMu.Unlock()
	a.mu.RLock()
	fills := a.pending[agent]
	a.mu.RUnlock()
	for _, fill := range fills {
		fill()
	}
	// removed only now: a reader that comes while they run finds them still pending and waits on loadMu
	a.mu.Lock()
	if len(a.pending[agent]) == len(fills) {
		delete(a.pending, agent)
	} else {
		a.pending[agent] = slices.Clone(a.pending[agent][len(fills):]) // registered while the others ran
	}
	a.mu.Unlock()
}

// Release drops the index of one agent (a retired agent has no further use for it).
// The turns stay in the blob store; only the in-memory entries go. A Put for the same
// agent afterwards starts a new index, so a run that was still winding down when its
// agent was retired costs a few entries, not a leak.
func (a *Archive) Release(agent string) {
	a.loadMu.Lock() // a fill that is running finishes first, so that it cannot bring the index back
	defer a.loadMu.Unlock()
	a.mu.Lock()
	delete(a.byAgent, agent)
	delete(a.pending, agent)
	a.mu.Unlock()
}

// Close drops every index, at the end of a session.
func (a *Archive) Close() {
	a.loadMu.Lock()
	defer a.loadMu.Unlock()
	a.mu.Lock()
	a.byAgent = map[string]*agentIndex{}
	a.pending = nil
	a.mu.Unlock()
}

// Range loads the turns from..to (inclusive) that exist for the agent, at most
// MaxRangeTurns of them and MaxRangeBytes of stored turn (always at least one), oldest
// first. A range that holds more is cut where the budget ends; use RangeLimit to be
// told.
func (a *Archive) Range(agent string, from, to core.TurnID) ([]core.Turn, error) {
	turns, _, err := a.RangeLimit(agent, from, to, MaxRangeTurns, MaxRangeBytes)
	return turns, err
}

// RangeLimit is Range with the caller's budget. It counts the stored size of each turn
// before reading it, so a request over a huge range reads only what fits: at most
// maxTurns turns and, after the first, no more than maxBytes bytes of stored turns
// (a value <= 0 means the package default). more is true when turns in the range
// were left out, and the next call should start after the last turn returned.
func (a *Archive) RangeLimit(agent string, from, to core.TurnID, maxTurns, maxBytes int) (turns []core.Turn, more bool, err error) {
	if maxTurns <= 0 {
		maxTurns = MaxRangeTurns
	}
	if maxBytes <= 0 {
		maxBytes = MaxRangeBytes
	}
	a.load(agent)
	a.mu.RLock()
	ix := a.byAgent[agent]
	if ix == nil {
		a.mu.RUnlock()
		return nil, false, nil
	}
	var refs []core.Hash
	used := 0
	i := sort.Search(len(ix.entries), func(k int) bool { return ix.entries[k].id >= from })
	for ; i < len(ix.entries) && ix.entries[i].id <= to; i++ {
		e := ix.entries[i]
		if len(refs) >= maxTurns || (len(refs) > 0 && used+int(e.size) > maxBytes) {
			more = true
			break
		}
		refs = append(refs, e.ref)
		used += int(e.size)
	}
	a.mu.RUnlock()
	turns = make([]core.Turn, 0, len(refs))
	for _, r := range refs {
		raw, err := a.blobs.Get(r)
		if err != nil {
			return nil, false, err
		}
		var t core.Turn
		if err := json.Unmarshal(raw, &t); err != nil {
			return nil, false, err
		}
		turns = append(turns, t)
	}
	return turns, more, nil
}

// Search finds archived turns mentioning the query terms, best first (Rank). It looks at the
// capped preview of each turn (its beginning and its end), not at the whole text. The previews are taken under the lock
// and ranked after it is released: a long query must not hold up the turns being archived meanwhile.
func (a *Archive) Search(agent, query string, limit int) []Hit {
	a.load(agent)
	a.mu.RLock()
	ix := a.byAgent[agent]
	if ix == nil {
		a.mu.RUnlock()
		return nil
	}
	docs := make([]Doc, len(ix.entries))
	for i, e := range ix.entries {
		docs[i] = Doc{Turn: e.id, preview: e.preview}
	}
	a.mu.RUnlock()
	return Rank(docs, query, limit)
}

// Len reports how many turns are archived for an agent.
func (a *Archive) Len(agent string) int {
	a.load(agent)
	a.mu.RLock()
	defer a.mu.RUnlock()
	if ix := a.byAgent[agent]; ix != nil {
		return len(ix.entries)
	}
	return 0
}

// NearbyTurns returns the last indexed ID below id and the first at or above it,
// omitting missing neighbors without reading the turns themselves.
func (a *Archive) NearbyTurns(agent string, id core.TurnID) []core.TurnID {
	a.load(agent)
	a.mu.RLock()
	defer a.mu.RUnlock()
	ix := a.byAgent[agent]
	if ix == nil {
		return nil
	}
	i := sort.Search(len(ix.entries), func(k int) bool { return ix.entries[k].id >= id })
	var ids []core.TurnID
	for _, e := range ix.entries[max(0, i-1):min(len(ix.entries), i+1)] {
		ids = append(ids, e.id)
	}
	return ids
}

// buildPreview is the search text kept for a turn: the lower-cased, white-space
// collapsed beginning and end of its text, in an allocation of its own. Cutting a
// substring of the lower-cased text would keep the whole text alive behind it.
func buildPreview(full string) string {
	// Keep outer padding from consuming either sample before whitespace folds.
	full = strings.TrimSpace(full)
	if len(full) <= 4*(previewHead+previewTail) {
		p := collapsed(full)
		if len(p) <= previewHead+previewTail {
			return strings.Clone(p)
		}
		return strings.Clone(headBytes(p, previewHead) + " … " + tailBytes(p, previewTail))
	}
	// Only the ends of a long text are looked at, with slack for the white space that
	// collapsing removes.
	head := collapsed(headBytes(full, 4*previewHead))
	tail := collapsed(tailBytes(full, 4*previewTail))
	return strings.Clone(headBytes(head, previewHead) + " … " + tailBytes(tail, previewTail))
}

// collapsed lower-cases s and folds every run of white space to one space.
func collapsed(s string) string { return strings.Join(strings.Fields(strings.ToLower(s)), " ") }

// headBytes returns at most the first n bytes of s, ending on a character boundary.
func headBytes(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

// tailBytes returns at most the last n bytes of s, starting on a character boundary.
func tailBytes(s string, n int) string {
	if len(s) <= n {
		return s
	}
	from := len(s) - n
	for from < len(s) && !utf8.RuneStart(s[from]) {
		from++
	}
	return s[from:]
}

// searchText builds searchable turn text from prose, reasoning, tool names/arguments, and tool
// results with block separators.
func searchText(t core.Turn) string {
	var sb strings.Builder
	for _, b := range t.Blocks {
		switch b.Kind {
		case core.BlockText, core.BlockThinking:
			sb.WriteString(b.Text)
		case core.BlockToolUse:
			sb.WriteString(b.ToolName)
			sb.WriteByte(' ')
			sb.Write(b.Input)
		case core.BlockToolResult:
			sb.WriteString(b.PlainText())
		}
		sb.WriteByte('\n')
	}
	return sb.String()
}

// clipper appends text to a builder up to a character budget and remembers that it
// ran out, so a huge turn is never rendered in full only to be cut afterwards.
type clipper struct {
	sb        strings.Builder
	max       int // 0: unbounded
	full      bool
	skip      int // bytes preceding the requested page
	badOffset bool
}

// add appends archive text until a positive byte limit is reached, cutting at a UTF-8 boundary and
// ignoring later additions once full.
func (c *clipper) add(s string) {
	if c.full || c.badOffset {
		return
	}
	if c.skip > 0 {
		if c.skip >= len(s) {
			c.skip -= len(s)
			return
		}
		if !utf8.RuneStart(s[c.skip]) {
			c.badOffset = true
			return
		}
		s, c.skip = s[c.skip:], 0
	}
	if c.max > 0 && c.sb.Len()+len(s) > c.max {
		room := c.max - c.sb.Len()
		for room > 0 && room < len(s) && !utf8.RuneStart(s[room]) {
			room--
		}
		if room > 0 {
			c.sb.WriteString(s[:room])
		}
		c.full = true
		return
	}
	c.sb.WriteString(s)
}

// FormatTurns renders archived turns as text for the recall tool, within
// maxChars. Tool results are shown in full up to the budget; the model asked
// for these turns specifically.
func FormatTurns(turns []core.Turn, maxChars int) string {
	c := &clipper{max: maxChars}
	c.turns(turns)
	if c.full {
		return c.sb.String() + "\n… [truncated; narrow the turn range]"
	}
	return c.sb.String()
}

// turns writes the archive representation until the page fills.
func (c *clipper) turns(turns []core.Turn) {
	for _, t := range turns {
		c.add(fmt.Sprintf("── t%d %s ──\n", t.ID, t.Role))
		for _, b := range t.Blocks {
			if c.full || c.badOffset {
				return
			}
			switch b.Kind {
			case core.BlockText:
				c.add(b.Text)
				c.add("\n")
			case core.BlockToolUse:
				c.add(fmt.Sprintf("[call %s %s]\n", b.ToolName, string(b.Input)))
			case core.BlockToolResult:
				c.add("[result]\n")
				c.add(b.PlainText())
				c.add("\n")
			}
		}
		if c.full || c.badOffset {
			return
		}
	}
}

// ErrNoSuchResult is returned by FormatResult for a tool-result index the turn does
// not have.
var ErrNoSuchResult = fmt.Errorf("no such tool result")

// FormatResult renders the idx-th tool result of an archived turn, the one a mask or
// excerpt placeholder names ("recall t13.7"), in full up to maxChars.
func FormatResult(t core.Turn, idx, maxChars int) (string, error) {
	c := &clipper{max: maxChars}
	if err := c.result(t, idx); err != nil {
		return "", err
	}
	if c.full {
		return c.sb.String() + "\n… [truncated; the result is longer than the output limit]", nil
	}
	return c.sb.String(), nil
}

// FormatArchivePage reads a byte window of a formatted turn or one tool result
// (nil index means the whole turn). More indicates that another page follows.
func FormatArchivePage(t core.Turn, result *int, offset, limit int) (text string, more bool, err error) {
	if offset < 0 || limit <= 0 {
		return "", false, fmt.Errorf("expected a nonnegative offset and positive limit")
	}
	c := &clipper{max: limit, skip: offset}
	if result == nil {
		c.turns([]core.Turn{t})
	} else if err := c.result(t, *result); err != nil {
		return "", false, err
	}
	if c.skip > 0 || c.badOffset {
		return "", false, fmt.Errorf("invalid byte offset %d; use the offset from the preceding page", offset)
	}
	if c.full && c.sb.Len() == 0 {
		return "", false, fmt.Errorf("limit too small for the next character; use at least 4 bytes")
	}
	return c.sb.String(), c.full, nil
}

// result writes only the requested tool result, counting results from zero.
func (c *clipper) result(t core.Turn, idx int) error {
	n := 0
	for _, b := range t.Blocks {
		if b.Kind != core.BlockToolResult {
			continue
		}
		if n == idx {
			c.add(fmt.Sprintf("── t%d.%d [result] ──\n", t.ID, idx))
			c.add(b.PlainText())
			return nil
		}
		n++
	}
	switch n {
	case 0:
		return fmt.Errorf("%w: t%d has no tool results", ErrNoSuchResult, t.ID)
	case 1:
		return fmt.Errorf("%w: the only result is t%d.0", ErrNoSuchResult, t.ID)
	default:
		return fmt.Errorf("%w: valid references are t%d.0 through t%d.%d", ErrNoSuchResult, t.ID, t.ID, n-1)
	}
}
