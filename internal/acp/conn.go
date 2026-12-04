// Package acp speaks the Agent Client Protocol (ACP v1): newline-delimited JSON-RPC 2.0 between a client that hands out
// work and an agent that does it. Sleipnir uses it between a parent agent and each agent it delegates to: the parent is the
// client, the child the agent. A Sleipnir child is served in-process over a pipe (Pipe); an external ACP agent (any program
// that speaks ACP on its standard input and output) is started as a subprocess (StartProcess). Both sides use one Conn.
//
// Everything that arrives over a connection is data from another program. A Conn never interprets model text; it only routes
// requests, responses and notifications.
package acp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"sync"
)

// ProtocolVersion is the ACP version this package speaks.
const ProtocolVersion = 1

// MaxLine bounds one JSON-RPC message. A longer line ends the connection: a peer that sends one is broken or hostile.
const MaxLine = 32 << 20

// JSON-RPC error codes used here.
const (
	CodeParse          = -32700
	CodeInvalidRequest = -32600
	CodeMethodNotFound = -32601
	CodeInvalidParams  = -32602
	CodeInternal       = -32603
)

// Error is a JSON-RPC error, returned by Call when the peer answered with one and by a Handler to answer with one.
type Error struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// Error implements error.
func (e *Error) Error() string { return fmt.Sprintf("acp: %s (code %d)", e.Message, e.Code) }

// Errorf builds an Error with a code.
func Errorf(code int, format string, args ...any) *Error {
	return &Error{Code: code, Message: fmt.Sprintf(format, args...)}
}

// ErrClosed is returned by Call and Notify once the connection has ended.
var ErrClosed = errors.New("acp: connection closed")

// Handler answers the peer's requests and receives its notifications. For a notification (no id) the result is ignored.
// Each request runs on its own goroutine, so a slow request does not hold up the connection; notifications run in order
// on the reading goroutine and must return quickly. A Handler must be safe for concurrent use. A returned *Error is sent as is; any other error becomes an internal error.
type Handler func(ctx context.Context, method string, params json.RawMessage, notification bool) (any, error)

// message is one JSON-RPC frame in either direction.
type message struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *Error          `json:"error,omitempty"`
}

// Conn is one side of an ACP connection. Both sides may send requests; Serve reads the peer's frames until the reader
// ends or the context is cancelled.
type Conn struct {
	r      io.Reader
	w      io.Writer
	handle Handler

	wmu sync.Mutex // one frame at a time on w

	mu      sync.Mutex
	next    int64
	pending map[string]chan *message
	closed  bool
	err     error
	done    chan struct{}
	wg      sync.WaitGroup
}

// NewConn makes a connection that reads frames from r and writes them to w. handle answers the peer's requests; nil
// answers every request with "method not found" and drops notifications.
func NewConn(r io.Reader, w io.Writer, handle Handler) *Conn {
	return &Conn{r: r, w: w, handle: handle, pending: map[string]chan *message{}, done: make(chan struct{})}
}

// Done is closed when Serve has returned.
func (c *Conn) Done() <-chan struct{} { return c.done }

// Err is why the connection ended (nil while it runs, io.EOF for an orderly end).
func (c *Conn) Err() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.err
}

// Serve reads and dispatches frames until the reader ends, a frame is too long, or ctx ends. Pending calls fail with
// ErrClosed. Handlers still running when the reader ends are waited for.
func (c *Conn) Serve(ctx context.Context) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	lines := make(chan []byte)
	readErr := make(chan error, 1)
	go func() {
		sc := bufio.NewScanner(c.r)
		sc.Buffer(make([]byte, 64<<10), MaxLine)
		for sc.Scan() {
			line := append([]byte(nil), sc.Bytes()...)
			select {
			case lines <- line:
			case <-ctx.Done():
				readErr <- ctx.Err()
				return
			}
		}
		err := sc.Err()
		if err == nil {
			err = io.EOF
		}
		readErr <- err
	}()
	var err error
loop:
	for {
		select {
		case line := <-lines:
			c.dispatch(ctx, line)
		case err = <-readErr:
			break loop
		case <-ctx.Done():
			err = ctx.Err()
			break loop
		}
	}
	c.shutdown(err)
	cancel()
	c.wg.Wait()
	close(c.done)
	if errors.Is(err, io.EOF) {
		return nil
	}
	return err
}

