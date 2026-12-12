// Package events is Sleipnir's source of truth: an append-only, ordered log of
// everything that happens in a session, plus a content-addressed blob store.
//
// Every other structure (transcripts, layer versions, the agent tree,
// cost reports, training exports) is either written through this log or can be
// re-derived from it. That single decision buys crash recovery, resume,
// deterministic replay for offline cache-policy simulation, and training data
// by construction.
package events

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"
)

// SchemaVersion is bumped on breaking changes to the envelope.
const SchemaVersion = 1

// Event is one log record.
type Event struct {
	Seq     uint64          `json:"seq"`
	TS      time.Time       `json:"ts"`
	Session string          `json:"session"`
	Agent   string          `json:"agent,omitempty"` // empty: kernel-level
	Type    string          `json:"type"`
	Cause   uint64          `json:"cause,omitempty"` // seq of the triggering event
	Data    json.RawMessage `json:"data,omitempty"`
	V       int             `json:"v,omitempty"` // schema version, present on the first record only
}

// Emitter is what producers depend on. Keeping it an interface lets packages
// be tested against a MemLog without touching disk.
type Emitter interface {
	// Emit appends an event. data is marshalled to JSON. It returns the
	// assigned sequence number.
	Emit(agent, typ string, data any, opts ...Opt) (uint64, error)
}

// Opt tweaks one Emit call.
type Opt func(*Event)

// Cause links the event to the event that triggered it.
func Cause(seq uint64) Opt { return func(e *Event) { e.Cause = seq } }

// Log is the durable Emitter: JSONL on disk plus in-process subscribers.
type Log struct {
	dir     string
	session string
	now     func() time.Time

	mu  sync.Mutex
	seq uint64
	f   *os.File
	out io.Writer // f; a test swaps in a writer that fails
	// pend holds encoded events not yet written to f, and size is where they go:
	// the length of what is safely in the file. See flushBufferLocked.
	pend   []byte
	size   int64
	subs   map[int]*sub
	nextID int
	closed bool
	rec    Recovery

	// Group commit (see commitLocked). lastFl is when the buffer last went to
	// the OS, on the monotonic clock: event timestamps come from an injectable
	// clock (tests, simulation) and from the wall clock, which can step back.
	lastFl     time.Time
	timer      *time.Timer // flushes the tail of a burst; created on first use
	timerArmed bool
	failing    bool // the last write failed; the next successful one clears it
}

// groupCommitWindow bounds how long an event may wait in the write buffer.
// While events keep arriving the log flushes at most once per window, so a
// burst from a busy agent tree shares write syscalls; when they stop, a timer flushes
// what is left within the window, so a crash or SIGKILL in a quiet period (every
// agent waiting on a model call, a parent parked in wait) loses at most the
// last few milliseconds of events, not everything since the last flush.
const groupCommitWindow = 5 * time.Millisecond

// writeBufferBytes is how much a burst may buffer before it is written out
// without waiting for the group commit window.
const writeBufferBytes = 64 << 10

// maxPendingBytes bounds the events kept in memory while the file refuses
// writes (a full disk, a quota). Past it Emit fails instead of growing without
// limit; below it nothing is lost, and the events reach the file once a write
// succeeds again.
const maxPendingBytes = 64 << 20

// writeRetryDelay is how soon the timer tries again after a failed write.
var writeRetryDelay = time.Second

type sub struct {
	ch      chan Event
	dropped uint64
}

// MaxEventBytes bounds one encoded log line (an event and its newline). Emit
// refuses to write a longer one and the readers skip a longer one without
// buffering it, so a damaged or hostile log cannot make Open or Scan allocate
// without limit. It is far above any legitimate event: large payloads belong in
// Blobs.
const MaxEventBytes = 32 << 20

// maxLineBytes is MaxEventBytes; a variable so tests can shrink it.
var maxLineBytes = MaxEventBytes

// maxSeq is the largest sequence number a line may carry and still count as a
// valid event: JSON's exact-integer range, far beyond anything a log reaches, and
// well clear of the point where counting on would wrap around to 0.
const maxSeq = 1 << 53

