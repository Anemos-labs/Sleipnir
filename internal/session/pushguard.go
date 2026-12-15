package session

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/anemos-labs/sleipnir/internal/gitguard"
	"github.com/anemos-labs/sleipnir/internal/gitx"
	"github.com/anemos-labs/sleipnir/internal/perm"
	"github.com/anemos-labs/sleipnir/internal/privtext"
)

// checkPush is asked by the pre-push hook of the session's commands about every push, whatever started it: it returns why the push is
// refused, or "". A push to a repository on this machine publishes nothing. Elsewhere the local mode refuses it, the fork mode wants
// the person's own account, and what it sends must hold no private text.
func (s *Session) checkPush(ctx context.Context, p gitguard.Push) string {
	if !perm.RemoteURL(p.URL) {
		return ""
	}
	if s.opts.Git == perm.GitLocal {
		return perm.ModeRefusal(perm.GitLocal, "a push to "+p.Remote)
	}
	ctx, cancel := context.WithTimeout(ctx, guardTimeout)
	defer cancel()
	repo, err := gitx.Open(p.Dir, gitx.WithTimeout(guardTimeout))
	if err != nil {
		return "publish guard: the repository cannot be read, so what the push sends is not known"
	}
	if s.opts.Git == perm.GitFork {
		owner, mine := remoteOwner(p.URL), s.accounts(ctx, repo)
		if !slices.ContainsFunc(mine, func(a string) bool { return strings.EqualFold(a, owner) }) {
			if len(mine) == 0 {
				return "git mode is fork: the person's account is not known, so no remote is known to be their fork. They can log in with gh auth login, or set git config --global github.user"
			}
			return fmt.Sprintf("git mode is fork: only a fork of %s may be pushed to, and this remote belongs to %s. Push to the fork, or leave it to the person", strings.Join(mine, " or "), owner)
		}
	}
	c := &pushCheck{repo: repo, set: s.privateSet(ctx, repo), ignored: ignoredTracked(ctx, repo)}
	if why := c.run(ctx, p); why != "" {
		return "publish guard: " + why
	}
	return ""
}

// gitRemote is a remote of a repository.
type gitRemote struct{ name, url string }

// remotes are the repository's remotes on other machines.
func remotes(ctx context.Context, repo *gitx.Repo) []gitRemote {
	lines, _ := repo.ConfigValues(ctx, false, `^remote\..*\.url$`)
	var out []gitRemote
	for _, ln := range lines {
		k, u, _ := strings.Cut(ln, " ")
		if perm.RemoteURL(u) {
			out = append(out, gitRemote{strings.TrimSuffix(strings.TrimPrefix(k, "remote."), ".url"), u})
		}
	}
	return out
}

// remoteOwner is the account a remote's address names: the first part of its path, read as the transport will send it (escapes
// decoded, "." and ".." resolved), so that https://host/me/../them/r names them.
func remoteOwner(addr string) string {
	_, rest, ok := strings.Cut(addr, "://")
	if ok {
		_, rest, _ = strings.Cut(rest, "/")
	} else {
		_, rest, _ = strings.Cut(addr, ":")
	}
	rest, _, _ = strings.Cut(rest, "?")
	if p, err := url.PathUnescape(rest); err == nil {
		rest = p
	}
	rest = strings.ReplaceAll(rest, "\\", "/")
	owner, _, _ := strings.Cut(strings.TrimLeft(path.Clean("/"+rest), "/"), "/")
	return owner
}

var ghUserRE = regexp.MustCompile(`(?m)^\s+user:\s*"?([\w-]+)`)

// accounts are the person's accounts on code hosts: those gh is logged in with, and github.user of their own git configuration.
func (s *Session) accounts(ctx context.Context, repo *gitx.Repo) []string {
	var out []string
	dir := os.Getenv("GH_CONFIG_DIR")
	if dir == "" {
		dir = filepath.Join(firstNonEmpty(os.Getenv("XDG_CONFIG_HOME"), filepath.Join(s.opts.Home, ".config")), "gh")
		if app := os.Getenv("AppData"); app != "" {
			dir = filepath.Join(app, "GitHub CLI")
		}
	}
	if b, err := readBounded(filepath.Join(dir, "hosts.yml"), guardMaxFile); err == nil {
		for _, m := range ghUserRE.FindAllStringSubmatch(string(b), -1) {
			out = append(out, m[1])
		}
	}
	lines, _ := repo.ConfigValues(ctx, true, `^github\.user$`)
	for _, ln := range lines {
		_, u, _ := strings.Cut(ln, " ")
		out = append(out, u)
	}
	return out
}

