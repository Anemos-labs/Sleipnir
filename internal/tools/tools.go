// Package tools defines the tool contract shared by all built-in and external
// (MCP) tools, plus the pieces every tool leans on: output truncation with
// recall handles, and cross-agent file state for staleness checks.
package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"sync"
	"time"

	"github.com/anemos-labs/sleipnir/internal/core"
	"github.com/anemos-labs/sleipnir/internal/events"
	"github.com/anemos-labs/sleipnir/internal/perm"
)

// Tool is one capability offered to models.
//
// Every agent in a session is offered the same tool list (identical bytes are
// what lets the provider cache the tool schemas once for the whole agent tree), so
// role restrictions are enforced at run time through permissions and Guard,
// never by hiding tools.
type Tool interface {
	Spec() core.ToolSpec
	// Run executes the call. Errors that the model can act on (bad arguments,
	// file not found, command failed) are returned as Result{IsError: true};
	// a non-nil error means the harness itself failed.
	Run(ctx context.Context, c *Call) (*Result, error)
}

// ArgSynonyms is implemented by a tool that accepts input keys besides the properties of its schema, spellings other harnesses
// use for one of them ("file_path" for "path"). Each key maps to the property it stands for. The dispatcher reads it to tell
// whether a call written under another harness's name for the tool has arguments the tool understands.
type ArgSynonyms interface {
	ArgSynonyms() map[string]string
}

// Call is one tool invocation.
type Call struct {
	ID    string
	Name  string
	Input json.RawMessage
	Env   *Env
}

// Result is what a tool returns to the model (and the UI).
type Result struct {
	// Text is the model-visible output, already truncated to Env.Limits.
	Text    string
	IsError bool
	// Blocks are extra model-visible blocks (images).
	Blocks []core.Block
	// FullRef is the blob holding the complete output when Text was truncated;
	// Handle is the short id the model can pass to the recall tool.
	FullRef core.Hash
	Handle  string
	// FullChars is the length of the complete output FullRef holds.
	FullChars int
	Truncated bool
	// Unchanged says the call succeeded and changed nothing: a write of the content a file already has, edits that leave it
	// identical. Such a call is not progress, however often it succeeds (the stall sweep, the repetition guard).
	Unchanged bool
	// Recorded says the call added to a record the harness keeps for the task (a scan's points and leads, a research run's
	// notes and pages): progress on the task, though the tool is read-only and changes no file of the project.
	Recorded bool
	// Meta carries structured details for logs and UIs (exit code, diff, ...).
	Meta map[string]any
}

// Errorf builds a model-visible error result.
func Errorf(format string, args ...any) *Result {
	return &Result{Text: fmt.Sprintf(format, args...), IsError: true}
}

// Guard lets the session veto or observe writes (the session records each one for checkpoints).
type Guard interface {
	// BeforeWrite is called before an agent modifies path. A non-nil error is
	// shown to the model verbatim and the write does not happen.
	BeforeWrite(agent, path string) error
	AfterWrite(agent, path string)
}

// NoGuard permits everything.
type NoGuard struct{}

// BeforeWrite allows all writes when no write guard is installed.
func (NoGuard) BeforeWrite(string, string) error { return nil }

// AfterWrite discards write notifications when no write guard is installed.
func (NoGuard) AfterWrite(string, string) {}

// Snapshotter records a file's prior state before it is modified so edits can
// be rewound (checkpoints).
type Snapshotter interface {
	Before(agent, path string) error
}

// CommandWatcher is a Snapshotter that can also tell what a shell command did to the project's files: WatchCommand is called just
// before the command runs, and the function it returns once it has ended.
type CommandWatcher interface {
	WatchCommand(agent string) (done func())
}

// Limits bound tool output and work.
type Limits struct {
	// MaxOutputChars truncates model-visible output (head + tail kept).
	MaxOutputChars int
	// MaxReadBytes refuses to read files larger than this without a range.
	MaxReadBytes int64
	// DefaultTimeout / MaxTimeout apply to shell commands.
	DefaultTimeout time.Duration
	MaxTimeout     time.Duration
}

