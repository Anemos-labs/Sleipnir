package acp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// ClientHooks is what a client does with what its agent sends. Every field is optional.
type ClientHooks struct {
	// Update receives each streamed update, in order. It must return quickly.
	Update func(sessionID string, u SessionUpdate)
	// Permission decides a tool call the agent asks about and returns the chosen option id, or "" for cancelled. Nil
	// rejects every request (fail closed).
	Permission func(ctx context.Context, r RequestPermissionRequest) string
	// FsRoot, when set, makes the client serve fs/read_text_file and fs/write_text_file for paths inside it (after
	// resolving links); anything outside is refused. Empty serves no file methods.
	FsRoot string
	// BeforeWrite, when set, is called before a served write and may refuse it with an error.
	BeforeWrite func(path string) error
}

// Client is the client end of an ACP connection: it starts sessions on an agent and runs turns.
type Client struct {
	conn  *Conn
	hooks ClientHooks
	// Agent is what initialize reported.
	Agent InitializeResponse
}

// NewClient wraps a reader and writer connected to an agent. Call Serve (usually in a goroutine) and then Initialize.
func NewClient(r interface{ Read([]byte) (int, error) }, w interface{ Write([]byte) (int, error) }, hooks ClientHooks) *Client {
	c := &Client{hooks: hooks}
	c.conn = NewConn(r, w, c.handle)
	return c
}

// Conn is the underlying connection.
func (c *Client) Conn() *Conn { return c.conn }

// Serve reads the agent's messages until the connection ends.
func (c *Client) Serve(ctx context.Context) error { return c.conn.Serve(ctx) }

// Initialize negotiates the protocol.
func (c *Client) Initialize(ctx context.Context, info Implementation) error {
	req := InitializeRequest{ProtocolVersion: ProtocolVersion, ClientInfo: &info,
		ClientCapabilities: ClientCapabilities{Fs: FsCapabilities{ReadTextFile: c.hooks.FsRoot != "", WriteTextFile: c.hooks.FsRoot != ""}}}
	if err := c.conn.Call(ctx, MethodInitialize, req, &c.Agent); err != nil {
		return err
	}
	if c.Agent.ProtocolVersion != ProtocolVersion {
		return fmt.Errorf("acp: agent speaks protocol version %d, want %d", c.Agent.ProtocolVersion, ProtocolVersion)
	}
	return nil
}

// NewSession starts a session in cwd.
func (c *Client) NewSession(ctx context.Context, cwd string, meta map[string]any) (string, error) {
	var res NewSessionResponse
	if err := c.conn.Call(ctx, MethodSessionNew, NewSessionRequest{Cwd: cwd, McpServers: []json.RawMessage{}, Meta: meta}, &res); err != nil {
		return "", err
	}
	if res.SessionID == "" {
		return "", errors.New("acp: agent returned no session id")
	}
	return res.SessionID, nil
}

// Prompt runs one turn and returns how it ended. Updates arrive through ClientHooks.Update while it runs.
func (c *Client) Prompt(ctx context.Context, sessionID, text string) (PromptResponse, error) {
	var res PromptResponse
	err := c.conn.Call(ctx, MethodSessionPrompt, PromptRequest{SessionID: sessionID, Prompt: []ContentBlock{TextBlock(text)}}, &res)
	return res, err
}

// Cancel asks the agent to stop the session's running turn.
func (c *Client) Cancel(sessionID string) error {
	return c.conn.Notify(MethodSessionCancel, CancelNotification{SessionID: sessionID})
}

// SetConfigOption changes a session option. An agent that has no such option answers with an error, which callers may ignore.
func (c *Client) SetConfigOption(ctx context.Context, sessionID, id, value string) error {
	return c.conn.Call(ctx, MethodSetConfigOption, SetConfigOptionRequest{SessionID: sessionID, ConfigID: id, Value: value}, nil)
}