// pushCheck reads the commits a push would publish: those no remote on another machine has.
type pushCheck struct {
	repo    *gitx.Repo
	set     *privtext.Set
	ignored map[string]bool
	public  []string // refs of what is public already

	sha, file string
	added     bool            // file is new
	text      strings.Builder // the message, or the lines added to file, not yet checked
	why       string
}

const noOID = "0000000"

// run checks the refs of a push and returns why it is refused, or "". A push that cannot be read to its end is refused.
func (c *pushCheck) run(ctx context.Context, p gitguard.Push) string {
	args := []string{"--no-color", "--no-ext-diff", "--no-textconv", "--unified=0", "-p", "--cc", "--format=commit %H%n%w(0,1,1)%B"}
	var srcs, not []string
	for _, r := range p.Refs {
		if strings.HasPrefix(r.LocalOID, noOID) {
			continue // a deletion
		}
		if h, ok := c.set.Find(r.Remote, false); ok {
			return fmt.Sprintf("the name %s holds %s; rename the branch to say what the change does", filepath.Base(r.Remote), h.Describe())
		}
		if why := c.tag(ctx, r); why != "" {
			return why
		}
		srcs = append(srcs, r.LocalOID)
		if !strings.HasPrefix(r.RemoteOID, noOID) && c.known(ctx, r.RemoteOID) {
			not = append(not, r.RemoteOID)
		}
	}
	if len(srcs) == 0 {
		return ""
	}
	c.public = slices.Clone(not)
	for _, r := range remotes(ctx, c.repo) {
		not = append(not, "--remotes="+r.name)
		if head := "refs/remotes/" + r.name + "/HEAD"; c.known(ctx, head) {
			c.public = append(c.public, head)
		}
		res, err := c.repo.Git(ctx, "for-each-ref", "--count=3", "--sort=-committerdate", "--format=%(refname)", "refs/remotes/"+r.name)
		if err == nil {
			c.public = append(c.public, strings.Fields(res.Stdout)...)
		}
	}
	c.public = c.public[:min(len(c.public), 6)]
	args = append(append(append(args, srcs...), "--not"), append(not, "--")...)
	why := c.scan(ctx, args, nil)
	if c.why == "" || p.Heads == nil || ctx.Err() != nil {
		return why
	}
	// A new branch has no old OID, and tracking refs can lag the server.
	// Recheck the entire outgoing range, not just the first offending commit.
	tips := c.repo.KnownCommits(ctx, p.Heads(), len(srcs[0]))
	if len(tips) == 0 {
		return why + ". If this commit is already published, fetch the destination branch and retry before editing history"
	}
	retry := pushCheck{repo: c.repo, set: c.set, ignored: c.ignored, public: slices.Concat(c.public, tips)}
	return retry.scan(ctx, args, tips)
}

// scan checks every commit selected by the revision arguments.
func (c *pushCheck) scan(ctx context.Context, args, exclude []string) string {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	r, w := io.Pipe()
	logged := make(chan error, 1)
	go func() {
		err := c.repo.LogTo(ctx, w, exclude, args...)
		w.CloseWithError(err)
		logged <- err
	}()
	err := c.read(ctx, r)
	r.Close()
	cancel()
	<-logged
	if c.why == "" && err != nil {
		return "not all of what the push sends could be read, so it is refused. Push fewer commits at a time (git push <remote> <older commit>:refs/heads/<branch>), or leave it to the person"
	}
	return c.why
}

// known reports whether the repository has the object.
func (c *pushCheck) known(ctx context.Context, oid string) bool {
	_, err := c.repo.Git(ctx, "cat-file", "-e", oid)
	return err == nil
}

// tag checks the message of an annotated tag, and of a tag it tags.
func (c *pushCheck) tag(ctx context.Context, r gitguard.Ref) string {
	oid := r.LocalOID
	for range 5 {
		res, err := c.repo.Git(ctx, "cat-file", "tag", oid)
		if err != nil {
			return "" // no tag object: a commit, which the log has
		}
		head, msg, _ := strings.Cut(res.Stdout, "\n\n")
		if h, ok := c.set.Find(msg, true); ok {
			return fmt.Sprintf("the message of the tag %s holds %s; write it again in timeless, impersonal words", filepath.Base(r.Remote), h.Describe())
		}
		first, _, _ := strings.Cut(head, "\n")
		oid = strings.TrimPrefix(first, "object ")
	}
	return ""
}

