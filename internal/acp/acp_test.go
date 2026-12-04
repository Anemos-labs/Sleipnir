package acp

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeAgent streams numbered chunks, asks one permission when the prompt says "ask", and waits for cancel when it says
// "block".
type fakeAgent struct {
	mu       sync.Mutex
	cancels  map[string]chan struct{}
	sessions int
	cwd      string
	options  map[string]string
}

func newFakeAgent() *fakeAgent {
	return &fakeAgent{cancels: map[string]chan struct{}{}, options: map[string]string{}}
}

func (f *fakeAgent) NewSession(_ context.Context, r NewSessionRequest) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sessions++
	f.cwd = r.Cwd
	id := fmt.Sprintf("s%d", f.sessions)
	f.cancels[id] = make(chan struct{}, 1)
	return id, nil
}

func (f *fakeAgent) Prompt(ctx context.Context, sid, text string, out *AgentConn) (PromptResponse, error) {
	f.mu.Lock()
	cancel := f.cancels[sid]
	f.mu.Unlock()
	if cancel == nil {
		return PromptResponse{}, Errorf(CodeInvalidParams, "unknown session %s", sid)
	}
	switch {
	case strings.Contains(text, "ask"):
		choice, err := out.RequestPermission(ctx, RequestPermissionRequest{SessionID: sid,
			ToolCall: ToolCallRef{ToolCallID: "t1", Title: "rm -rf build", Kind: "execute"}, Options: DefaultPermissionOptions()})
		if err != nil {
			return PromptResponse{}, err
		}
		_ = out.Update(sid, SessionUpdate{Kind: UpdateMessageChunk, Content: &ContentBlock{Type: "text", Text: "choice=" + choice}})
		return PromptResponse{StopReason: StopEndTurn}, nil
	case strings.Contains(text, "block"):
		_ = out.Update(sid, SessionUpdate{Kind: UpdateToolCall, ToolCallID: "t", Title: "sleep", ToolKind: "execute", Status: ToolPending})
		select {
		case <-cancel:
			return PromptResponse{StopReason: StopCancelled}, nil
		case <-time.After(10 * time.Second):
			return PromptResponse{StopReason: StopEndTurn}, nil
		}
	}
	for i := range 200 {
		_ = out.Update(sid, SessionUpdate{Kind: UpdateMessageChunk, Content: &ContentBlock{Type: "text", Text: fmt.Sprintf("%d,", i)}})
	}
	_ = out.Update(sid, SessionUpdate{Kind: UpdateToolCallUpdate, ToolCallID: "x", Status: ToolCompleted,
		ToolContent: []ToolCallContent{{Type: "content", Content: &ContentBlock{Type: "text", Text: "out"}}}, Cost: 0.25})
	return PromptResponse{StopReason: StopEndTurn}, nil
}

func (f *fakeAgent) Cancel(sid string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if c := f.cancels[sid]; c != nil {
		select {
		case c <- struct{}{}:
		default:
		}
	}
}

func (f *fakeAgent) SetConfigOption(_ context.Context, _, id, value string) error {
	if id != "model" {
		return Errorf(CodeInvalidParams, "no option %s", id)
	}
	f.mu.Lock()
	f.options[id] = value
	f.mu.Unlock()
	return nil
}

// pair connects a client to a fake agent in-process.
func pair(t *testing.T, hooks ClientHooks) (*Client, *fakeAgent) {
	t.Helper()
	cr, cw, ar, aw, closeAll := Pipe()
	fa := newFakeAgent()
	ag := NewAgentConn(ar, aw, Implementation{Name: "fake"}, fa)
	cl := NewClient(cr, cw, hooks)
	ctx, cancel := context.WithCancel(context.Background())
	go func() { _ = ag.Serve(ctx) }()
	go func() { _ = cl.Serve(ctx) }()
	t.Cleanup(func() { cancel(); closeAll() })
	if err := cl.Initialize(context.Background(), Implementation{Name: "test"}); err != nil {
		t.Fatal(err)
	}
	return cl, fa
}

