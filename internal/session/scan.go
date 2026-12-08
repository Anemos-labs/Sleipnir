package session

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/anemos-labs/sleipnir/internal/gitx"
	"github.com/anemos-labs/sleipnir/internal/goal"
	"github.com/anemos-labs/sleipnir/internal/plugin"
	"github.com/anemos-labs/sleipnir/internal/sandbox"
	"github.com/anemos-labs/sleipnir/internal/scan"
	"github.com/anemos-labs/sleipnir/internal/tools"
	"github.com/anemos-labs/sleipnir/internal/web/wire"
)

// scanState is the session's deep scans: the store, the repository they read, and a reader of each scanned commit.
type scanState struct {
	store *scan.Store
	mu    sync.Mutex
	repo  *gitx.Repo
	code  map[string]scan.Code
}

// ScanStore is the session's deep scans (nil when the scan plugin is off).
func (s *Session) ScanStore() *scan.Store {
	if s.scan == nil {
		return nil
	}
	return s.scan.store
}

// newScanTool makes the scan tool: its store rewrites the report after every change, and its prover runs reproducers in the
// session's sandbox when there is one. Without a sandbox the tool is the same (the tool list never depends on the session)
// and refuses to prove.
func (s *Session) newScanTool() *scan.Tool {
	if s.scan == nil {
		st := scan.NewStore(s.opts.Root)
		root := s.opts.Root
		st.OnChange = func(r *scan.Run) {
			if err := scan.WriteReport(root, r); err != nil {
				s.notice("", "scan report: "+err.Error())
			}
		}
		s.scan = &scanState{store: st, code: map[string]scan.Code{}}
	}
	t := scan.NewTool(s.scan.store, s.scanCode)
	t.Held = s.holdsClaim
	if s.box != nil {
		if repo, err := s.scanRepo(); err == nil {
			t.Prover = &scan.Prover{Repo: repo, Run: s.runProof, Network: s.box.Spec.Network}
		}
	}
	return t
}

// holdsClaim reports whether holder keeps caller off what it claimed in a ledger: while it works, unless caller works for it. A child
// that ended its turn with the claim open would keep everyone off for good.
func (s *Session) holdsClaim(holder, caller string) bool {
	if s.Tree == nil {
		return true
	}
	for p := s.Tree.ParentOf(caller); p != ""; p = s.Tree.ParentOf(p) {
		if p == holder {
			return false
		}
	}
	return holder == RootAgent || s.Tree.Busy(holder)
}

// scanRepo is the project's repository, opened once.
func (s *Session) scanRepo() (*gitx.Repo, error) {
	s.scan.mu.Lock()
	defer s.scan.mu.Unlock()
	if s.scan.repo != nil {
		return s.scan.repo, nil
	}
	repo, err := gitx.Open(s.opts.Root, gitx.WithMaxOutput(256<<20), gitx.WithTimeout(5*time.Minute))
	if err != nil {
		return nil, fmt.Errorf("a deep scan reads a git repository, and %s is not one: %w", s.opts.Root, err)
	}
	s.scan.repo = repo
	return repo, nil
}

// scanCode reads the files of a scanned commit.
func (s *Session) scanCode(commit string) scan.Code {
	repo, err := s.scanRepo()
	if err != nil {
		return failCode{err}
	}
	s.scan.mu.Lock()
	defer s.scan.mu.Unlock()
	if c, ok := s.scan.code[commit]; ok {
		return c
	}
	c := scan.CodeAt(repo, commit)
	s.scan.code[commit] = c
	return c
}

// proofKeep is how much of a proof's output the host keeps from each end: the container's memory limit bounds the program,
// not the stream it writes, and a proof's markers are read at its start (ready) and its end (reproduced).
const proofKeep = 4 << 20

// headTail keeps the first and the last proofKeep bytes written to it. The tail is let grow to twice that before it is cut,
// so a stream of small writes is not copied once per write.
type headTail struct {
	mu         sync.Mutex
	head, tail []byte
	total      int64
}

