package acp

import (
	"encoding/json"
	"strings"
)

// Method names of ACP v1 used here.
const (
	MethodInitialize        = "initialize"
	MethodSessionNew        = "session/new"
	MethodSessionPrompt     = "session/prompt"
	MethodSessionCancel     = "session/cancel"
	MethodSessionUpdate     = "session/update"
	MethodSetConfigOption   = "session/set_config_option"
	MethodRequestPermission = "session/request_permission"
	MethodReadTextFile      = "fs/read_text_file"
	MethodWriteTextFile     = "fs/write_text_file"
)

// Stop reasons a prompt ends with.
const (
	StopEndTurn   = "end_turn"
	StopMaxTokens = "max_tokens"
	StopRefusal   = "refusal"
	StopCancelled = "cancelled"
	// StopMaxTurnRequests is a turn that ended at its step limit.
	StopMaxTurnRequests = "max_turn_requests"
)

// Session update kinds.
const (
	UpdateMessageChunk   = "agent_message_chunk"
	UpdateThoughtChunk   = "agent_thought_chunk"
	UpdateToolCall       = "tool_call"
	UpdateToolCallUpdate = "tool_call_update"
	UpdatePlan           = "plan"
	UpdateUsage          = "usage_update"
)

// Tool call statuses.
const (
	ToolPending    = "pending"
	ToolInProgress = "in_progress"
	ToolCompleted  = "completed"
	ToolFailed     = "failed"
)

// Permission option kinds.
const (
	AllowOnce    = "allow_once"
	AllowAlways  = "allow_always"
	RejectOnce   = "reject_once"
	RejectAlways = "reject_always"
)

// MetaAgent is the _meta key that names the Sleipnir agent an update or request comes from.
const MetaAgent = "sleipnir/agent"

// Implementation names a client or agent program.
type Implementation struct {
	Name    string `json:"name"`
	Version string `json:"version,omitempty"`
}

// FsCapabilities says which file methods a client serves.
type FsCapabilities struct {
	ReadTextFile  bool `json:"readTextFile"`
	WriteTextFile bool `json:"writeTextFile"`
}

// ClientCapabilities is what a client offers an agent.
type ClientCapabilities struct {
	Fs       FsCapabilities `json:"fs"`
	Terminal bool           `json:"terminal"`
}

// InitializeRequest opens a connection.
type InitializeRequest struct {
	ProtocolVersion    int                `json:"protocolVersion"`
	ClientCapabilities ClientCapabilities `json:"clientCapabilities"`
	ClientInfo         *Implementation    `json:"clientInfo,omitempty"`
}

// PromptCapabilities says which prompt blocks an agent takes besides text.
type PromptCapabilities struct {
	Image           bool `json:"image"`
	Audio           bool `json:"audio"`
	EmbeddedContext bool `json:"embeddedContext"`
}

// AgentCapabilities is what an agent offers a client.
type AgentCapabilities struct {
	LoadSession        bool               `json:"loadSession"`
	PromptCapabilities PromptCapabilities `json:"promptCapabilities"`
}

// InitializeResponse answers InitializeRequest.
type InitializeResponse struct {
	ProtocolVersion   int               `json:"protocolVersion"`
	AgentCapabilities AgentCapabilities `json:"agentCapabilities"`
	AgentInfo         *Implementation   `json:"agentInfo,omitempty"`
	AuthMethods       []json.RawMessage `json:"authMethods"`
}

// NewSessionRequest starts a session in a directory.
type NewSessionRequest struct {
	Cwd        string            `json:"cwd"`
	McpServers []json.RawMessage `json:"mcpServers"`
	Meta       map[string]any    `json:"_meta,omitempty"`
}

// NewSessionResponse names the new session.
type NewSessionResponse struct {
	SessionID string `json:"sessionId"`
}

// ContentBlock is one block of a prompt or of streamed content. Only text is produced here; other kinds are carried as
// text when they have some.
type ContentBlock struct {
	Type string `json:"type"`
	Text string `json:"text,omitempty"`
	// Resource carries an embedded resource ({uri, text}) for type "resource".
	Resource *EmbeddedResource `json:"resource,omitempty"`
	// URI is a resource link's address for type "resource_link".
	URI string `json:"uri,omitempty"`
}