func TestPromptStreamsUpdatesInOrder(t *testing.T) {
	var mu sync.Mutex
	var got strings.Builder
	var tool SessionUpdate
	cl, fa := pair(t, ClientHooks{Update: func(_ string, u SessionUpdate) {
		mu.Lock()
		defer mu.Unlock()
		if u.Kind == UpdateMessageChunk {
			got.WriteString(u.Content.Text)
		}
		if u.Kind == UpdateToolCallUpdate {
			tool = u
		}
	}})
	sid, err := cl.NewSession(context.Background(), "/work", nil)
	if err != nil {
		t.Fatal(err)
	}
	if fa.cwd != "/work" {
		t.Fatalf("cwd %q", fa.cwd)
	}
	res, err := cl.Prompt(context.Background(), sid, "go")
	if err != nil || res.StopReason != StopEndTurn {
		t.Fatalf("prompt: %v %+v", err, res)
	}
	var want strings.Builder
	for i := range 200 {
		fmt.Fprintf(&want, "%d,", i)
	}
	mu.Lock()
	defer mu.Unlock()
	if got.String() != want.String() {
		t.Fatalf("chunks out of order or missing:\n%s", got.String())
	}
	if tool.ToolText() != "out" || tool.Cost != 0.25 || tool.Status != ToolCompleted {
		t.Fatalf("tool update lost fields: %+v", tool)
	}
}

func TestPermissionRoundTripAndFailClosed(t *testing.T) {
	var asked RequestPermissionRequest
	var text string
	cl, _ := pair(t, ClientHooks{
		Permission: func(_ context.Context, r RequestPermissionRequest) string { asked = r; return "allow" },
		Update:     func(_ string, u SessionUpdate) { text = u.Content.Text },
	})
	sid, _ := cl.NewSession(context.Background(), "/w", nil)
	if _, err := cl.Prompt(context.Background(), sid, "ask"); err != nil {
		t.Fatal(err)
	}
	if asked.ToolCall.Title != "rm -rf build" || text != "choice=allow" {
		t.Fatalf("asked %+v text %q", asked, text)
	}
	// Without a Permission hook the client rejects.
	cl2, _ := pair(t, ClientHooks{Update: func(_ string, u SessionUpdate) { text = u.Content.Text }})
	sid2, _ := cl2.NewSession(context.Background(), "/w", nil)
	if _, err := cl2.Prompt(context.Background(), sid2, "ask"); err != nil {
		t.Fatal(err)
	}
	if text != "choice=reject" {
		t.Fatalf("no hook should reject, got %q", text)
	}
}

func TestCancelStopsTurn(t *testing.T) {
	started := make(chan struct{}, 1)
	cl, _ := pair(t, ClientHooks{Update: func(_ string, u SessionUpdate) {
		if u.Kind == UpdateToolCall {
			started <- struct{}{}
		}
	}})
	sid, _ := cl.NewSession(context.Background(), "/w", nil)
	done := make(chan PromptResponse, 1)
	go func() {
		res, _ := cl.Prompt(context.Background(), sid, "block")
		done <- res
	}()
	<-started
	if err := cl.Cancel(sid); err != nil {
		t.Fatal(err)
	}
	select {
	case res := <-done:
		if res.StopReason != StopCancelled {
			t.Fatalf("stop %q", res.StopReason)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("cancel did not stop the turn")
	}
}

func TestConfigOptionAndUnknownMethod(t *testing.T) {
	cl, fa := pair(t, ClientHooks{})
	sid, _ := cl.NewSession(context.Background(), "/w", nil)
	if err := cl.SetConfigOption(context.Background(), sid, "model", "m1"); err != nil {
		t.Fatal(err)
	}
	if fa.options["model"] != "m1" {
		t.Fatal("option not set")
	}
	err := cl.SetConfigOption(context.Background(), sid, "nope", "x")
	var e *Error
	if !errors.As(err, &e) || e.Code != CodeInvalidParams {
		t.Fatalf("want invalid params, got %v", err)
	}
	err = cl.Conn().Call(context.Background(), "nope/nope", map[string]any{}, nil)
	if !errors.As(err, &e) || e.Code != CodeMethodNotFound {
		t.Fatalf("want method not found, got %v", err)
	}
}

func TestFsConfinement(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "secret"), []byte("s"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "link")); err != nil {
		t.Fatal(err)
	}
	cr, cw, ar, aw, closeAll := Pipe()
	defer closeAll()
	cl := NewClient(cr, cw, ClientHooks{FsRoot: root})
	agentSide := NewConn(ar, aw, nil)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = cl.Serve(ctx) }()
	go func() { _ = agentSide.Serve(ctx) }()

	in := filepath.Join(root, "a", "b.txt")
	if err := agentSide.Call(ctx, MethodWriteTextFile, WriteTextFileRequest{Path: in, Content: "l1\nl2\nl3\n"}, nil); err != nil {
		t.Fatal(err)
	}
	var rd ReadTextFileResponse
	if err := agentSide.Call(ctx, MethodReadTextFile, ReadTextFileRequest{Path: in, Line: 2, Limit: 1}, &rd); err != nil {
		t.Fatal(err)
	}
	if rd.Content != "l2\n" {
		t.Fatalf("read %q", rd.Content)
	}
	for _, p := range []string{filepath.Join(outside, "secret"), filepath.Join(root, "link", "secret"), filepath.Join(root, "..", "x"), "rel.txt"} {
		if err := agentSide.Call(ctx, MethodReadTextFile, ReadTextFileRequest{Path: p}, &rd); err == nil {
			t.Fatalf("read of %s was served", p)
		}
		if err := agentSide.Call(ctx, MethodWriteTextFile, WriteTextFileRequest{Path: p, Content: "x"}, nil); err == nil {
			t.Fatalf("write of %s was served", p)
		}
	}
	// a link inside the root to a file outside it that does not exist yet: a write would create the file where the link points
	planted := filepath.Join(outside, "planted")
	if err := os.Symlink(planted, filepath.Join(root, "dangling")); err != nil {
		t.Fatal(err)
	}
	if err := agentSide.Call(ctx, MethodWriteTextFile, WriteTextFileRequest{Path: filepath.Join(root, "dangling"), Content: "x"}, nil); err == nil {
		t.Fatal("a write through a dangling link was served")
	}
	if _, err := os.Lstat(planted); err == nil {
		t.Fatal("a write through a dangling link created a file outside the root")
	}
}