func (w *headTail) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	n := len(p)
	w.total += int64(n)
	if room := proofKeep - len(w.head); room > 0 {
		k := min(room, len(p))
		w.head, p = append(w.head, p[:k]...), p[k:]
	}
	w.tail = append(w.tail, p...)
	if len(w.tail) > 2*proofKeep {
		w.tail = append(w.tail[:0], w.tail[len(w.tail)-proofKeep:]...)
	}
	return n, nil
}

func (w *headTail) bytes() []byte {
	w.mu.Lock()
	defer w.mu.Unlock()
	tail := w.tail
	if len(tail) > proofKeep {
		tail = tail[len(tail)-proofKeep:]
	}
	out := append([]byte(nil), w.head...)
	if dropped := w.total - int64(len(w.head)+len(tail)); dropped > 0 {
		out = fmt.Appendf(out, "\n[%d bytes of output not kept]\n", dropped)
	}
	return append(out, tail...)
}

type failCode struct{ err error }

func (f failCode) Read(context.Context, string) ([]byte, error) { return nil, f.err }

// runProof runs a reproducer's argv from dir, the disposable copy of the code the prover made, in a container of its own: one of
// the session's sandbox (its image, or the one for the project's language, and its network setting) that mounts dir and nothing
// else. The session's container mounts the person's checkout read-write, and a proof sent into it could change the project's
// files whatever the agent that sent it may do; the copy is removed after the run, and the container with it.
func (s *Session) runProof(ctx context.Context, dir string, argv []string, timeout time.Duration) ([]byte, int, error) {
	if s.box == nil || len(s.opts.ShellWrap) == 0 {
		return nil, 0, errors.New("this session has no sandbox")
	}
	box, err := startProofBox(ctx, s.opts.Sandbox, dir, sandbox.DefaultLimits)
	if err != nil {
		return nil, 0, fmt.Errorf("could not start a container for the reproducer: %w", err)
	}
	defer func() { _ = box.Close() }()
	// the helper is the session's private copy (helperOutside), which lies outside the session's mounts and so outside dir
	return runWrapped(ctx, box.Wrap(s.opts.ShellWrap[0]), dir, argv, timeout)
}

// startProofBox starts a reproducer's container; a variable so that tests run without docker.
var startProofBox = func(ctx context.Context, spec sandbox.Spec, dir string, lim sandbox.Limits) (*sandbox.Box, error) {
	return sandbox.Start(ctx, spec, []string{dir}, dir, lim)
}

// runWrapped runs argv from dir through wrap, the exec helper of a container, as the shell tool runs its commands: with only the
// formatting variables crossing over.
func runWrapped(ctx context.Context, wrap []string, dir string, argv []string, timeout time.Duration) ([]byte, int, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	args := append(append([]string(nil), wrap[1:]...), argv...)
	cmd := exec.CommandContext(ctx, wrap[0], args...)
	cmd.Dir = dir
	// The helper stops the proof inside the container on SIGTERM; SIGKILL (the default) would leave it running there. WaitDelay
	// kills the helper if it has not finished by then.
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
	cmd.WaitDelay = 5 * time.Second
	var w headTail
	cmd.Stdout, cmd.Stderr = &w, &w
	err := cmd.Run()
	out := w.bytes()
	if ctx.Err() == context.DeadlineExceeded {
		return out, -1, nil
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return out, ee.ExitCode(), nil
	}
	return out, 0, err
}

// scanUsage is the line /scan answers a wrong call with.
const scanUsage = "usage: /scan [survey|standard|deep] [DIR] starts a deep scan of the repository (or of DIR in it) at HEAD; /scan lists the scans; /scan status|report [SCAN]; /scan rerun [SCAN] scans the same code again at HEAD; /scan compare [SCAN] [SINCE] says what is new, fixed and unchanged"