// handle answers what the agent sends.
func (c *Client) handle(ctx context.Context, method string, params json.RawMessage, _ bool) (any, error) {
	switch method {
	case MethodSessionUpdate:
		var n SessionNotification
		if err := json.Unmarshal(params, &n); err != nil {
			return nil, Errorf(CodeInvalidParams, "session/update: %v", err)
		}
		if c.hooks.Update != nil {
			c.hooks.Update(n.SessionID, n.Update)
		}
		return nil, nil
	case MethodRequestPermission:
		var r RequestPermissionRequest
		if err := json.Unmarshal(params, &r); err != nil {
			return nil, Errorf(CodeInvalidParams, "session/request_permission: %v", err)
		}
		choice := ""
		if c.hooks.Permission != nil {
			choice = c.hooks.Permission(ctx, r)
		} else {
			for _, o := range r.Options {
				if o.Kind == RejectOnce {
					choice = o.OptionID
					break
				}
			}
		}
		if choice == "" {
			return RequestPermissionResponse{Outcome: PermissionOutcome{Outcome: "cancelled"}}, nil
		}
		return RequestPermissionResponse{Outcome: PermissionOutcome{Outcome: "selected", OptionID: choice}}, nil
	case MethodReadTextFile:
		var r ReadTextFileRequest
		if err := json.Unmarshal(params, &r); err != nil {
			return nil, Errorf(CodeInvalidParams, "fs/read_text_file: %v", err)
		}
		p, err := c.confined(r.Path)
		if err != nil {
			return nil, err
		}
		text, err := readLines(p, r.Line, r.Limit)
		if err != nil {
			return nil, Errorf(CodeInternal, "read %s: %v", r.Path, err)
		}
		return ReadTextFileResponse{Content: text}, nil
	case MethodWriteTextFile:
		var r WriteTextFileRequest
		if err := json.Unmarshal(params, &r); err != nil {
			return nil, Errorf(CodeInvalidParams, "fs/write_text_file: %v", err)
		}
		p, err := c.confined(r.Path)
		if err != nil {
			return nil, err
		}
		if c.hooks.BeforeWrite != nil {
			if err := c.hooks.BeforeWrite(p); err != nil {
				return nil, Errorf(CodeInvalidRequest, "write %s refused: %v", r.Path, err)
			}
		}
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return nil, Errorf(CodeInternal, "write %s: %v", r.Path, err)
		}
		if err := os.WriteFile(p, []byte(r.Content), 0o644); err != nil {
			return nil, Errorf(CodeInternal, "write %s: %v", r.Path, err)
		}
		return nil, nil
	}
	return nil, Errorf(CodeMethodNotFound, "method %s not supported", method)
}

// confined resolves a path the agent named and refuses one outside FsRoot.
func (c *Client) confined(path string) (string, error) {
	if c.hooks.FsRoot == "" {
		return "", Errorf(CodeMethodNotFound, "this client serves no files")
	}
	if !filepath.IsAbs(path) {
		return "", Errorf(CodeInvalidParams, "path %q is not absolute", path)
	}
	root, err := filepath.EvalSymlinks(c.hooks.FsRoot)
	if err != nil {
		root = filepath.Clean(c.hooks.FsRoot)
	}
	p := filepath.Clean(path)
	// Resolve the longest existing ancestor, so a link inside the root that leads out of it is outside.
	resolved := p
	for dir, rest := p, ""; ; {
		if r, err := filepath.EvalSymlinks(dir); err == nil {
			resolved = filepath.Join(r, rest)
			// what lies below the existing ancestor does not exist, unless it is a link whose target does not (yet): a write would
			// follow it wherever it points
			for at, part := r, rest; part != ""; {
				first, tail, _ := strings.Cut(part, string(filepath.Separator))
				at, part = filepath.Join(at, first), tail
				fi, lerr := os.Lstat(at)
				if lerr != nil {
					break
				}
				if fi.Mode()&os.ModeSymlink != 0 {
					return "", Errorf(CodeInvalidRequest, "path %s goes through a link whose target does not exist", path)
				}
			}
			break
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		rest = filepath.Join(filepath.Base(dir), rest)
		dir = parent
	}
	if rel, err := filepath.Rel(root, resolved); err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", Errorf(CodeInvalidRequest, "path %s is outside the agent's directory %s", path, c.hooks.FsRoot)
	}
	return resolved, nil
}

// MaxReadBytes bounds the text one fs/read_text_file answers with: a larger file is read in parts, by line and limit.
const MaxReadBytes = 8 << 20

// readLines returns limit lines of the regular file at p from line (1-based); zero values mean from the start and to the end. The
// file is read as far as the lines asked for, and an answer longer than MaxReadBytes is refused: what the agent asks for is held in
// memory and sent as one message.
func readLines(p string, line, limit int) (string, error) {
	f, err := os.OpenFile(p, os.O_RDONLY|openNoBlock, 0)
	if err != nil {
		return "", err
	}
	defer f.Close()
	if fi, err := f.Stat(); err != nil || !fi.Mode().IsRegular() {
		return "", errors.New("not a regular file")
	}
	br := bufio.NewReader(f)
	var b strings.Builder
	for n := 1; limit <= 0 || n < max(line, 1)+limit; n++ {
		l, err := br.ReadString('\n')
		if n >= line {
			if b.Len()+len(l) > MaxReadBytes {
				return "", fmt.Errorf("the text asked for is larger than %d MB: read it in parts with line and limit", MaxReadBytes>>20)
			}
			b.WriteString(l)
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", err
		}
	}
	return b.String(), nil
}
