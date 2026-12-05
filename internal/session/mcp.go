package session

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/anemos-labs/sleipnir/internal/plugin"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/anemos-labs/sleipnir/internal/config"
	"github.com/anemos-labs/sleipnir/internal/core"
	"github.com/anemos-labs/sleipnir/internal/harden"
	"github.com/anemos-labs/sleipnir/internal/mcp"
	"github.com/anemos-labs/sleipnir/internal/perm"
	"github.com/anemos-labs/sleipnir/internal/tools"
)

// mcpStartup bounds how long a session waits for its MCP servers before it
// freezes the tool list. A server that is not ready by then is left out of this
// session (its supervisor keeps trying, and /mcp says what it is doing): the
// list cannot change afterwards without rewriting every agent's cached prefix.
const mcpStartup = 20 * time.Second

// mcpState is the session's MCP connection: the manager, the snapshot whose
// tools were registered (frozen for the session), and the remembered approvals.
type mcpState struct {
	mgr       *mcp.Manager
	snap      *mcp.Snapshot
	approvals *approvalStore
	names     map[string]string // entry fingerprint -> server name, for approval prompts
	refused   []string          // servers left out for want of approval (headless)
	prompter  perm.Prompter

	mu      sync.Mutex
	warned  map[string]bool // change notices already shown, by server
	started time.Time
}

// startMCP connects the configured servers and registers their tools. Nothing
// here is fatal: a server that fails to start, is refused or is misconfigured is
// reported and left out, and the session goes on with the tools it has.
//
// Where an entry came from decides whether it may start unasked. The user's own
// configuration is trusted. An entry that arrives with a repository (the
// project's .sleipnir/config.json or .mcp.json, read only when the project is
// trusted at all) can name any command or URL and its tool descriptions land in
// every agent's prompt, so it starts only after the user approves that exact
// entry (approvals are remembered per project by the entry's fingerprint, so a
// commit that changes the command asks again). A headless session cannot ask and
// leaves such servers out.
func (s *Session) startMCP(ctx context.Context, reg *tools.Registry) {
	o := s.opts
	if o.NoMCP {
		return
	}
	servers, issues := s.mcpServers()
	for _, is := range issues {
		s.notice("", is.Error())
	}
	if err := commandLineServersKept(o.MCPServers, servers); err != nil {
		s.mcpRefused = err
		return
	}
	if len(servers) == 0 {
		return
	}
	st := &mcpState{
		approvals: openApprovals(filepath.Join(stateRoot(o.Home), "mcp-approvals.json")),
		names:     map[string]string{},
		warned:    map[string]bool{},
		// a project's server starts only on a person's yes: a hook that answers permission questions is no such answer, and
		// with nobody there (a headless run) the server is left out
		prompter: o.Prompter,
		started:  o.Now(),
	}
	for name, c := range servers {
		st.names[c.Fingerprint()] = name
	}
	s.mcp = st
	st.mgr = mcp.NewManager(mcp.Options{
		Servers: servers, Env: mcpEnv(), Cwd: o.Cwd,
		Roots:    []mcp.Root{{Path: o.Root, Name: filepath.Base(o.Root)}},
		Approve:  s.mcpApprove,
		OnChange: s.mcpChanged,
		Logf: func(format string, args ...any) {
			// Routine server status (connected, reconnected) is recorded, not shown: the manager's lines carry their own prefix.
			s.Log.Emit("", TypeMCPStatus, map[string]any{"msg": fmt.Sprintf(format, args...)})
		},
		ClientName: "sleipnir", ClientVersion: Version,
		// A server's images (a browser screenshot, a rendered figure) reach the model as the read tool's do: the agent keeps the
		// newest attached, scales what is too large and describes the rest, and a model without image input gets descriptions.
		AttachMedia: true,
	})
	sctx, cancel := context.WithTimeout(ctx, mcpStartup)
	defer cancel()
	if err := st.mgr.Start(sctx); err != nil {
		var se *mcp.StartError
		if errors.As(err, &se) {
			names := make([]string, 0, len(se.Failed))
			for n := range se.Failed {
				names = append(names, n)
			}
			sort.Strings(names)
			for _, n := range names {
				// the error names the server already; the notice names it once, and says what is lost and where to look
				why := strings.TrimPrefix(fmt.Sprint(se.Failed[n]), fmt.Sprintf("server %q: ", n))
				s.notice("", fmt.Sprintf("mcp: server %q did not start (%s): its tools are not in this session; `sleipnir mcp test %s` shows why, and a new session tries it again", n, why, n))
			}
		} else {
			s.notice("", "mcp: "+err.Error())
		}
	}
	st.snap = st.mgr.Snapshot() // adopt: this is the tool list the session freezes
	st.snap.Register(reg)
	for _, w := range st.snap.Warnings() {
		s.notice("", "mcp: "+w)
	}
	for _, n := range st.snap.Notes() {
		// Tools that load on demand are the designed path for a large server, not a problem: recorded, not shown.
		s.Log.Emit("", TypeMCPStatus, map[string]any{"msg": "mcp: " + n})
	}
}