// ScanCommand runs /scan: it lists scans, reports on one, writes its report, or starts one. A start answers with the goal the
// host sets; every other use answers with text only.
func (s *Session) ScanCommand(ctx context.Context, arg string) (goalText, out string) {
	if s.scan == nil {
		return "", "/scan needs the scan plugin: /plugins enable scan, then restart the session"
	}
	f := strings.Fields(arg)
	if len(f) == 0 || f[0] == "list" {
		return "", s.scanList()
	}
	switch f[0] {
	case "status", "report":
		slug := ""
		if len(f) > 1 {
			slug = f[1]
		}
		r, err := s.scan.store.Snapshot(slug)
		if err != nil {
			return "", err.Error()
		}
		if f[0] == "status" {
			return "", tools.SanitizeForTerminal(scan.StatusText(r))
		}
		if err := scan.WriteReport(s.opts.Root, r); err != nil {
			return "", "report: " + err.Error()
		}
		return "", "the report of " + r.Slug + ": " + filepath.Join(scan.RunDir(s.opts.Root, r.Slug), scan.ReportFile)
	case "compare":
		if len(f) > 3 {
			return "", scanUsage
		}
		slug, since := "", ""
		if len(f) > 1 {
			slug = f[1]
		}
		if len(f) > 2 {
			since = f[2]
		}
		c, err := s.ScanCompare(slug, since)
		if err != nil {
			return "", err.Error()
		}
		return "", tools.SanitizeForTerminal(strings.TrimRight(scan.CompareText(c), "\n"))
	case "rerun":
		if len(f) > 2 {
			return "", scanUsage
		}
		slug := ""
		if len(f) > 1 {
			slug = f[1]
		}
		g, err := s.RerunScan(ctx, slug, false)
		if err != nil {
			return "", "scan not started: " + err.Error()
		}
		return g, ""
	}
	depth := scan.DefaultDepth
	if _, ok := scan.DepthByID(f[0]); ok {
		depth, f = f[0], f[1:]
	}
	if len(f) > 1 {
		return "", scanUsage
	}
	focus := ""
	if len(f) == 1 {
		focus = f[0]
	}
	g, err := s.StartScan(ctx, depth, focus)
	if err != nil {
		return "", "scan not started: " + err.Error()
	}
	return g, ""
}

// StartScan takes the inventory of the repository at HEAD (below focus, a directory of it, when set), creates the scan, writes
// its brief and first report, and returns the goal that drives it.
func (s *Session) StartScan(ctx context.Context, depth, focus string) (string, error) {
	if s.scan == nil {
		return "", errors.New("the scan plugin is off: /plugins enable scan")
	}
	if !s.pluginOn(plugin.Goal) {
		return "", errors.New("a scan is driven as a goal, and the goal plugin is off: /plugins enable goal")
	}
	if err := s.ensureGroup("deep"); err != nil {
		return "", fmt.Errorf("a scan is driven by the scan tool, which loads on demand: %w", err)
	}
	if focus != "" {
		abs := focus
		if !filepath.IsAbs(abs) {
			abs = filepath.Join(s.opts.Cwd, abs)
		}
		rel, err := filepath.Rel(s.opts.Root, filepath.Clean(abs))
		if err != nil || !filepath.IsLocal(rel) {
			return "", fmt.Errorf("%s is not a directory of the project", focus)
		}
		focus = filepath.ToSlash(rel)
	}
	repo, err := s.scanRepo()
	if err != nil {
		return "", err
	}
	r, err := scan.Start(ctx, s.scan.store, repo, depth, focus)
	if err != nil {
		return "", err
	}
	if s.box == nil && r.DepthInfo().ProveFrom != "" {
		s.notice("", fmt.Sprintf("scan %s: this session has no sandbox, so no lead can be reproduced and findings from %s up stay unproven; start the session with --sandbox docker to prove them", r.Slug, r.DepthInfo().ProveFrom))
	}
	return scan.Objective(r, s.scanBriefSpec(r)), nil
}

