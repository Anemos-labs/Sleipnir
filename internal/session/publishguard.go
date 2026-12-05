package session

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/user"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/anemos-labs/sleipnir/internal/core"
	"github.com/anemos-labs/sleipnir/internal/events"
	"github.com/anemos-labs/sleipnir/internal/gitx"
	"github.com/anemos-labs/sleipnir/internal/kv"
	"github.com/anemos-labs/sleipnir/internal/perm"
	"github.com/anemos-labs/sleipnir/internal/privtext"
)

const (
	// guardMaxFile is the most of a file named as a body (--body-file, -F @file) that is read.
	guardMaxFile = 1 << 20
	// guardTimeout bounds one check; a push that takes longer to read is refused.
	guardTimeout = 2 * time.Minute
	// guardWindow is how much of a file's added text is checked at a time, and guardOverlap what the next part repeats, so that a
	// span on the border is seen.
	guardWindow, guardOverlap = 256 << 10, 1 << 10
)

// harnessStateDirs are the directories, relative to a project, that hold the harness's own records of a project: never
// published.
var harnessStateDirs = []string{".sleipnir/research/", ".sleipnir/scan/"}

// harnessStateFiles are file names the harness used for private notes inside a project.
var harnessStateFiles = []string{"MEMORY.local.md"}

// publishCheck is the session's perm.Config.PublishCheck: what a publishing command sends must be timeless and impersonal. It
// refuses a command whose text (arguments, the files it names as bodies, its heredocs) holds private text (privtext). What a git push
// sends is checked by the hook git runs before it (checkPush); where that hook cannot run, a push is refused.
func (s *Session) publishCheck(p perm.Publish) string {
	if p.Program == "git" {
		if s.hooked() {
			return ""
		}
		return "what a push sends cannot be checked in a sandbox: leave the branch, and the person can push it"
	}
	ctx, cancel := context.WithTimeout(context.Background(), guardTimeout)
	defer cancel()
	dir := s.opts.Root
	if len(p.Dirs) > 0 {
		dir = p.Dirs[0]
	}
	repo, _ := gitx.Open(dir, gitx.WithTimeout(guardTimeout))
	set := s.privateSet(ctx, repo)
	for _, t := range commandTexts(dir, p.Program, p.Args, p.Stdin) {
		if h, ok := set.Find(t.text, true); ok {
			return fmt.Sprintf("%s holds %s; write it again in timeless, impersonal words, or keep the work local. Commits, branches, pull requests, issues and comments never carry the person's messages, names, paths, addresses or session details", t.what, h.Describe())
		}
	}
	return ""
}