// EmbeddedResource is a resource's text inside a content block.
type EmbeddedResource struct {
	URI  string `json:"uri"`
	Text string `json:"text,omitempty"`
}

// TextBlock is a text content block.
func TextBlock(s string) ContentBlock { return ContentBlock{Type: "text", Text: s} }

// PlainText joins the text a prompt's blocks carry: text blocks, embedded resources' text, and links' addresses.
func PlainText(blocks []ContentBlock) string {
	var b strings.Builder
	for _, c := range blocks {
		s := c.Text
		switch c.Type {
		case "resource":
			if c.Resource != nil {
				s = c.Resource.Text
				if c.Resource.URI != "" {
					s = c.Resource.URI + ":\n" + s
				}
			}
		case "resource_link":
			s = c.URI
		}
		if s == "" {
			continue
		}
		if b.Len() > 0 {
			b.WriteString("\n\n")
		}
		b.WriteString(s)
	}
	return b.String()
}

// PromptRequest runs one turn.
type PromptRequest struct {
	SessionID string         `json:"sessionId"`
	Prompt    []ContentBlock `json:"prompt"`
}

// PromptResponse ends a turn.
type PromptResponse struct {
	StopReason string `json:"stopReason"`
	// Meta carries Sleipnir's extras: "sleipnir/cost" (USD), "sleipnir/error".
	Meta map[string]any `json:"_meta,omitempty"`
}

// CancelNotification stops a session's running turn.
type CancelNotification struct {
	SessionID string `json:"sessionId"`
}

// SetConfigOptionRequest changes a session option (the model, the effort).
type SetConfigOptionRequest struct {
	SessionID string `json:"sessionId"`
	ConfigID  string `json:"configId"`
	Value     string `json:"value"`
}

// ToolCallContent is one item of a tool call's content.
type ToolCallContent struct {
	Type    string        `json:"type"` // "content"
	Content *ContentBlock `json:"content,omitempty"`
}

// PlanEntry is one step of an agent's plan.
type PlanEntry struct {
	Content  string `json:"content"`
	Priority string `json:"priority,omitempty"`
	Status   string `json:"status"`
}

// SessionUpdate is one streamed update. Which fields are set depends on Kind.
type SessionUpdate struct {
	Kind string `json:"sessionUpdate"`
	// Message and thought chunks.
	Content *ContentBlock `json:"content,omitempty"`
	// Tool calls.
	ToolCallID  string            `json:"toolCallId,omitempty"`
	Title       string            `json:"title,omitempty"`
	ToolKind    string            `json:"kind,omitempty"`
	Status      string            `json:"status,omitempty"`
	RawInput    json.RawMessage   `json:"rawInput,omitempty"`
	RawOutput   json.RawMessage   `json:"rawOutput,omitempty"`
	ToolContent []ToolCallContent `json:"-"`
	// Plan.
	Entries []PlanEntry `json:"entries,omitempty"`
	// Usage: tokens in the context and the cumulative cost.
	Used int     `json:"used,omitempty"`
	Size int     `json:"size,omitempty"`
	Cost float64 `json:"-"`

	Meta map[string]any `json:"_meta,omitempty"`
}

// MarshalJSON writes the update, putting tool content under "content" for tool call updates (where ACP gives "content" a
// list) and the cost under its ACP shape.
func (u SessionUpdate) MarshalJSON() ([]byte, error) {
	type plain SessionUpdate
	m := map[string]any{}
	raw, err := json.Marshal(plain(u))
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, err
	}
	if len(u.ToolContent) > 0 {
		m["content"] = u.ToolContent
	}
	if u.Cost > 0 {
		m["cost"] = map[string]any{"amount": u.Cost, "currency": "USD"}
	}
	return json.Marshal(m)
}