// RerunScan creates a new scan of what the scan slug (the newest one when empty) scanned, at HEAD now, and returns the goal that
// drives it. With pull, the checked-out branch is first fast-forwarded from its upstream (scan.Pull), so that a repository cloned
// for a scan is scanned as it is now.
func (s *Session) RerunScan(ctx context.Context, slug string, pull bool) (string, error) {
	if s.scan == nil {
		return "", errors.New("the scan plugin is off: /plugins enable scan")
	}
	if !s.pluginOn(plugin.Goal) {
		return "", errors.New("a scan is driven as a goal, and the goal plugin is off: /plugins enable goal")
	}
	if err := s.ensureGroup("deep"); err != nil {
		return "", fmt.Errorf("a scan is driven by the scan tool, which loads on demand: %w", err)
	}
	prev, err := s.scanOrNewest(slug)
	if err != nil {
		return "", err
	}
	if pull {
		if _, err := scan.Pull(ctx, s.opts.Root); err != nil {
			return "", fmt.Errorf("the repository was not updated, so the scan was not rerun: %w", err)
		}
	}
	repo, err := s.scanRepo()
	if err != nil {
		return "", err
	}
	r, err := scan.Rerun(ctx, s.scan.store, repo, prev)
	if err != nil {
		return "", err
	}
	if r.Commit == prev.Commit {
		s.notice("", fmt.Sprintf("scan %s reruns %s at the same commit %s: the comparison shows what this run finds that the last one did not", r.Slug, prev.Slug, r.Commit[:min(len(r.Commit), 12)]))
	}
	return scan.Objective(r, s.scanBriefSpec(r)), nil
}

// scanOrNewest is the scan slug names, or the project's newest scan when slug is empty.
func (s *Session) scanOrNewest(slug string) (*scan.Run, error) {
	if slug != "" {
		return s.scanRun(slug)
	}
	runs := scan.List(s.opts.Root)
	if len(runs) == 0 {
		return nil, errors.New("no scans in this project: /scan starts one")
	}
	return runs[0], nil
}

// ScanCompare compares the scan slug (the newest one when empty) with the scan since, or with its baseline (the scan it reruns,
// else the newest earlier scan of the same code) when since is empty.
func (s *Session) ScanCompare(slug, since string) (scan.Comparison, error) {
	if s.scan == nil {
		return scan.Comparison{}, errors.New("the scan plugin is off: /plugins enable scan")
	}
	cur, err := s.scanOrNewest(slug)
	if err != nil {
		return scan.Comparison{}, err
	}
	if since != "" && !scan.ValidSlug(since) {
		return scan.Comparison{}, fmt.Errorf("%q is not a scan", since)
	}
	return scan.CompareWith(s.opts.Root, cur.Slug, since)
}

// scanBriefSpec is the scan's brief as its goal names it (see briefSpec).
func (s *Session) scanBriefSpec(r *scan.Run) string {
	abs := filepath.Join(s.opts.Root, filepath.FromSlash(scan.BriefPath(r.Slug)))
	if rel, err := filepath.Rel(s.opts.Cwd, abs); err == nil && !strings.HasPrefix(rel, "..") {
		return filepath.ToSlash(rel)
	}
	return filepath.ToSlash(abs)
}

// scanList lists the project's scans with their phase and numbers.
func (s *Session) scanList() string {
	runs := scan.List(s.opts.Root)
	if len(runs) == 0 {
		return "no scans in this project. " + scanUsage
	}
	var b strings.Builder
	for _, r := range runs {
		rep := scan.Check(r)
		c := rep.Counts
		fmt.Fprintf(&b, "%-36s %-8s %-7s %5d files %4d/%-4d mapped %4d/%-4d hunted %3d leads %3d confirmed\n", r.Slug, r.Depth, rep.Phase, c.Files,
			c.Mapped, c.Shards, c.Hunted, c.Shards, c.Leads, c.Confirmed)
	}
	b.WriteString("/scan status SCAN shows one; the report is .sleipnir/scan/SCAN/REPORT.md")
	return b.String()
}