// TypeMCPStatus records routine MCP status (a server connected, its tools load on demand) in the log without showing it as a
// notice in either interface; problems stay notices.
const TypeMCPStatus = "mcp.status"

// commandLineServersKept reports a server the command line names that the session would leave out: the parser
// reads the first mcp.MaxServers entries of a scope by name and the manager fails any server past mcp.MaxServers
// overall, so beside a large configuration a named server can fall past the limit. The caller of
// run --mcp-config named it for this run, which must not start without it.
func commandLineServersKept(named map[string]json.RawMessage, servers map[string]mcp.ServerConfig) error {
	if len(named) == 0 {
		return nil
	}
	order := make([]string, 0, len(servers))
	for name := range servers {
		order = append(order, name)
	}
	sort.Strings(order)
	started := map[string]bool{}
	for i, name := range order {
		started[name] = i < mcp.MaxServers
	}
	missing := []string{}
	for name := range named {
		if !started[name] {
			missing = append(missing, name)
		}
	}
	if len(missing) == 0 {
		return nil
	}
	sort.Strings(missing)
	return fmt.Errorf("--mcp-config: %s would not start: the configuration and plugins name more than %d MCP servers, and a session starts only the first %d by name",
		strings.Join(missing, ", "), mcp.MaxServers, mcp.MaxServers)
}

// mcpEnv is what ${VAR} references in MCP entries resolve against: the process
// environment, and the keys the harness holds itself (harden.MoveKeys took them out
// of the environment, and an entry that names ${SOME_API_KEY} must resolve as it
// always did: what a configuration may see is the same set as before, and approving
// a project entry still shows which variables it asks for).
func mcpEnv() map[string]string {
	env := mcp.EnvMap(os.Environ())
	for _, name := range harden.Held() {
		if v, ok := harden.LookupSecret(name); ok {
			env[name] = v
		}
	}
	return env
}

// mcpFromRepository says whether the entry name of the loaded configuration arrived with the repository, and so needs the
// person's approval of its exact definition. The origin is looked up by the loader's own spelling of the path (a name with a dot
// or a bracket is quoted in it), and an entry whose origin is unknown is held to the project's terms: only a configuration the
// caller handed over whole (no report) counts as the caller's word.
func (s *Session) mcpFromRepository(name string) bool {
	if s.cfgRep == nil {
		return false
	}
	switch s.cfgRep.KindOf(config.Path("mcp", name)) {
	case "defaults", "user", "env", "overrides":
		return false
	}
	return true
}