// TypeLogCorrupt is emitted by Open, once per stretch of damage, when it found
// complete lines in an existing log that are not valid events. The payload is a
// Recovery.
const TypeLogCorrupt = "log.corrupt"

// Recovery says what Open found wrong in an existing log.
type Recovery struct {
	// CorruptLines counts complete lines that were not valid events (or were longer
	// than MaxEventBytes) and that no earlier Open had recorded. They stay in the
	// file, where readers skip them; nothing after them is lost.
	CorruptLines int `json:"corrupt_lines,omitempty"`
	// FirstCorruptLine is the 1-based number of the first of them.
	FirstCorruptLine int `json:"first_corrupt_line,omitempty"`
	// TornBytes is the size of a final line cut short by a crash (no newline, not a
	// whole event) that Open removed.
	TornBytes int64 `json:"torn_bytes,omitempty"`
}

// Open opens (or resumes) the log for a session under dir. Existing events
// are counted so sequence numbers continue. A torn final line from a crash is
// truncated; a complete line in the middle that is not a valid event is not: it
// is skipped and counted (see Recovery, and the log.corrupt event Open appends),
// and everything after it is kept and appended to. Directories are created 0700
// and the log 0600; an existing log with wider permissions (written by an older
// version) is tightened, an existing directory keeps its mode.
func Open(dir, session string) (*Log, error) {
	if err := makePrivateDir(dir); err != nil {
		return nil, err
	}
	path := filepath.Join(dir, "events.jsonl")
	f, err := os.OpenFile(path, openLogFlags, 0o600)
	if err != nil {
		if isSymlinkRefusal(err) {
			return nil, fmt.Errorf("events: %s is a symlink; refusing to write through it", path)
		}
		return nil, err
	}
	fi, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, err
	}
	if !fi.Mode().IsRegular() {
		f.Close()
		return nil, fmt.Errorf("events: %s is not a regular file", path)
	}
	// Where the open cannot refuse a link itself (Windows), the name must still be the file that was opened, not a link to it.
	if lfi, err := os.Lstat(path); err != nil || lfi.Mode()&os.ModeSymlink != 0 || !os.SameFile(lfi, fi) {
		f.Close()
		return nil, fmt.Errorf("events: %s is a symlink; refusing to write through it", path)
	}
	// The journal holds the session's private events: it must be the user's own file, and private, before anything is
	// written to it (a file another user planted in a shared directory would keep what it is told).
	if ownedByOther(fi) {
		f.Close()
		return nil, fmt.Errorf("events: %s belongs to another user; refusing to write the session there", path)
	}
	if fi.Mode().Perm()&0o077 != 0 {
		if err := f.Chmod(fi.Mode().Perm() &^ 0o077); err != nil {
			f.Close()
			return nil, fmt.Errorf("events: %s cannot be made private: %w", path, err)
		}
	}
	sc, err := scanLog(f)
	if err != nil {
		f.Close()
		return nil, err
	}
	if err := f.Truncate(sc.size); err != nil {
		f.Close()
		return nil, err
	}
	if _, err := f.Seek(sc.size, io.SeekStart); err != nil {
		f.Close()
		return nil, err
	}
	l := &Log{
		dir:     dir,
		session: session,
		now:     time.Now,
		seq:     sc.last,
		f:       f,
		out:     f,
		size:    sc.size,
		subs:    map[int]*sub{},
		rec:     sc.Recovery,
	}
	if sc.needNewline {
		l.pend = append(l.pend, '\n') // a whole event that only lost its newline in the crash
	}
	if sc.last == 0 {
		l.emitLocked("", "log.open", map[string]any{"schema": SchemaVersion}, nil)
	}
	if sc.CorruptLines > 0 {
		l.emitLocked("", TypeLogCorrupt, sc.Recovery, nil)
	}
	return l, nil
}

// Recovery reports what Open found wrong in the log it resumed; the zero value
// means nothing.
func (l *Log) Recovery() Recovery { return l.rec }