// DefaultLimits are conservative defaults: 24k chars is about 6k tokens.
func DefaultLimits() Limits {
	return Limits{
		MaxOutputChars: 24_000,
		MaxReadBytes:   4 << 20,
		DefaultTimeout: 2 * time.Minute,
		MaxTimeout:     10 * time.Minute,
	}
}

// Env is the execution context handed to tools. It is per agent.
type Env struct {
	Agent string
	Role  string
	// Cwd is the agent's working directory (a worktree in isolated mode);
	// Root is the project root permissions are scoped to.
	Cwd  string
	Root string
	// Tmp is the session's scratch directory (the TMPDIR its commands get): a path a model writes as $TMPDIR/x or ${TMPDIR}/x
	// names a file there. Empty when the session keeps none.
	Tmp string

	Files   *FileState
	Guard   Guard
	Perm    perm.Requester
	Snap    Snapshotter
	Blobs   events.Blobs
	Emit    events.Emitter
	Handles *Handles

	// RequestCompact queues a fold of the calling agent's context after the current tool batch.
	RequestCompact func() error

	// Blind says the agent's model takes text only and no other model describes pictures for it: an image a tool returns is
	// replaced by a note, so a tool that can answer in words (the browser's page view) does so instead.
	Blind bool

	// Out streams live output to the UI as a tool runs (stream is "stdout",
	// "stderr" or "info").
	Out func(stream, text string)

	Limits Limits
	Now    func() time.Time
}

// Defaults fills unset fields with safe no-op values.
func (e *Env) Defaults() *Env {
	if e.Files == nil {
		e.Files = NewFileState()
	}
	if e.Guard == nil {
		e.Guard = NoGuard{}
	}
	if e.Perm == nil {
		e.Perm = perm.DenyAll{} // fail closed: see perm.DenyAll
	}
	if e.Emit == nil {
		e.Emit = events.Discard{}
	}
	if e.Handles == nil {
		e.Handles = NewHandles()
	}
	if e.Out == nil {
		e.Out = func(string, string) {}
	}
	if e.Limits == (Limits{}) {
		e.Limits = DefaultLimits()
	}
	if e.Now == nil {
		e.Now = time.Now
	}
	return e
}

// Registry holds tools by name.
type Registry struct {
	mu    sync.RWMutex
	tools map[string]Tool
}

// NewRegistry returns an empty registry.
func NewRegistry() *Registry { return &Registry{tools: map[string]Tool{}} }

// Register adds a tool, replacing any tool with the same name.
func (r *Registry) Register(t Tool) {
	r.mu.Lock()
	r.tools[t.Spec().Name] = t
	r.mu.Unlock()
}

// Get returns a tool by name.
func (r *Registry) Get(name string) (Tool, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	t, ok := r.tools[name]
	return t, ok
}

// Remove takes a tool out of the registry by name and returns it. A removed tool
// is no longer in Specs or Names, and Register puts it back.
func (r *Registry) Remove(name string) (Tool, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	t, ok := r.tools[name]
	if ok {
		delete(r.tools, name)
	}
	return t, ok
}

// Names returns the registered tool names, sorted.
func (r *Registry) Names() []string {
	r.mu.RLock()
	out := make([]string, 0, len(r.tools))
	for n := range r.tools {
		out = append(out, n)
	}
	r.mu.RUnlock()
	sort.Strings(out)
	return out
}

// Specs returns tool specs sorted by name with canonical schemas: the exact
// list every agent sends.
func (r *Registry) Specs() ([]core.ToolSpec, error) {
	r.mu.RLock()
	out := make([]core.ToolSpec, 0, len(r.tools))
	for _, t := range r.tools {
		s := t.Spec()
		cs, err := core.Canonical(s.InputSchema)
		if err != nil {
			r.mu.RUnlock()
			return nil, fmt.Errorf("tool %s: %w", s.Name, err)
		}
		s.InputSchema = cs
		out = append(out, s)
	}
	r.mu.RUnlock()
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}