// privateSet gathers what is private in this session: the person's messages (the conversation of the agent they talk to, and
// every prompt and goal in the session's log), their home and user name, their addresses other than the git author's, the
// session's and agents' ids.
func (s *Session) privateSet(ctx context.Context, repo *gitx.Repo) *privtext.Set {
	c := privtext.Config{Messages: s.personMessages(), Home: s.opts.Home, SessionIDs: []string{s.ID}}
	if c.Home == "" {
		c.Home, _ = os.UserHomeDir()
	}
	if u, err := user.Current(); err == nil {
		c.User = u.Username
	}
	if c.User == "" || strings.Contains(c.User, `\`) {
		c.User = filepath.Base(c.Home)
	}
	if repo != nil {
		// the person publishes their author name and address, and the account their remotes and their gh login name
		if a, ok, _ := repo.UserIdentity(ctx); ok {
			c.PublicNames = append(c.PublicNames, a.Name)
			mails, _ := repo.ConfigValues(ctx, false, `^user\.email$`)
			for _, m := range mails {
				if _, m, _ = strings.Cut(m, " "); !strings.EqualFold(m, a.Email) {
					c.PrivateEmails = append(c.PrivateEmails, m)
				}
			}
		}
		for _, r := range remotes(ctx, repo) {
			c.PublicNames = append(c.PublicNames, remoteOwner(r.url))
		}
		c.PublicNames = append(c.PublicNames, s.accounts(ctx, repo)...)
	}
	if s.Tree != nil {
		for _, st := range s.Tree.Snapshot() {
			c.AgentIDs = append(c.AgentIDs, st.ID)
		}
	}
	return privtext.New(c)
}

// personMessages are the person's own words in this session: the turns they wrote in the main agent's conversation (a resumed
// or forked one included) and the prompts and goals recorded in the session's log (which also keeps what compaction folded away).
func (s *Session) personMessages() []string {
	var out []string
	if s.Agent != nil && s.Agent.Thread() != nil {
		for _, t := range s.Agent.Thread().Snapshot().Turns {
			if t.Origin != core.OriginUser || t.Role != core.RoleUser {
				continue
			}
			for _, b := range t.Blocks {
				if b.Kind == core.BlockText && !kv.IsTask(b) && b.Text != "" {
					out = append(out, b.Text)
				}
			}
		}
	}
	if s.Log == nil {
		return out
	}
	_ = s.Log.Flush()
	_ = events.Scan(filepath.Join(s.Log.Dir(), "events.jsonl"), func(e events.Event) error {
		switch e.Type {
		case events.TypeUserInput:
			var d struct{ Text, Origin string }
			if json.Unmarshal(e.Data, &d) == nil && (d.Origin == "" || d.Origin == string(core.OriginUser)) && d.Text != "" {
				out = append(out, d.Text)
			}
		case "goal.start":
			var d struct{ Objective string }
			if json.Unmarshal(e.Data, &d) == nil && d.Objective != "" {
				out = append(out, d.Objective)
			}
		}
		return nil
	})
	return out
}

// guardText is one piece of a command's text and what to call it in a refusal.
type guardText struct{ what, text string }

// commandTexts are the texts a publishing command sends: its arguments (the repository it names, which only says where it goes, left
// out), the files it names as a body or field value, and its heredocs.
func commandTexts(dir, prog string, args, stdin []string) []guardText {
	var out []guardText
	var words []string
	for i := 0; i < len(args); i++ {
		switch a := args[i]; {
		case prog == "gh" && (a == "-R" || a == "--repo"):
			i++
		case prog == "gh" && strings.HasPrefix(a, "--repo="):
		default:
			words = append(words, a)
		}
	}
	if len(words) > 0 {
		out = append(out, guardText{"the command's arguments", strings.Join(words, "\n")})
	}
	for _, f := range bodyFiles(prog, args) {
		if f == "-" {
			continue // standard input: the heredoc, below
		}
		if !filepath.IsAbs(f) {
			f = filepath.Join(dir, f)
		}
		if b, err := readBounded(f, guardMaxFile); err == nil {
			out = append(out, guardText{"the file " + filepath.Base(f), string(b)})
		}
	}
	for _, t := range stdin {
		out = append(out, guardText{"the text given on standard input", t})
	}
	return out
}

// bodyFiles are the files a gh command reads as text to send: --body-file, -F and --notes-file of pr, issue and release
// commands, and @file values of gh api's -F/--field and its --input.
func bodyFiles(prog string, args []string) []string {
	if prog != "gh" {
		return nil
	}
	api := slices.Contains(args, "api")
	var out []string
	for i := 0; i < len(args); i++ {
		name, val, has := strings.Cut(args[i], "=")
		if !strings.HasPrefix(name, "-") {
			continue
		}
		next := func() string {
			if has {
				return val
			}
			if i+1 < len(args) {
				i++
				return args[i]
			}
			return ""
		}
		switch {
		case api && (name == "-F" || name == "--field"):
			if _, v, ok := strings.Cut(next(), "="); ok && strings.HasPrefix(v, "@") {
				out = append(out, v[1:])
			}
		case api && name == "--input":
			out = append(out, next())
		case !api && (name == "--body-file" || name == "-F" || name == "--notes-file"):
			out = append(out, next())
		}
	}
	return out
}

// readBounded reads at most max bytes of a regular file.
func readBounded(name string, max int64) ([]byte, error) {
	f, err := os.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if fi, err := f.Stat(); err != nil || !fi.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular file", name)
	}
	return io.ReadAll(io.LimitReader(f, max))
}

// harnessFile refuses a file of the harness's records, or one the project ignores, in an outgoing commit.
func harnessFile(sha, file string, ignored map[string]bool) string {
	for _, d := range harnessStateDirs {
		if strings.HasPrefix(file, d) || strings.Contains(file, "/"+d) {
			return fmt.Sprintf("commit %s adds %s, a record the harness keeps out of the repository (%s); remove it from the commit (git rm --cached, then amend) and keep it local", sha, file, strings.TrimSuffix(d, "/"))
		}
	}
	if slices.Contains(harnessStateFiles, path.Base(file)) {
		return fmt.Sprintf("commit %s adds %s, private notes that stay out of the repository; remove it from the commit (git rm --cached, then amend) and keep it local", sha, file)
	}
	if ignored[file] {
		return fmt.Sprintf("commit %s adds %s, which the project ignores (it was forced in with git add -f); remove it from the commit (git rm --cached, then amend), or change .gitignore if it belongs in the repository", sha, file)
	}
	return ""
}

// ignoredTracked are the tracked files of the repository that its ignore rules exclude: files that were forced in.
func ignoredTracked(ctx context.Context, repo *gitx.Repo) map[string]bool {
	res, err := repo.Git(ctx, "ls-files", "-z", "--cached", "--ignored", "--exclude-standard", "--full-name")
	out := map[string]bool{}
	if err != nil {
		return out
	}
	for _, f := range strings.Split(res.Stdout, "\x00") {
		if f != "" {
			out[f] = true
		}
	}
	return out
}