// mcpServers reads the configured entries, split by where they came from.
func (s *Session) mcpServers() (map[string]mcp.ServerConfig, []mcp.Issue) {
	user, project := map[string]json.RawMessage{}, map[string]json.RawMessage{}
	for name, raw := range s.cfg.MCP {
		if s.mcpFromRepository(name) {
			project[name] = raw // project, local: it arrived with the repository
		} else {
			user[name] = raw
		}
	}
	// The MCP servers of the external plugins that are on: the person installed and turned on each plugin, so its
	// servers count as theirs. A server is named <plugin>-<server>, and a name the configuration has is not replaced.
	for _, st := range s.plugins.List() {
		if !st.External || st.State != plugin.StateOn {
			continue
		}
		servers, err := plugin.MCPServers(st.Manifest, st.Config)
		if err != nil {
			s.notice("", "plugins: "+st.ID+": "+err.Error())
			continue
		}
		for name, raw := range servers {
			full := st.ID + "-" + name
			if _, dup := s.cfg.MCP[full]; !dup {
				user[full] = raw
			}
		}
	}
	// The servers the command line names (run --mcp-config) are the person's own word for this session,
	// so they join the user's entries and replace a configured server of the same name.
	for name, raw := range s.opts.MCPServers {
		user[name] = raw
		delete(project, name)
	}
	// A .mcp.json at the project root is the shared convention of other clients.
	// It is a repository file like any other: read only for a trusted project,
	// and its entries need approval like the project's own.
	var issues []mcp.Issue
	if s.opts.TrustProject {
		if b, err := readSmallRegular(filepath.Join(s.opts.Root, ".mcp.json"), maxMCPJSON); err == nil {
			var doc map[string]json.RawMessage
			if json.Unmarshal(b, &doc) == nil {
				if inner, ok := doc["mcpServers"]; ok {
					var m map[string]json.RawMessage
					if json.Unmarshal(inner, &m) == nil {
						for name, raw := range m {
							if _, given := s.opts.MCPServers[name]; given {
								issues = append(issues, mcp.Issue{Server: name, Message: ".mcp.json entry ignored: --mcp-config already names a server of that name"})
								continue
							}
							if _, dup := s.cfg.MCP[name]; dup {
								issues = append(issues, mcp.Issue{Server: name, Message: ".mcp.json entry ignored: the configuration already defines a server of that name"})
								continue
							}
							project[name] = raw
						}
					}
				}
			}
		}
	}
	servers := map[string]mcp.ServerConfig{}
	merge := func(raw map[string]json.RawMessage, scope mcp.Scope) {
		if len(raw) == 0 {
			return
		}
		got, is := mcp.ParseWith(raw, mcp.ParseOptions{Scope: scope})
		issues = append(issues, is...)
		for name, c := range got {
			servers[name] = c
		}
	}
	merge(user, mcp.ScopeUser)
	merge(project, mcp.ScopeProject)
	return servers, issues
}