// logScan is what scanLog learned about an existing log.
type logScan struct {
	Recovery
	last uint64 // highest sequence number of a valid event
	size int64  // where appending resumes
	// needNewline: the final line is a valid event that lost its newline; add it.
	needNewline bool
}

// decodeEvent reads a line as an Event. It is the one test for "a valid event", used by
// Scan (which delivers events) and by Open (which resumes a log): a JSON object whose
// members have their types and whose "seq" is positive and within range. Two tests
// that differ disagree about lines (a timestamp that is not a time, a sequence number
// above 2^53), and a log that Scan reads as sound would then be damaged to Open.
func decodeEvent(line []byte) (Event, bool) {
	var e Event
	if json.Unmarshal(line, &e) != nil || e.Seq == 0 || e.Seq > maxSeq {
		return Event{}, false
	}
	return e, true
}

// parseLine reads the sequence number and type of a line that decodeEvent accepts.
func parseLine(line []byte) (seq uint64, typ string, ok bool) {
	e, ok := decodeEvent(line)
	if !ok {
		return 0, "", false
	}
	return e.Seq, e.Type, true
}

// scanLog reads a log from r (positioned at its start) and works out where to
// carry on. Only a torn final line, one without a newline that is not a whole
// event, is dropped; a corrupt complete line is counted and left where it is.
// Damage that an earlier Open already recorded (a log.corrupt event after it) is
// not counted again. A read error is returned, never mistaken for the end of the
// file: cutting the log at a transient failure would destroy everything after it.
func scanLog(r io.Reader) (logScan, error) {
	var sc logScan
	lr := newLineReader(r, maxLineBytes)
	var off int64
	unrecorded := 0
	for lineNo := 1; ; lineNo++ {
		line, n, complete, tooLong, err := lr.next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return sc, err
		}
		var seq uint64
		var typ string
		ok := false
		if !tooLong {
			seq, typ, ok = parseLine(line)
		}
		if !complete {
			if ok { // whole event, missing only its newline
				sc.last = max(sc.last, seq)
				sc.needNewline = true
				off += int64(n)
			} else {
				sc.TornBytes = int64(n)
			}
			break
		}
		if ok {
			sc.last = max(sc.last, seq)
			if typ == TypeLogCorrupt {
				unrecorded = 0 // the damage above it has been written down already
			}
		} else {
			unrecorded++
			if unrecorded == 1 {
				sc.FirstCorruptLine = lineNo
			}
		}
		off += int64(n)
	}
	sc.CorruptLines = unrecorded
	if unrecorded == 0 {
		sc.FirstCorruptLine = 0
	}
	sc.size = off
	return sc, nil
}

// lineReader reads newline-terminated lines without ever holding more than max
// bytes of one.
type lineReader struct {
	r   *bufio.Reader
	buf []byte
	max int
}

// newLineReader creates a 64 KiB buffered reader with the supplied line-size limit.
func newLineReader(r io.Reader, max int) *lineReader {
	return &lineReader{r: bufio.NewReaderSize(r, 64<<10), max: max}
}

// next returns the next line, including its newline when complete is true. The
// slice is valid until the following call. A line longer than max is consumed but
// not kept: tooLong is true and line is nil. n is the line's full length. At the
// end of the input, with nothing left, err is io.EOF; a last line without a
// newline comes back with complete false. Any other err is a read error.
func (lr *lineReader) next() (line []byte, n int, complete, tooLong bool, err error) {
	if cap(lr.buf) > 1<<20 {
		lr.buf = nil // do not sit on the memory one long line needed
	}
	lr.buf = lr.buf[:0]
	for {
		chunk, rerr := lr.r.ReadSlice('\n')
		n += len(chunk)
		if !tooLong {
			if len(lr.buf)+len(chunk) > lr.max {
				tooLong = true
				lr.buf = lr.buf[:0]
			} else {
				lr.buf = append(lr.buf, chunk...)
			}
		}
		switch {
		case rerr == nil:
			return lr.kept(tooLong), n, true, tooLong, nil
		case errors.Is(rerr, bufio.ErrBufferFull):
			continue
		case rerr == io.EOF:
			if n == 0 {
				return nil, 0, false, false, io.EOF
			}
			return lr.kept(tooLong), n, false, tooLong, nil
		default:
			return nil, n, false, tooLong, rerr
		}
	}
}