// ScanRuns are the project's scans with their numbers, for the Deep scan view.
func (s *Session) ScanRuns() []wire.ScanRun {
	out := []wire.ScanRun{}
	if s.scan == nil {
		return out
	}
	active := s.scan.store.Active()
	for _, r := range scan.List(s.opts.Root) {
		rep := scan.Check(r)
		c := rep.Counts
		workers := 0
		if r.Slug == active && rep.Phase != scan.PhaseDone {
			workers = s.runningChildren()
		}
		out = append(out, wire.ScanRun{Slug: r.Slug, Commit: r.Commit, Depth: r.Depth, Focus: r.Focus, Phase: rep.Phase, Created: r.Created,
			Wanted: r.Wanted(), Workers: workers, Problems: rep.Blocking(), Files: c.Files, Funcs: c.Funcs, Lines: c.Lines, Shards: c.Shards, Mapped: c.Mapped,
			Hunted: c.Hunted, Seams: c.Seams, SeamsDue: c.SeamsDue, SeamsChecked: c.SeamsChecked, Points: c.Points, Edges: c.Edges, Leads: c.Leads, Open: c.Open, Confirmed: c.Confirmed, Unproven: c.Unproven,
			Rejected: c.Rejected, BySeverity: c.BySeverity, Active: r.Slug == active, Previous: r.Previous, Review: r.IsReview()})
	}
	return out
}

// ScanDepths are the depths a scan can have, for the forms that start one.
func ScanDepths() []wire.ScanDepth {
	out := make([]wire.ScanDepth, 0, len(scan.Depths))
	for _, d := range scan.Depths {
		out = append(out, wire.ScanDepth{ID: d.ID, Title: d.Title, About: d.Summary, ShardFuncs: d.ShardFuncs, ShardLines: d.ShardLines,
			Verifiers: d.Verifiers, Defender: d.Defender, ProveFrom: d.ProveFrom})
	}
	return out
}

// maxScanProblems is the most of a scan's open problems ScanDetail lists.
const maxScanProblems = 40

// scanRun is a scan of the project by name, for the view's calls.
func (s *Session) scanRun(slug string) (*scan.Run, error) {
	if s.scan == nil {
		return nil, errors.New("the scan plugin is off: /plugins enable scan")
	}
	if !scan.ValidSlug(slug) {
		return nil, fmt.Errorf("%q is not a scan", slug)
	}
	return s.scan.store.Snapshot(slug)
}

// ScanDetail is one scan as the Deep scan view shows it: what it still needs, its report (the summary, the headline, the
// findings with their traces, verdicts and reproductions), the lead intake, its shards with their maps, the attack surface and
// the edges.
func (s *Session) ScanDetail(slug string) (map[string]any, error) {
	r, err := s.scanRun(slug)
	if err != nil {
		return nil, err
	}
	rep := scan.Check(r)
	problems := rep.Problems
	if len(problems) > maxScanProblems {
		problems = problems[:maxScanProblems]
	}
	type shard struct {
		ID         string `json:"id"`
		Files      int    `json:"files"`
		First      string `json:"first"`
		Funcs      int    `json:"funcs"`
		Lines      int    `json:"lines"`
		Complexity int    `json:"complexity"`
		Claimed    string `json:"claimed,omitempty"`
		Map        string `json:"map,omitempty"`
		MappedBy   string `json:"mappedBy,omitempty"`
		Hunt       string `json:"hunt,omitempty"`
		HuntedBy   string `json:"huntedBy,omitempty"`
	}
	shards := make([]shard, 0, len(r.Shards))
	for _, sh := range r.Shards {
		x := shard{ID: sh.ID, Files: len(sh.Files), Funcs: sh.Funcs, Lines: sh.Lines, Complexity: sh.Complexity, Claimed: sh.Claimed,
			Map: sh.Mapped, MappedBy: sh.MappedBy, Hunt: sh.Hunted, HuntedBy: sh.HuntedBy}
		if len(sh.Files) > 0 {
			x.First = sh.Files[0]
		}
		shards = append(shards, x)
	}
	d := r.DepthInfo()
	findings := scan.Findings(r)
	sum := scan.Summarize(findings)
	workers := 0
	if r.Slug == s.scan.store.Active() && rep.Phase != scan.PhaseDone {
		workers = s.runningChildren()
	}
	return map[string]any{"slug": r.Slug, "commit": r.Commit, "depth": r.Depth, "focus": r.Focus, "created": r.Created, "wanted": r.Wanted(), "workers": workers,
		"verifiers": d.Verifiers, "defender": d.Defender, "proveFrom": d.ProveFrom, "sandbox": s.box != nil,
		"phase": rep.Phase, "counts": rep.Counts, "problems": problems, "moreProblems": len(rep.Problems) - len(problems),
		"findings": findings, "summary": sum, "headline": sum.Headline(rep.Phase == scan.PhaseDone), "intake": r.Intake(), "shards": shards, "points": r.Points, "edges": scan.MapDoc(r)["edges"],
		"reportDir": scan.RunDir(s.opts.Root, r.Slug), "previous": r.Previous, "base": r.Base}, nil
}