// mcpApprove is asked, one server at a time, whether an untrusted entry may
// start. The user sees the whole command line (or the host), the names of the
// variables and headers it uses and the variables it wants from their
// environment; "p" remembers the exact entry for this project.
func (s *Session) mcpApprove(c mcp.ServerConfig) bool {
	st := s.mcp
	fp := c.Fingerprint()
	name := st.names[fp]
	if st.approvals.has(s.opts.Root, fp) {
		return true
	}
	if st.prompter == nil {
		st.mu.Lock()
		st.refused = append(st.refused, name)
		st.mu.Unlock()
		s.notice("", fmt.Sprintf("mcp: server %q from this project is not started: it needs your approval. Run `sleipnir mcp approve %s` after reading `sleipnir mcp list`, or define it in your user configuration", name, name))
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	d := st.prompter(ctx, perm.Request{
		Tool:    perm.ToolMCPServer,
		Summary: fmt.Sprintf("start the MCP server %q from this project's configuration. It %s", name, c.Describe()),
		Network: c.Remote(), Risk: perm.RiskHigh,
	})
	if !d.Allow {
		return false
	}
	if d.Remember == perm.ScopeProject {
		if err := st.approvals.add(s.opts.Root, fp, name); err != nil {
			s.notice("", "mcp: approval not saved: "+err.Error())
		}
	}
	return true
}

// mcpChanged is told when a server's tools would now differ from the frozen
// list. The session keeps what it started with (a change would rewrite every
// agent's cached prefix), so the person is told once per server.
func (s *Session) mcpChanged(c mcp.Change) {
	if c.Kind != mcp.ListTools {
		return
	}
	st := s.mcp
	st.mu.Lock()
	seen := st.warned[c.Server]
	st.warned[c.Server] = true
	st.mu.Unlock()
	if seen {
		return
	}
	s.notice("", fmt.Sprintf("mcp: server %q changed its tools (%s). This session keeps the tool list it started with, so its cache stays intact; start a new session to pick the change up", c.Server, c.Reason))
}

// closeMCP shuts down the session's MCP manager if initialized, ignoring shutdown errors.
func (s *Session) closeMCP() {
	if s.mcp != nil && s.mcp.mgr != nil {
		_ = s.mcp.mgr.Close()
	}
}

// mcpInfo is what session.start records about MCP: which servers, how many
// tools are in the frozen list and its hash.
func (s *Session) mcpInfo() map[string]any {
	if s.mcp == nil || s.mcp.snap == nil {
		return nil
	}
	st := s.mcp.mgr.Status()
	ready := 0
	for _, x := range st {
		if x.State == mcp.StateReady {
			ready++
		}
	}
	return map[string]any{"servers": len(st), "ready": ready, "tools": len(s.mcp.snap.Names()), "hash": core.Hash(s.mcp.snap.Hash()).Short()}
}

// MCPStatus reports every configured server (for /mcp); nil when MCP is off.
func (s *Session) MCPStatus() []mcp.ServerStatus {
	if s.mcp == nil || s.mcp.mgr == nil {
		return nil
	}
	return s.mcp.mgr.Status()
}

// MCPToolNames lists the frozen tool names the model was offered: those in its
// tool list and those it loads on demand, sorted.
func (s *Session) MCPToolNames() []string {
	if s.mcp == nil || s.mcp.snap == nil {
		return nil
	}
	return snapshotToolNames(s.mcp.snap)
}

// snapshotToolNames is the name of every server tool of a snapshot, in its
// tool list or loaded on demand, sorted (mcp__search and mcp__call are no
// server's).
func snapshotToolNames(snap *mcp.Snapshot) []string {
	var names []string
	for _, n := range append(snap.Names(), snap.Deferred()...) {
		if _, _, ok := mcp.ParseName(n); ok {
			names = append(names, n)
		}
	}
	sort.Strings(names)
	return names
}

// MCPReconnect asks a server that gave up (or is misbehaving) to start again. It
// does not change the tool list of the running session.
func (s *Session) MCPReconnect(name string) error {
	if s.mcp == nil || s.mcp.mgr == nil {
		return errors.New("no MCP servers are configured")
	}
	return s.mcp.mgr.Reconnect(name)
}

// MCPPrompts lists the prompts the servers offer, as slash-command entries.
func (s *Session) MCPPrompts() []mcp.PromptEntry {
	if s.mcp == nil || s.mcp.mgr == nil {
		return nil
	}
	return s.mcp.mgr.Prompts()
}

// MCPPrompt renders a server prompt with the given arguments into text the user
// is about to send (they picked it; it is not something a server can push).
func (s *Session) MCPPrompt(ctx context.Context, command string, args map[string]string) (string, error) {
	if s.mcp == nil || s.mcp.mgr == nil {
		return "", errors.New("no MCP servers are configured")
	}
	res, err := s.mcp.mgr.GetPrompt(ctx, command, args)
	if err != nil {
		return "", err
	}
	return res.Text(), nil
}

// ---- remembered approvals ----------------------------------------------------

// approvalStore remembers which project MCP entries the user approved, keyed by
// project root and the entry's fingerprint (so editing an entry asks again). It
// lives in the user's state directory, never in the repository: a repository
// must not be able to pre-approve itself.
//
// The file is the truth, not a copy in memory: every question reads it again,
// and every change reads it, changes it and writes it back whole while holding
// the file's write lock (config.WriteLock), so an approval another program wrote
// (`sleipnir mcp approve` while a session runs) is seen at once and is never
// written over by this process, and changes made in this process at the same
// moment (several sessions of one server) all stay. Between processes the last
// rename wins, as for the trust ledger.
type approvalStore struct {
	path string
}

const approvalsVersion = 1

// approvalsFile is the format of mcp-approvals.json.
type approvalsFile struct {
	Version  int                          `json:"version"`
	Approved map[string]map[string]string `json:"approved"` // root -> fingerprint -> server name (the name is only for humans)
}

// openApprovals returns the store kept at path. Nothing is read until it is asked.
func openApprovals(path string) *approvalStore { return &approvalStore{path: path} }

// load reads the approvals; a file that is missing, malformed or of another
// version holds none.
func (a *approvalStore) load() map[string]map[string]string {
	b, err := os.ReadFile(a.path)
	if err != nil {
		return map[string]map[string]string{}
	}
	var doc approvalsFile
	if json.Unmarshal(b, &doc) != nil || doc.Version != approvalsVersion || doc.Approved == nil {
		return map[string]map[string]string{}
	}
	return doc.Approved
}

// has checks a project-root and fingerprint approval pair against the file as
// it is now.
func (a *approvalStore) has(root, fp string) bool {
	_, ok := a.load()[root][fp]
	return ok
}

// add records an approval: the file is read again under its write lock, changed
// and written back.
func (a *approvalStore) add(root, fp, name string) error {
	return a.update(func(m map[string]map[string]string) {
		if m[root] == nil {
			m[root] = map[string]string{}
		}
		m[root][fp] = name
	})
}

// remove deletes an approval, and the project's bucket when it is left empty,
// the same way.
func (a *approvalStore) remove(root, fp string) error {
	return a.update(func(m map[string]map[string]string) {
		delete(m[root], fp)
		if len(m[root]) == 0 {
			delete(m, root)
		}
	})
}

// update reads the file under its write lock, applies change and writes the
// result back atomically (a temporary file renamed over it, mode 0600).
func (a *approvalStore) update(change func(map[string]map[string]string)) error {
	unlock := config.WriteLock(a.path)
	defer unlock()
	m := a.load()
	change(m)
	b, err := json.MarshalIndent(approvalsFile{approvalsVersion, m}, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(a.path), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(a.path), ".mcp-approvals-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(append(b, '\n')); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), a.path)
}

// MCPApprovals lets the CLI list, grant and revoke remembered approvals without
// a session. Root is the project root.
type MCPApprovals struct{ store *approvalStore }

// OpenMCPApprovals opens the approvals kept under the user's state directory.
func OpenMCPApprovals(home string) *MCPApprovals {
	return &MCPApprovals{store: openApprovals(filepath.Join(stateRoot(home), "mcp-approvals.json"))}
}

// Has reports whether the entry with this fingerprint is approved for root.
func (a *MCPApprovals) Has(root, fingerprint string) bool { return a.store.has(root, fingerprint) }

// Approve remembers an entry for a project.
func (a *MCPApprovals) Approve(root, fingerprint, name string) error {
	return a.store.add(root, fingerprint, name)
}

// Revoke forgets an entry.
func (a *MCPApprovals) Revoke(root, fingerprint string) error {
	return a.store.remove(root, fingerprint)
}

// MCPEntry is one configured server as the CLI shows it.
type MCPEntry struct {
	Name        string
	Config      mcp.ServerConfig
	Fingerprint string
	Trusted     bool // the user's own entry
	Approved    bool // a project entry the user approved for this project
}

// MCPEntries lists the servers a session started in root would consider, with
// their approval state, without starting anything. trustProject says whether the
// project's own configuration would be read at all.
func MCPEntries(home, root string, trustProject bool) ([]MCPEntry, []mcp.Issue, error) {
	cfg, rep, err := config.Load(config.LoadOpts{Cwd: root, Root: root, Home: home, UntrustedProject: !trustProject})
	if err != nil {
		return nil, nil, err
	}
	s := &Session{cfg: cfg, cfgRep: rep, opts: Options{Root: root, TrustProject: trustProject}}
	servers, issues := s.mcpServers()
	ap := OpenMCPApprovals(home)
	names := make([]string, 0, len(servers))
	for n := range servers {
		names = append(names, n)
	}
	sort.Strings(names)
	out := make([]MCPEntry, 0, len(names))
	for _, n := range names {
		c := servers[n]
		fp := c.Fingerprint()
		out = append(out, MCPEntry{Name: n, Config: c, Fingerprint: fp, Trusted: c.Trust || c.Scope == mcp.ScopeUser, Approved: ap.Has(root, fp)})
	}
	return out, issues, nil
}

// ProjectMCPEntry finds the project entry name among the servers a session in root
// would consider with the project trusted: what `mcp approve` and `mcp revoke` act
// on. The error says when there is no such project entry, or when name is the
// user's own entry, which needs no approval.
func ProjectMCPEntry(home, root, name string) (MCPEntry, error) {
	entries, _, err := MCPEntries(home, root, true)
	if err != nil {
		return MCPEntry{}, err
	}
	var e *MCPEntry
	for i := range entries {
		if entries[i].Name == name {
			e = &entries[i]
		}
	}
	if e == nil {
		return MCPEntry{}, fmt.Errorf("no project MCP server %q (see: sleipnir mcp list --trust-project)", name)
	}
	if e.Trusted {
		return MCPEntry{}, fmt.Errorf("%q is your own entry: it needs no approval", name)
	}
	return *e, nil
}

// MCPTestResult is what MCPTest found.
type MCPTestResult struct {
	// Servers is the state of every server that was considered, by name.
	Servers []mcp.ServerStatus
	// Tools are the tool names the started servers offered (the names the model
	// would be sent or would load on demand, mcp__server__tool), sorted.
	Tools []string
	// Refused are the project entries that were not started because they are not
	// approved for the project (nothing asks: approve them first).
	Refused []string
	// Issues are the problems found reading the entries.
	Issues []mcp.Issue
	// Elapsed is how long starting and listing took.
	Elapsed time.Duration
}

// MCPTest starts the MCP servers a session started in dir would start (only those
// named, when names is not empty), lists the tools they offer and stops them. It
// creates no session and writes nothing: no session directory, no log, no
// approval. A project entry (read only with trustProject) starts only when it is
// already approved for the project; nobody is asked. An unknown name is an error.
func MCPTest(ctx context.Context, home, dir string, names []string, trustProject bool) (*MCPTestResult, error) {
	root, _ := config.FindRoot(dir)
	if root == "" {
		root = dir
	}
	if abs, err := filepath.Abs(root); err == nil {
		root = abs
	}
	cfg, rep, err := config.Load(config.LoadOpts{Cwd: dir, Root: root, Home: home, UntrustedProject: !trustProject})
	if err != nil {
		return nil, err
	}
	s := &Session{cfg: cfg, cfgRep: rep, opts: Options{Root: root, TrustProject: trustProject}}
	servers, issues := s.mcpServers()
	if len(names) > 0 {
		chosen := map[string]mcp.ServerConfig{}
		for _, n := range names {
			c, ok := servers[n]
			if !ok {
				return nil, fmt.Errorf("no MCP server %q here (see: sleipnir mcp list)", n)
			}
			chosen[n] = c
		}
		servers = chosen
	}
	res := &MCPTestResult{Issues: issues}
	if len(servers) == 0 {
		return res, nil
	}
	ap := openApprovals(filepath.Join(stateRoot(home), "mcp-approvals.json"))
	byFP := map[string]string{}
	for n, c := range servers {
		byFP[c.Fingerprint()] = n
	}
	var mu sync.Mutex
	mgr := mcp.NewManager(mcp.Options{
		Servers: servers, Env: mcpEnv(), Cwd: dir,
		Roots: []mcp.Root{{Path: root, Name: filepath.Base(root)}},
		Approve: func(c mcp.ServerConfig) bool {
			if ap.has(root, c.Fingerprint()) {
				return true
			}
			mu.Lock()
			res.Refused = append(res.Refused, byFP[c.Fingerprint()])
			mu.Unlock()
			return false
		},
		ClientName: "sleipnir", ClientVersion: Version,
	})
	defer mgr.Close()
	start := time.Now()
	sctx, cancel := context.WithTimeout(ctx, mcpStartup)
	defer cancel()
	_ = mgr.Start(sctx) // a server that failed is in Status with its error
	res.Elapsed = time.Since(start)
	res.Servers = mgr.Status()
	res.Tools = snapshotToolNames(mgr.Snapshot())
	sort.Strings(res.Refused)
	return res, nil
}

// maxMCPJSON bounds a project's .mcp.json: a file of tool server entries is a few KB.
const maxMCPJSON = 1 << 20

// readSmallRegular reads path when it is a regular file (not a link, a FIFO or a device) of at most max bytes.
func readSmallRegular(path string, max int64) ([]byte, error) {
	fi, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular file", path)
	}
	f, err := os.OpenFile(path, readFlags, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	// the file opened is the one looked at: a link put in its place meanwhile is followed by the open, and caught here
	if st, err := f.Stat(); err != nil || !st.Mode().IsRegular() || !os.SameFile(fi, st) {
		return nil, fmt.Errorf("%s is not a regular file", path)
	}
	b, err := io.ReadAll(io.LimitReader(f, max+1))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > max {
		return nil, fmt.Errorf("%s is larger than %d bytes", path, max)
	}
	return b, nil
}