// read goes through git log's output until it ends or something is refused (c.why). Message lines are indented by the format, so a line
// that starts with a letter is always git's own.
func (c *pushCheck) read(ctx context.Context, in io.Reader) error {
	br := bufio.NewReaderSize(in, 64<<10)
	const (
		inMessage = iota
		inHeader
		inHunk
	)
	state, parents, more := inMessage, 1, false // more: the line before was cut by the buffer and added
	for c.why == "" {
		b, part, err := br.ReadLine()
		if err != nil {
			c.flush(ctx, state == inMessage)
			if err == io.EOF {
				return nil
			}
			return err
		}
		ln := string(b)
		if more {
			c.text.WriteString(ln)
			if more = part; !part {
				c.text.WriteByte('\n')
			}
			c.window(ctx)
			continue
		}
		switch {
		case strings.HasPrefix(ln, "commit "):
			c.flush(ctx, state == inMessage)
			c.sha, c.file, state = ln[7:min(len(ln), 17)], "", inMessage
		case strings.HasPrefix(ln, "diff --"):
			c.flush(ctx, state == inMessage)
			c.file, c.added, state = "", false, inHeader
		case state == inMessage:
			c.add(strings.TrimPrefix(ln, " "), part)
			more = part
		case strings.HasPrefix(ln, "@@"):
			parents, state = len(ln)-len(strings.TrimLeft(ln, "@"))-1, inHunk
		case state == inHeader:
			c.header(ln)
		case len(ln) >= parents && strings.Trim(ln[:parents], "+") == "":
			c.add(ln[parents:], part)
			more = part
			c.window(ctx)
		}
		for part && !more && err == nil { // the rest of a line that does not count
			_, part, err = br.ReadLine()
		}
	}
	return nil
}

// add appends a line, or with part the start of one, to the text to check.
func (c *pushCheck) add(ln string, part bool) {
	c.text.WriteString(ln)
	if !part {
		c.text.WriteByte('\n')
	}
}

// header reads the file's name from a line of a diff's header and refuses a file of the harness's records or an ignored one.
func (c *pushCheck) header(ln string) {
	c.added = c.added || strings.HasPrefix(ln, "new file mode")
	name, ok := strings.CutPrefix(ln, "+++ ")
	if !ok {
		if ln, ok = strings.CutPrefix(ln, "Binary files "); !ok {
			return
		}
		_, name, _ = strings.Cut(strings.TrimSuffix(ln, " differ"), " and ")
	}
	name = strings.TrimSuffix(name, "\t") // git ends a name with spaces so
	if u, err := strconv.Unquote(name); err == nil {
		name = u
	}
	if name, ok = strings.CutPrefix(name, "b/"); ok {
		c.file = name
		if c.added {
			c.why = harnessFile(c.sha, name, c.ignored)
		}
	}
}

// window checks the added text once there is enough of it.
func (c *pushCheck) window(ctx context.Context) {
	if c.text.Len() < guardWindow || c.why != "" {
		return
	}
	t := c.text.String()
	c.flush(ctx, false)
	c.text.WriteString(t[len(t)-guardOverlap:])
}

// flush checks the text gathered so far and starts anew.
func (c *pushCheck) flush(ctx context.Context, message bool) {
	t := c.text.String()
	c.text.Reset()
	if c.why != "" || t == "" {
		return
	}
	if message {
		if h, ok := c.set.Find(t, true); ok {
			c.why = fmt.Sprintf("the message of commit %s holds %s; reword it in timeless, impersonal words (git commit --amend, or git rebase -i for an older commit), or keep the work local", c.sha, h.Describe())
		}
		return
	}
	for {
		h, ok := c.set.Find(t, false)
		if !ok {
			return
		}
		for h.At < h.End-1 && t[h.At] == '\n' {
			h.At++
		}
		for h.End > h.At+1 && t[h.End-1] == '\n' {
			h.End--
		}
		from := strings.LastIndexByte(t[:h.At], '\n') + 1
		to := len(t)
		if i := strings.IndexByte(t[h.End:], '\n'); i >= 0 {
			to = h.End + i
		}
		if !c.isPublic(ctx, h, t[from:to]) {
			c.why = fmt.Sprintf("commit %s adds lines to %s that hold %s; rewrite them in timeless, impersonal words and amend the commit, or keep the work local", c.sha, c.file, h.Describe())
			return
		}
		t = t[to:]
	}
}

// isPublic reports whether what was found is public already: each of its lines is in a file a remote has, as when a file is moved, or
// the remote's files name the person.
func (c *pushCheck) isPublic(ctx context.Context, h privtext.Hit, lines string) bool {
	if h.Kind == privtext.KindUser {
		if ok, _ := c.repo.Contains(ctx, c.set.Login(), true, c.public); ok {
			c.set.AllowLogin()
			return true
		}
	}
	for _, ln := range strings.Split(strings.Trim(lines, "\n"), "\n") {
		if ok, err := c.repo.Contains(ctx, strings.TrimSpace(ln), false, c.public); strings.TrimSpace(ln) != "" && (err != nil || !ok) {
			return false
		}
	}
	return true
}
