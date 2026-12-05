package acp

import (
	"context"
	"encoding/json"
	"io"
)

// AgentHandler is what an agent does for its client's requests.
type AgentHandler interface {
	// NewSession starts a session and returns its id.
	NewSession(ctx context.Context, req NewSessionRequest) (string, error)
	// Prompt runs one turn of a session; out streams its updates. It returns when the turn ends, with StopCancelled after
	// Cancel.
	Prompt(ctx context.Context, sessionID, text string, out *AgentConn) (PromptResponse, error)
	// Cancel stops a session's running turn.
	Cancel(sessionID string)
	// SetConfigOption changes a session option; an unknown option is an error.
	SetConfigOption(ctx context.Context, sessionID, id, value string) error
}

// AgentConn is the agent end of an ACP connection.
type AgentConn struct {
	conn *Conn
	info Implementation
	h    AgentHandler
	// Client is what initialize said about the client.
	Client InitializeRequest
}

// NewAgentConn serves h to the client on r and w. Call Serve to run it.
func NewAgentConn(r io.Reader, w io.Writer, info Implementation, h AgentHandler) *AgentConn {
	a := &AgentConn{info: info, h: h}
	a.conn = NewConn(r, w, a.handle)
	return a
}

// Serve answers the client until the connection ends.
func (a *AgentConn) Serve(ctx context.Context) error { return a.conn.Serve(ctx) }

// Update streams one update of a session to the client.
func (a *AgentConn) Update(sessionID string, u SessionUpdate) error {
	return a.conn.Notify(MethodSessionUpdate, SessionNotification{SessionID: sessionID, Update: u})
}

// RequestPermission asks the client to decide a tool call and returns the option it chose ("" when it cancelled or the
// connection ended).
func (a *AgentConn) RequestPermission(ctx context.Context, r RequestPermissionRequest) (string, error) {
	var res RequestPermissionResponse
	if err := a.conn.Call(ctx, MethodRequestPermission, r, &res); err != nil {
		return "", err
	}
	if res.Outcome.Outcome != "selected" {
		return "", nil
	}
	return res.Outcome.OptionID, nil
}

// handle dispatches the client's requests.
func (a *AgentConn) handle(ctx context.Context, method string, params json.RawMessage, _ bool) (any, error) {
	switch method {
	case MethodInitialize:
		if err := json.Unmarshal(params, &a.Client); err != nil {
			return nil, Errorf(CodeInvalidParams, "initialize: %v", err)
		}
		info := a.info
		return InitializeResponse{ProtocolVersion: ProtocolVersion, AgentInfo: &info, AuthMethods: []json.RawMessage{},
			AgentCapabilities: AgentCapabilities{PromptCapabilities: PromptCapabilities{EmbeddedContext: true}}}, nil
	case MethodSessionNew:
		var r NewSessionRequest
		if err := json.Unmarshal(params, &r); err != nil {
			return nil, Errorf(CodeInvalidParams, "session/new: %v", err)
		}
		id, err := a.h.NewSession(ctx, r)
		if err != nil {
			return nil, err
		}
		return NewSessionResponse{SessionID: id}, nil
	case MethodSessionPrompt:
		var r PromptRequest
		if err := json.Unmarshal(params, &r); err != nil {
			return nil, Errorf(CodeInvalidParams, "session/prompt: %v", err)
		}
		return a.h.Prompt(ctx, r.SessionID, PlainText(r.Prompt), a)
	case MethodSessionCancel:
		var r CancelNotification
		if json.Unmarshal(params, &r) == nil {
			a.h.Cancel(r.SessionID)
		}
		return nil, nil
	case MethodSetConfigOption:
		var r SetConfigOptionRequest
		if err := json.Unmarshal(params, &r); err != nil {
			return nil, Errorf(CodeInvalidParams, "session/set_config_option: %v", err)
		}
		return nil, a.h.SetConfigOption(ctx, r.SessionID, r.ConfigID, r.Value)
	}
	return nil, Errorf(CodeMethodNotFound, "method %s not supported", method)
}

// Conn is the underlying connection, for methods this type has no helper for (fs/*, terminal/*).
func (a *AgentConn) Conn() *Conn { return a.conn }