// kept returns the line reader's retained buffer unless the line exceeded the limit, in which case
// it returns nil.
func (lr *lineReader) kept(tooLong bool) []byte {
	if tooLong {
		return nil
	}
	return lr.buf
}

// Dir returns the directory holding the log.
func (l *Log) Dir() string { return l.dir }

// Session returns the session id stamped on every event.
func (l *Log) Session() string { return l.session }

// Seq returns the sequence number of the newest event (0 before the first): the next event emitted carries a larger one.
func (l *Log) Seq() uint64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.seq
}

// SetClock overrides the timestamp source (tests, simulation).
func (l *Log) SetClock(now func() time.Time) {
	l.mu.Lock()
	l.now = now
	l.mu.Unlock()
}

// Emit implements Emitter.
func (l *Log) Emit(agent, typ string, data any, opts ...Opt) (uint64, error) {
	var raw json.RawMessage
	switch d := data.(type) {
	case nil:
	case json.RawMessage:
		raw = d
	case []byte:
		raw = d
	default:
		b, err := json.Marshal(d)
		if err != nil {
			return 0, fmt.Errorf("events: marshal %s: %w", typ, err)
		}
		raw = b
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		return 0, fmt.Errorf("events: log closed")
	}
	return l.emitLocked(agent, typ, raw, opts)
}

func (l *Log) emitLocked(agent, typ string, data any, opts []Opt) (uint64, error) {
	var raw json.RawMessage
	switch d := data.(type) {
	case json.RawMessage:
		raw = d
	case nil:
	default:
		b, err := json.Marshal(d)
		if err != nil {
			return 0, err
		}
		raw = b
	}
	if l.seq >= maxSeq { // Open refuses a line above this: the writer must not produce one its reader rejects
		return 0, fmt.Errorf("events: the log has reached its last sequence number")
	}
	l.seq++
	e := Event{Seq: l.seq, TS: l.now().UTC(), Session: l.session, Agent: agent, Type: typ, Data: raw}
	if l.seq == 1 {
		e.V = SchemaVersion
	}
	for _, o := range opts {
		o(&e)
	}
	line, err := json.Marshal(e)
	if err != nil {
		l.seq--
		return 0, err
	}
	if len(line)+1 > maxLineBytes { // a line the readers would refuse: never write one
		l.seq--
		return 0, fmt.Errorf("events: %s event is %d bytes, over the %d byte limit; store large payloads as blobs", typ, len(line)+1, maxLineBytes)
	}
	if len(l.pend)+len(line)+1 > maxPendingBytes {
		if err := l.flushBufferLocked(); err != nil || len(l.pend)+len(line)+1 > maxPendingBytes {
			l.seq--
			if err == nil {
				err = errors.New("the log file has not accepted them yet")
			}
			return 0, fmt.Errorf("events: %d bytes of events are waiting for the log file to accept writes: %w", len(l.pend), err)
		}
	}
	l.pend = append(append(l.pend, line...), '\n')
	// A failed write keeps the event pending for the next flush (see
	// flushBufferLocked), so it is still emitted: subscribers get it now and the
	// file gets it once writes succeed again. Flush and Close report the error.
	_ = l.commitLocked()
	for _, s := range l.subs {
		select {
		case s.ch <- e:
		default:
			s.dropped++
		}
	}
	return e.Seq, nil
}

// commitLocked is the group commit, run after every buffered write. The first
// event after a quiet period is flushed at once; further events inside the
// window only mark the buffer dirty and make sure a timer will flush it when the
// window ends, so the last event of a burst is never left waiting for a next
// event that may not come. (A write that overflowed the 64 KiB buffer has already
// gone out on its own.)
func (l *Log) commitLocked() error {
	if len(l.pend) == 0 {
		return nil
	}
	since := time.Since(l.lastFl)
	if l.failing && since < writeRetryDelay {
		return nil // the retry timer is armed: do not rewrite the whole backlog on every Emit
	}
	if l.lastFl.IsZero() || since >= groupCommitWindow || len(l.pend) >= writeBufferBytes {
		return l.flushBufferLocked()
	}
	l.armLocked(groupCommitWindow - since)
	return nil
}