// shutdown fails every pending call and refuses new ones.
func (c *Conn) shutdown(err error) {
	c.mu.Lock()
	c.closed = true
	if c.err == nil {
		c.err = err
	}
	pending := c.pending
	c.pending = map[string]chan *message{}
	c.mu.Unlock()
	for _, ch := range pending {
		close(ch)
	}
}

// dispatch routes one frame: a response to its waiting call, a request or notification to the handler.
func (c *Conn) dispatch(ctx context.Context, line []byte) {
	if len(line) == 0 {
		return
	}
	var m message
	if err := json.Unmarshal(line, &m); err != nil {
		return // not ours to answer: a frame without a readable id has nobody to reply to
	}
	if m.Method == "" {
		if len(m.ID) == 0 {
			return
		}
		c.mu.Lock()
		ch := c.pending[string(m.ID)]
		delete(c.pending, string(m.ID))
		c.mu.Unlock()
		if ch != nil {
			ch <- &m
			close(ch)
		}
		return
	}
	notification := len(m.ID) == 0
	if notification {
		// In order, on the read loop: streamed chunks must arrive as they were sent. A notification handler must be quick.
		if c.handle != nil {
			_, _ = c.handle(ctx, m.Method, m.Params, true)
		}
		return
	}
	c.wg.Add(1)
	go func() {
		defer c.wg.Done()
		var res any
		var err error
		if c.handle == nil {
			err = Errorf(CodeMethodNotFound, "method %s not supported", m.Method)
		} else {
			res, err = c.handle(ctx, m.Method, m.Params, false)
		}
		c.respond(m.ID, res, err)
	}()
}

// respond writes the answer to a request.
func (c *Conn) respond(id json.RawMessage, res any, err error) {
	out := message{JSONRPC: "2.0", ID: id}
	if err != nil {
		var e *Error
		if !errors.As(err, &e) {
			e = &Error{Code: CodeInternal, Message: err.Error()}
		}
		out.Error = e
	} else {
		raw, merr := json.Marshal(res)
		if merr != nil {
			out.Error = &Error{Code: CodeInternal, Message: merr.Error()}
		} else {
			out.Result = raw
		}
	}
	_ = c.write(out)
}

// write sends one frame.
func (c *Conn) write(m message) error {
	raw, err := json.Marshal(m)
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	c.wmu.Lock()
	defer c.wmu.Unlock()
	_, err = c.w.Write(raw)
	return err
}

// Call sends a request and waits for its answer, decoding the result into out (which may be nil). A cancelled ctx stops
// waiting; the request may still run on the peer.
func (c *Conn) Call(ctx context.Context, method string, params, out any) error {
	raw, err := json.Marshal(params)
	if err != nil {
		return err
	}
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return ErrClosed
	}
	c.next++
	id := json.RawMessage(strconv.FormatInt(c.next, 10))
	ch := make(chan *message, 1)
	c.pending[string(id)] = ch
	c.mu.Unlock()
	if err := c.write(message{JSONRPC: "2.0", ID: id, Method: method, Params: raw}); err != nil {
		c.mu.Lock()
		delete(c.pending, string(id))
		c.mu.Unlock()
		return fmt.Errorf("acp: send %s: %w", method, err)
	}
	select {
	case m, ok := <-ch:
		if !ok || m == nil {
			return ErrClosed
		}
		if m.Error != nil {
			return m.Error
		}
		if out != nil && len(m.Result) > 0 && string(m.Result) != "null" {
			if err := json.Unmarshal(m.Result, out); err != nil {
				return fmt.Errorf("acp: %s result: %w", method, err)
			}
		}
		return nil
	case <-ctx.Done():
		c.mu.Lock()
		delete(c.pending, string(id))
		c.mu.Unlock()
		return ctx.Err()
	}
}

// Notify sends a notification (no answer expected).
func (c *Conn) Notify(method string, params any) error {
	c.mu.Lock()
	closed := c.closed
	c.mu.Unlock()
	if closed {
		return ErrClosed
	}
	raw, err := json.Marshal(params)
	if err != nil {
		return err
	}
	return c.write(message{JSONRPC: "2.0", Method: method, Params: raw})
}

// Pipe connects two in-process sides: what one writes the other reads. The returned closer ends both directions.
func Pipe() (clientR io.Reader, clientW io.Writer, agentR io.Reader, agentW io.Writer, closeAll func()) {
	cr, aw := io.Pipe() // agent writes, client reads
	ar, cw := io.Pipe() // client writes, agent reads
	return cr, cw, ar, aw, func() {
		_ = aw.Close()
		_ = cw.Close()
		_ = cr.Close()
		_ = ar.Close()
	}
}