// UnmarshalJSON reads an update, accepting "content" as a block (chunks) or a list (tool calls).
func (u *SessionUpdate) UnmarshalJSON(raw []byte) error {
	type plain struct {
		Kind       string                    `json:"sessionUpdate"`
		Content    json.RawMessage           `json:"content,omitempty"`
		ToolCallID string                    `json:"toolCallId,omitempty"`
		Title      string                    `json:"title,omitempty"`
		ToolKind   string                    `json:"kind,omitempty"`
		Status     string                    `json:"status,omitempty"`
		RawInput   json.RawMessage           `json:"rawInput,omitempty"`
		RawOutput  json.RawMessage           `json:"rawOutput,omitempty"`
		Entries    []PlanEntry               `json:"entries,omitempty"`
		Used       int                       `json:"used,omitempty"`
		Size       int                       `json:"size,omitempty"`
		Cost       *struct{ Amount float64 } `json:"cost,omitempty"`
		Meta       map[string]any            `json:"_meta,omitempty"`
	}
	var p plain
	if err := json.Unmarshal(raw, &p); err != nil {
		return err
	}
	*u = SessionUpdate{Kind: p.Kind, ToolCallID: p.ToolCallID, Title: p.Title, ToolKind: p.ToolKind, Status: p.Status,
		RawInput: p.RawInput, RawOutput: p.RawOutput, Entries: p.Entries, Used: p.Used, Size: p.Size, Meta: p.Meta}
	if p.Cost != nil {
		u.Cost = p.Cost.Amount
	}
	if len(p.Content) > 0 && string(p.Content) != "null" {
		if p.Content[0] == '[' {
			_ = json.Unmarshal(p.Content, &u.ToolContent)
		} else {
			var c ContentBlock
			if json.Unmarshal(p.Content, &c) == nil {
				u.Content = &c
			}
		}
	}
	return nil
}

// ToolText joins the text of a tool call update's content.
func (u SessionUpdate) ToolText() string {
	var parts []string
	for _, c := range u.ToolContent {
		if c.Content != nil && c.Content.Text != "" {
			parts = append(parts, c.Content.Text)
		}
	}
	return strings.Join(parts, "\n")
}

// SessionNotification carries an update.
type SessionNotification struct {
	SessionID string        `json:"sessionId"`
	Update    SessionUpdate `json:"update"`
}

// ToolCallRef names the tool call a permission request is about.
type ToolCallRef struct {
	ToolCallID string          `json:"toolCallId"`
	Title      string          `json:"title,omitempty"`
	Kind       string          `json:"kind,omitempty"`
	RawInput   json.RawMessage `json:"rawInput,omitempty"`
	// Locations are the files the tool call touches, as the agent reports them.
	Locations []ToolCallLocation `json:"locations,omitempty"`
}

// ToolCallLocation is a file a tool call touches, with the line when the agent gives one.
type ToolCallLocation struct {
	Path string `json:"path"`
	Line int    `json:"line,omitempty"`
}

// PermissionOption is one answer a permission request offers.
type PermissionOption struct {
	OptionID string `json:"optionId"`
	Name     string `json:"name"`
	Kind     string `json:"kind"`
}

// RequestPermissionRequest asks the client to decide a tool call.
type RequestPermissionRequest struct {
	SessionID string             `json:"sessionId"`
	ToolCall  ToolCallRef        `json:"toolCall"`
	Options   []PermissionOption `json:"options"`
	Meta      map[string]any     `json:"_meta,omitempty"`
}

// PermissionOutcome is the client's answer: "selected" with an option, or "cancelled".
type PermissionOutcome struct {
	Outcome  string `json:"outcome"`
	OptionID string `json:"optionId,omitempty"`
}

// RequestPermissionResponse answers RequestPermissionRequest.
type RequestPermissionResponse struct {
	Outcome PermissionOutcome `json:"outcome"`
}

// DefaultPermissionOptions are the options Sleipnir offers when it asks.
func DefaultPermissionOptions() []PermissionOption {
	return []PermissionOption{
		{OptionID: "allow", Name: "Allow", Kind: AllowOnce},
		{OptionID: "allow_always", Name: "Allow always", Kind: AllowAlways},
		{OptionID: "reject", Name: "Reject", Kind: RejectOnce},
	}
}

// ReadTextFileRequest reads a file through the client.
type ReadTextFileRequest struct {
	SessionID string `json:"sessionId"`
	Path      string `json:"path"`
	Line      int    `json:"line,omitempty"`
	Limit     int    `json:"limit,omitempty"`
}

// ReadTextFileResponse is a file's text.
type ReadTextFileResponse struct {
	Content string `json:"content"`
}

// WriteTextFileRequest writes a file through the client.
type WriteTextFileRequest struct {
	SessionID string `json:"sessionId"`
	Path      string `json:"path"`
	Content   string `json:"content"`
}