// flushBufferLocked writes pending events to the file and updates the last-flush
// time even on failure; the caller must hold the log lock. A failed write keeps
// every pending event and puts the file back to the end of the last complete
// write, so the file never holds a torn line and the next flush tries again. A
// disk that fills up and is freed later costs no event and does not stop the log
// for good (a bufio.Writer's error is sticky: one failed write would refuse every
// later one until a restart).
func (l *Log) flushBufferLocked() error {
	l.lastFl = time.Now()
	if len(l.pend) == 0 {
		return nil
	}
	n, err := l.out.Write(l.pend)
	if err == nil {
		l.failing = false
		l.size += int64(n)
		l.pend = l.pend[:0]
		return nil
	}
	l.failing = true
	if n > 0 {
		_ = l.f.Truncate(l.size) // best effort: the next write starts at size anyway
	}
	if _, serr := l.f.Seek(l.size, io.SeekStart); serr != nil {
		err = errors.Join(err, serr)
	}
	l.armLocked(writeRetryDelay) // a quiet log still gets its events out once writes succeed
	return err
}

// armLocked makes sure the flush timer will run within d.
func (l *Log) armLocked(d time.Duration) {
	if l.closed || l.timerArmed {
		return
	}
	l.timerArmed = true
	if l.timer == nil {
		l.timer = time.AfterFunc(d, l.flushTail)
	} else {
		l.timer.Reset(d)
	}
}

// flushTail is the timer's callback: it writes out whatever a burst left in the
// buffer. A write error is not lost: the events stay pending, and the next
// commit, Flush or Close writes them or returns the error.
func (l *Log) flushTail() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.timerArmed = false
	if l.closed || len(l.pend) == 0 {
		return
	}
	_ = l.flushBufferLocked()
}

// Subscribe returns a channel of future events. The channel is buffered;
// slow subscribers lose events (counted) instead of stalling the agents.
// Subscribing to a closed log returns a channel that is already closed (and a
// cancel that does nothing): nothing will ever be delivered, and a consumer
// ranging over the channel ends instead of waiting for ever.
func (l *Log) Subscribe(buffer int) (<-chan Event, func()) {
	if buffer < 1 {
		buffer = 256
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		ch := make(chan Event)
		close(ch)
		return ch, func() {}
	}
	id := l.nextID
	l.nextID++
	s := &sub{ch: make(chan Event, buffer)}
	l.subs[id] = s
	return s.ch, func() {
		l.mu.Lock()
		defer l.mu.Unlock()
		if _, ok := l.subs[id]; ok {
			delete(l.subs, id)
			close(s.ch)
		}
	}
}

// Flush forces buffered events to the OS and fsyncs: everything emitted before
// the call is durable when it returns.
func (l *Log) Flush() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		return nil
	}
	if err := l.flushBufferLocked(); err != nil {
		return err
	}
	return l.f.Sync()
}

// FlushedSize is Flush followed by the log file's size: every event emitted
// before the call is durable and lies within the returned number of bytes (a
// savepoint's truncation point, see TruncateTail).
func (l *Log) FlushedSize() (int64, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		return 0, errors.New("events: log is closed")
	}
	if err := l.flushBufferLocked(); err != nil {
		return 0, err
	}
	if err := l.f.Sync(); err != nil {
		return 0, err
	}
	fi, err := l.f.Stat()
	if err != nil {
		return 0, err
	}
	return fi.Size(), nil
}

// Close flushes and closes the log, and stops its background flush.
func (l *Log) Close() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		return nil
	}
	l.closed = true
	if l.timer != nil {
		l.timer.Stop() // a callback already waiting on mu sees closed and returns
	}
	l.timerArmed = false
	for id, s := range l.subs {
		close(s.ch)
		delete(l.subs, id)
	}
	if err := l.flushBufferLocked(); err != nil {
		l.f.Close()
		return err
	}
	if err := l.f.Sync(); err != nil {
		l.f.Close()
		return err
	}
	return l.f.Close()
}