// ScanIssue writes a finding up as an issue for the project's tracker; the person reads and edits it before it is opened.
func (s *Session) ScanIssue(slug, lead string) (title, body string, err error) {
	r, err := s.scanRun(slug)
	if err != nil {
		return "", "", err
	}
	return scan.Issue(r, r.Lead(lead))
}

// maxIssueBody is the longest issue body OpenScanIssue sends (GitHub takes 65536 characters).
const maxIssueBody = 60000

// repoNameRE is a GitHub repository written owner/name.
var repoNameRE = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$`)

// ScanIssueTarget is the GitHub repository gh would open an issue on for the project (owner/name, from its remote) and whether
// it is public, so that the person sees where a finding goes before it goes: for another's project a public issue discloses an
// unfixed hole. It is "" when gh is missing or names none.
func (s *Session) ScanIssueTarget(ctx context.Context) (repo string, public bool) {
	if _, err := exec.LookPath("gh"); err != nil {
		return "", false
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "gh", "repo", "view", "--json", "nameWithOwner,visibility")
	cmd.Dir = s.opts.Root
	out, err := cmd.Output()
	if err != nil {
		return "", false
	}
	var v struct{ NameWithOwner, Visibility string }
	if json.Unmarshal(out, &v) != nil || !repoNameRE.MatchString(v.NameWithOwner) {
		return "", false
	}
	return v.NameWithOwner, strings.EqualFold(v.Visibility, "public")
}

// OpenScanIssue opens the issue the person approved on repo (owner/name: the repository the draft named), with gh on this
// machine and its own login, and returns its address. An empty repo leaves gh to take the project's remote.
func (s *Session) OpenScanIssue(ctx context.Context, title, body, repo string) (string, error) {
	title = strings.TrimSpace(title)
	if title == "" || strings.TrimSpace(body) == "" {
		return "", errors.New("an issue needs a title and a body")
	}
	if len(title) > 256 || len(body) > maxIssueBody {
		return "", errors.New("the issue is too long for GitHub")
	}
	if _, err := exec.LookPath("gh"); err != nil {
		return "", errors.New("opening an issue needs the GitHub CLI (gh) on this machine, logged in: copy the issue instead")
	}
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	args := []string{"issue", "create", "--title", title, "--body-file", "-"}
	if repo = strings.TrimSpace(repo); repo != "" {
		if !repoNameRE.MatchString(repo) {
			return "", errors.New("the repository is written owner/name")
		}
		args = append(args, "--repo", repo)
	}
	cmd := exec.CommandContext(ctx, "gh", args...)
	cmd.Dir = s.opts.Root
	cmd.Stdin = strings.NewReader(body)
	out, err := cmd.CombinedOutput()
	text := strings.TrimSpace(string(out))
	if err != nil {
		if len(text) > 400 {
			text = text[:400]
		}
		return "", fmt.Errorf("gh issue create: %s", tools.SanitizeForTerminal(text))
	}
	lines := strings.Split(text, "\n")
	return strings.TrimSpace(lines[len(lines)-1]), nil
}

// ScanFix is the goal that has the agent fix a finding.
func (s *Session) ScanFix(slug, lead string) (string, error) {
	if !s.pluginOn(plugin.Goal) {
		return "", errors.New("a fix is driven as a goal, and the goal plugin is off: /plugins enable goal")
	}
	r, err := s.scanRun(slug)
	if err != nil {
		return "", err
	}
	return scan.FixObjective(r, r.Lead(lead))
}

// ScanExport renders a scan's report in one format from its ledger: json (findings.json), csv, html (the page that prints to
// PDF), md (REPORT.md) or sarif.
func (s *Session) ScanExport(slug, format string) (data []byte, name string, err error) {
	r, err := s.scanRun(slug)
	if err != nil {
		return nil, "", err
	}
	switch format {
	case "json":
		data, err = json.MarshalIndent(scan.FindingsDoc(r), "", " ")
	case "sarif":
		data, err = json.MarshalIndent(scan.SARIF(r), "", " ")
	case "csv":
		data = scan.CSV(r)
	case "html":
		data = []byte(scan.HTML(r))
	case "md":
		data = []byte(scan.Markdown(r))
	default:
		return nil, "", fmt.Errorf("unknown format %q", format)
	}
	return data, r.Slug, err
}

// maxScanLeft is how many of a scan's problems a verdict judged from its ledger names as left.
const maxScanLeft = 8

// scanJudgment is the verdict of a goal that drives a deep scan, judged from the scan's ledger rather than by a model: the brief's
// milestones are all the ledger's own measures, so the ledger is the evidence, and a model reading it can only add doubt that
// keeps the agents working past the end. The goal is met when the ledger says done; when only the report is missing, the harness
// writes it, as the report action would. Otherwise the verdict is continue, with the ledger's problems as what is left and its
// version in the reason, so that a turn that changes nothing in the ledger counts as no progress. ok is false when g does not
// drive a scan of this session.
func (s *Session) scanJudgment(g *goal.State) (v goal.Verdict, ok bool) {
	slug := scan.ObjectiveSlug(g.Objective)
	if slug == "" || s.scan == nil {
		return goal.Verdict{}, false
	}
	r, err := s.scan.store.Snapshot(slug)
	if err != nil {
		return goal.Verdict{}, false
	}
	rep := scan.Check(r)
	if rep.Phase == scan.PhaseReport {
		if r, err = s.scan.store.Report(slug); err != nil {
			return goal.Verdict{Kind: goal.Continue, Reason: "the scan's report could not be written: " + err.Error()}, true
		}
		rep = scan.Check(r)
	}
	c := rep.Counts
	if rep.Phase == scan.PhaseDone {
		v = goal.Verdict{Kind: goal.Done, Left: []string{}, Reason: fmt.Sprintf("the scan's ledger is done: %d of %d shards mapped and hunted, %d leads ruled on (%d confirmed, %d unproven, %d disputed, %d rejected, %d deferred), the report written",
			c.Hunted, c.Shards, c.Leads-c.Open, c.Confirmed, c.Unproven, c.Disputed, c.Rejected, c.Deferred)}
		for _, m := range g.Milestones {
			v.Milestones = append(v.Milestones, goal.MilestoneVerdict{ID: m.ID, Met: true, Evidence: "scan status: done (ledger version " + fmt.Sprint(r.Version) + ")"})
		}
		return g.Reconcile(v), true
	}
	v = goal.Verdict{Kind: goal.Continue, Reason: fmt.Sprintf("the scan is in its %s phase with %d %s left (ledger version %d)", rep.Phase, rep.Blocking(), pluralS(rep.Blocking(), "problem", "problems"), r.Version)}
	for i, p := range rep.Problems {
		if i == maxScanLeft {
			v.Left = append(v.Left, fmt.Sprintf("and %d more: scan check lists them", len(rep.Problems)-i))
			break
		}
		v.Left = append(v.Left, p.Text)
	}
	return v, true
}
