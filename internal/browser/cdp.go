package browser

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/net/websocket"
)

// callTimeout bounds one protocol call that carries no deadline of its own, and every call to a tab's page: a page that hangs
// its renderer leaves the call unanswered, and the caller must get its turn back. A variable for the tests.
var callTimeout = 20 * time.Second

// maxMessage is the largest protocol message read: a full-page screenshot or the accessibility tree of a large page.
const maxMessage = 64 << 20

// Event is one protocol event: its method, its parameters and the target session it came from ("" for the browser).
type Event struct {
	Method  string
	Params  json.RawMessage
	Session string
}

// Conn is a client of the Chrome DevTools protocol over one websocket: calls are matched to their replies by id, and events
// are handed, in the order they arrive, to the function given to Dial. It is safe for concurrent use.
type Conn struct {
	ws      *websocket.Conn
	next    atomic.Int64
	wmu     sync.Mutex
	mu      sync.Mutex
	pending map[int64]chan reply
	events  chan Event
	done    chan struct{}
	err     error
	once    sync.Once
}

// reply is a call's answer: its result, or the protocol error.
type reply struct {
	result json.RawMessage
	err    error
}

// wireMsg is a protocol message in either direction.
type wireMsg struct {
	ID        int64           `json:"id,omitempty"`
	Method    string          `json:"method,omitempty"`
	Params    any             `json:"params,omitempty"`
	SessionID string          `json:"sessionId,omitempty"`
	Result    json.RawMessage `json:"result,omitempty"`
	Error     *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
		Data    string `json:"data"`
	} `json:"error,omitempty"`
}

// inMsg is a message read from the browser; Params stays raw.
type inMsg struct {
	wireMsg
	Params json.RawMessage `json:"params,omitempty"`
}

// Dial connects to the browser's websocket at wsURL, sending origin as the Origin header (the browser must allow it with
// --remote-allow-origins). onEvent runs on one goroutine for every event, in order; it must not wait for a call's reply.
func Dial(ctx context.Context, wsURL, origin string, onEvent func(Event)) (*Conn, error) {
	cfg, err := websocket.NewConfig(wsURL, origin)
	if err != nil {
		return nil, err
	}
	ws, err := cfg.DialContext(ctx)
	if err != nil {
		return nil, err
	}
	ws.MaxPayloadBytes = maxMessage
	c := &Conn{ws: ws, pending: map[int64]chan reply{}, events: make(chan Event, 1024), done: make(chan struct{})}
	go c.read()
	go func() {
		for {
			select {
			case ev := <-c.events:
				if onEvent != nil {
					onEvent(ev)
				}
			case <-c.done:
				return
			}
		}
	}()
	return c, nil
}

// read receives messages until the connection fails, delivering replies and queueing events. An event that finds the queue
// full is dropped rather than stall the replies behind it.
func (c *Conn) read() {
	for {
		var data []byte
		if err := websocket.Message.Receive(c.ws, &data); err != nil {
			c.fail(fmt.Errorf("the browser's connection closed: %w", err))
			return
		}
		var m inMsg
		if json.Unmarshal(data, &m) != nil {
			continue
		}
		if m.ID != 0 {
			c.mu.Lock()
			ch := c.pending[m.ID]
			delete(c.pending, m.ID)
			c.mu.Unlock()
			if ch == nil {
				continue
			}
			r := reply{result: m.Result}
			if m.Error != nil {
				r.err = &ProtocolError{Code: m.Error.Code, Message: m.Error.Message, Data: m.Error.Data}
			}
			ch <- r
			continue
		}
		select {
		case c.events <- Event{Method: m.Method, Params: m.Params, Session: m.SessionID}:
		default:
		}
	}
}

// ProtocolError is an error the browser answered a call with.
type ProtocolError struct {
	Code    int
	Message string
	Data    string
}

// Error is the browser's message, with its detail when it gave one.
func (e *ProtocolError) Error() string {
	if e.Data != "" {
		return e.Message + ": " + e.Data
	}
	return e.Message
}

// fail closes the connection once with err; every waiting call returns it.
func (c *Conn) fail(err error) {
	c.once.Do(func() {
		c.mu.Lock()
		c.err = err
		c.mu.Unlock()
		close(c.done)
		_ = c.ws.Close()
	})
}

// Close closes the connection.
func (c *Conn) Close() { c.fail(errors.New("the browser's connection is closed")) }

// Done is closed when the connection has ended.
func (c *Conn) Done() <-chan struct{} { return c.done }

// Call sends method with params to the target session (or to the browser when session is "") and decodes the result into
// out (which may be nil). It returns when the reply arrives, the context ends, callTimeout passes without a deadline in ctx,
// or the connection fails.
func (c *Conn) Call(ctx context.Context, session, method string, params, out any) error {
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, callTimeout)
		defer cancel()
	}
	id := c.next.Add(1)
	ch := make(chan reply, 1)
	c.mu.Lock()
	if c.err != nil {
		err := c.err
		c.mu.Unlock()
		return err
	}
	c.pending[id] = ch
	c.mu.Unlock()
	data, err := json.Marshal(wireMsg{ID: id, Method: method, Params: params, SessionID: session})
	if err != nil {
		c.forget(id)
		return err
	}
	c.wmu.Lock()
	_ = c.ws.SetWriteDeadline(time.Now().Add(10 * time.Second))
	err = websocket.Message.Send(c.ws, string(data))
	c.wmu.Unlock()
	if err != nil {
		c.forget(id)
		c.fail(fmt.Errorf("the browser's connection failed: %w", err))
		return err
	}
	select {
	case r := <-ch:
		if r.err != nil {
			return fmt.Errorf("%s: %w", method, r.err)
		}
		if out != nil && len(r.result) > 0 {
			return json.Unmarshal(r.result, out)
		}
		return nil
	case <-ctx.Done():
		c.forget(id)
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return fmt.Errorf("%s: the browser did not answer in time", method)
		}
		return ctx.Err()
	case <-c.done:
		c.mu.Lock()
		err := c.err
		c.mu.Unlock()
		return err
	}
}

// forget drops a call whose reply is no longer awaited.
func (c *Conn) forget(id int64) {
	c.mu.Lock()
	delete(c.pending, id)
	c.mu.Unlock()
}