// ErrCorruptLog is matched (errors.Is) by the error Scan returns after skipping
// damaged lines.
var ErrCorruptLog = errors.New("events: corrupt log lines")

// CorruptError is what Scan returns when it skipped complete lines that are not
// valid events. Every valid event was delivered first.
type CorruptError struct {
	Lines int // how many were skipped
	First int // 1-based line number of the first
}

// Error reports how many corrupt event lines were skipped and the first affected line number.
func (e *CorruptError) Error() string {
	return fmt.Sprintf("events: %d corrupt line(s) skipped (first: line %d)", e.Lines, e.First)
}

// Is reports that a CorruptError is an ErrCorruptLog.
func (e *CorruptError) Is(target error) bool { return target == ErrCorruptLog }

// Scan reads every event in path in order, stopping at the first error from fn.
// Damage does not stop it: a complete line that is not a valid event (or is longer
// than MaxEventBytes) is skipped, a torn final line, which is what a crash leaves,
// is ignored, and once every valid event has been delivered Scan returns a
// *CorruptError (matching ErrCorruptLog) if it skipped anything, so a caller that
// cares can tell and one that does not can carry on with what it got. Memory use
// is bounded by MaxEventBytes.
func Scan(path string, fn func(Event) error) error { return scan(path, nil, fn) }

// ScanFilter is Scan for a reader that wants only some events: keep is called with the envelope of each line (its type, agent and
// time, read before the rest of the line), and only a line it keeps is decoded and given to fn. A log is mostly turns and model
// requests; a reader that wants its permission states or its goal no longer decodes them. A line whose envelope cannot be read that
// way (its data first, an escape in a field), and a last line without its newline (a torn write), is decoded first and then given
// to keep. A damaged line that keep turns away by its envelope is not counted in the *CorruptError.
func ScanFilter(path string, keep func(Head) bool, fn func(Event) error) error {
	return scan(path, keep, fn)
}

// Head is the envelope of an event line as ScanFilter reads it: TS is the time as written (RFC 3339), parsed only by a reader
// that needs it. Line is the whole line as written, valid only during the call to keep and not checked to be a valid event: a
// reader that needs one number from a large event (TurnID) takes it from there and turns the line away, instead of decoding it.
type Head struct {
	Type, Agent, TS string
	Line            []byte
}

var dataTurnID = []byte(`"data":{"id":`)

// TurnID reads the id of a turn.append from its line (a core.Turn, whose id is its first member), without decoding the turn. ok is
// false when the line does not have that shape or is not valid JSON: a damaged line gives no id, as it gives no event to Scan.
func (h Head) TurnID() (id uint64, ok bool) {
	i := bytes.Index(h.Line, headData)
	if i < 0 || !bytes.HasPrefix(h.Line[i:], dataTurnID) {
		return 0, false
	}
	rest := h.Line[i+len(dataTurnID):]
	n := 0
	for n < len(rest) && n < 19 && rest[n] >= '0' && rest[n] <= '9' {
		id = id*10 + uint64(rest[n]-'0')
		n++
	}
	if n == 0 || n >= len(rest) || (rest[n] != ',' && rest[n] != '}') || !json.Valid(h.Line) {
		return 0, false
	}
	return id, true
}

// Types is a keep for ScanFilter: the events of the given types.
func Types(types ...string) func(Head) bool {
	return func(h Head) bool { return slices.Contains(types, h.Type) }
}

// AgentTypes is a keep for ScanFilter: the events of one agent of the given types.
func AgentTypes(agent string, types ...string) func(Head) bool {
	return func(h Head) bool { return h.Agent == agent && slices.Contains(types, h.Type) }
}

var (
	headData  = []byte(`"data":`)
	headType  = []byte(`"type":"`)
	headAgent = []byte(`"agent":"`)
	headTS    = []byte(`"ts":"`)
)