func TestCallFailsWhenPeerGoes(t *testing.T) {
	cr, cw, _, aw, closeAll := Pipe()
	cl := NewClient(cr, cw, ClientHooks{})
	go func() { _ = cl.Serve(context.Background()) }()
	errc := make(chan error, 1)
	go func() { errc <- cl.Initialize(context.Background(), Implementation{Name: "t"}) }()
	time.Sleep(20 * time.Millisecond)
	_ = aw
	closeAll()
	select {
	case err := <-errc:
		if err == nil {
			t.Fatal("initialize succeeded with no agent")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("call hung after the peer went away")
	}
}

// TestMain lets the test binary act as an external ACP agent for TestSubprocessAgent.
func TestMain(m *testing.M) {
	if os.Getenv("ACP_FAKE_AGENT") == "1" {
		ag := NewAgentConn(os.Stdin, os.Stdout, Implementation{Name: "fake-process"}, newFakeAgent())
		_ = ag.Serve(context.Background())
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func TestSubprocessAgent(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	p, err := StartProcess(ctx, ProcessSpec{Command: exe, Args: []string{"-test.run=^$"}, Env: []string{"ACP_FAKE_AGENT=1"}})
	if err != nil {
		t.Fatal(err)
	}
	var n int
	var mu sync.Mutex
	cl := NewClient(p.Reader(), p.Writer(), ClientHooks{Update: func(string, SessionUpdate) { mu.Lock(); n++; mu.Unlock() }})
	go func() { _ = cl.Serve(ctx) }()
	if err := cl.Initialize(ctx, Implementation{Name: "t"}); err != nil {
		t.Fatalf("initialize: %v (stderr %s)", err, p.Stderr())
	}
	if cl.Agent.AgentInfo == nil || cl.Agent.AgentInfo.Name != "fake-process" {
		t.Fatalf("agent info %+v", cl.Agent.AgentInfo)
	}
	sid, err := cl.NewSession(ctx, t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if res, err := cl.Prompt(ctx, sid, "go"); err != nil || res.StopReason != StopEndTurn {
		t.Fatalf("prompt %v %+v", err, res)
	}
	mu.Lock()
	if n != 201 {
		t.Fatalf("updates %d", n)
	}
	mu.Unlock()
	if err := p.Close(2 * time.Second); err != nil {
		t.Fatalf("close: %v", err)
	}
}