// peekHead reads the envelope of an event line from the part before its data (Event's field order puts seq, ts, session, agent
// and type there). A JSON string cannot hold an unescaped quote, so a key found there is the envelope's own. ok is false when the
// line does not have that shape (no type there, an escape in a field); the line is then decoded in full.
func peekHead(line []byte) (h Head, ok bool) {
	head := line
	if i := bytes.Index(line, headData); i >= 0 {
		head = line[:i]
	}
	str := func(key []byte) (string, bool, bool) {
		i := bytes.Index(head, key)
		if i < 0 {
			return "", false, true
		}
		rest := head[i+len(key):]
		j := bytes.IndexByte(rest, '"')
		if j < 0 || bytes.IndexByte(rest[:j], '\\') >= 0 {
			return "", true, false
		}
		return string(rest[:j]), true, true
	}
	typ, found, ok1 := str(headType)
	agent, _, ok2 := str(headAgent)
	ts, _, ok3 := str(headTS)
	if !found || !ok1 || !ok2 || !ok3 {
		return Head{}, false
	}
	return Head{Type: typ, Agent: agent, TS: ts, Line: line}, true
}

// scan is Scan with an optional keep (ScanFilter).
func scan(path string, keep func(Head) bool, fn func(Event) error) error {
	f, err := os.OpenFile(path, openScanFlags, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	// Only a regular file has an end: a device or a pipe in a log's place (or a link to one) would be read for ever.
	if fi, err := f.Stat(); err != nil {
		return err
	} else if !fi.Mode().IsRegular() {
		return fmt.Errorf("events: %s is not a regular file", path)
	}
	lr := newLineReader(f, maxLineBytes)
	var bad, first int
	for lineNo := 1; ; lineNo++ {
		line, _, complete, tooLong, err := lr.next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		peeked := false
		// a last line without its newline may be torn: it is decoded before keep sees it, so nothing is read from half a line
		if keep != nil && !tooLong && complete {
			if h, ok := peekHead(line); ok {
				if !keep(h) {
					continue
				}
				peeked = true
			}
		}
		var e Event
		ok := false
		if !tooLong {
			e, ok = decodeEvent(line)
		}
		if !ok {
			if complete { // an unterminated last line is a torn write, not damage
				bad++
				if first == 0 {
					first = lineNo
				}
			}
			continue
		}
		if keep != nil && !peeked && !keep(Head{Type: e.Type, Agent: e.Agent, TS: e.TS.Format(time.RFC3339Nano), Line: line}) {
			continue
		}
		if err := fn(e); err != nil {
			return err
		}
	}
	if bad > 0 {
		return &CorruptError{Lines: bad, First: first}
	}
	return nil
}

// MemLog is an in-memory Emitter for tests.
type MemLog struct {
	mu     sync.Mutex
	events []Event
	now    func() time.Time
}

// NewMemLog returns an empty MemLog.
func NewMemLog() *MemLog { return &MemLog{now: time.Now} }

// Emit implements Emitter.
func (m *MemLog) Emit(agent, typ string, data any, opts ...Opt) (uint64, error) {
	var raw json.RawMessage
	switch d := data.(type) {
	case nil:
	case json.RawMessage:
		raw = d
	default:
		b, err := json.Marshal(d)
		if err != nil {
			return 0, err
		}
		raw = b
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	e := Event{Seq: uint64(len(m.events)) + 1, TS: m.now().UTC(), Session: "mem", Agent: agent, Type: typ, Data: raw}
	for _, o := range opts {
		o(&e)
	}
	m.events = append(m.events, e)
	return e.Seq, nil
}

// All returns a copy of the recorded events.
func (m *MemLog) All() []Event {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]Event(nil), m.events...)
}

// OfType returns recorded events with the given type.
func (m *MemLog) OfType(typ string) []Event {
	var out []Event
	for _, e := range m.All() {
		if e.Type == typ {
			out = append(out, e)
		}
	}
	return out
}

// Discard is an Emitter that drops everything.
type Discard struct{}

// Emit implements Emitter.
func (Discard) Emit(string, string, any, ...Opt) (uint64, error) { return 0, nil }
