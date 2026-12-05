package session

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/anemos-labs/sleipnir/internal/gitguard"
	"github.com/anemos-labs/sleipnir/internal/harden"
	"github.com/anemos-labs/sleipnir/internal/perm"
)

// gitLocalPushURL is where the local git mode rewrites push addresses (git's url.<base>.pushInsteadOf): a scheme git has no
// transport for, so a push fails, and its name says why.
const gitLocalPushURL = "sleipnir-git-mode-local-nothing-is-pushed://"

// gitHold is what holds the session's git mode below the permission check, for what the check cannot see: a script or a Makefile
// that runs git push, and an external ACP agent with tools of its own.
type gitHold struct {
	server *gitguard.Server
	env    []string // of every command and external agent
	bin    string   // for the front of PATH: a gh that only reads ("" in the github mode, or with no gh)
}

// hooked reports whether git runs the session's pre-push hook: not in a container or a rollout, which have an environment and files of
// their own and none of the person's logins.
func (s *Session) hooked() bool { return s.box == nil && s.opts.ShellEnv == nil }

// startGitHold makes the session's git hold. Pushes go through a hook that asks the session (checkPush); in the local mode their
// network addresses are rewritten as well, and outside the github mode gh runs with an empty configuration unless it only reads.
func (s *Session) startGitHold(ctx context.Context) error {
	var conf [][2]string
	mode := s.opts.Git
	if s.hooked() {
		conf = inheritedGitConfig(os.Environ()) // the count below replaces the one they were given with
	}
	if mode == perm.GitLocal {
		for _, p := range []string{"https://", "http://", "ssh://", "git://", "git@"} {
			conf = append(conf, [2]string{"url." + gitLocalPushURL + ".pushInsteadOf", p})
		}
	}
	env := []string{GitModeVar + "=" + mode}
	if s.hooked() {
		self, err := os.Executable()
		if err != nil {
			return fmt.Errorf("git mode: %w", err)
		}
		socket := ""
		if s.git.server, err = gitguard.Listen(s.checkPush); err == nil {
			socket = s.git.server.Socket() // with none, the hook gets no answer and every push is refused
		}
		gh, err := exec.LookPath("gh")
		if err != nil {
			gh = ""
		}
		f, err := gitguard.Write(filepath.Join(s.Dir, "git"), self, socket, mode, gh, os.Getenv("GH_CONFIG_DIR"))
		if err != nil {
			return fmt.Errorf("git mode: %w", err)
		}
		conf = append(conf, [2]string{"core.hooksPath", f.Hooks})
		if mode != perm.GitHub {
			env = append(env, "GH_CONFIG_DIR="+f.GHConfig, "GH_TOKEN=", "GITHUB_TOKEN=", "GH_ENTERPRISE_TOKEN=", "GITHUB_ENTERPRISE_TOKEN=")
			if gh != "" {
				s.git.bin = f.Bin
				for _, key := range ghCredentialKeys(ctx, s.opts.Root) {
					conf = append(conf, [2]string{key, f.Credential})
				}
			}
		}
	}
	for i, kv := range conf {
		n := strconv.Itoa(i)
		env = append(env, "GIT_CONFIG_KEY_"+n+"="+kv[0], "GIT_CONFIG_VALUE_"+n+"="+kv[1])
	}
	s.git.env = append(env, "GIT_CONFIG_COUNT="+strconv.Itoa(len(conf)))
	return nil
}

// stop ends the hold. Its files stay: a process that outlives the session then gets no answer and pushes nothing, where a missing hook
// would let its push through.
func (h *gitHold) stop() {
	if h.server != nil {
		h.server.Close()
	}
}

// external is the hold's part of an external agent's environment.
func (h *gitHold) external() []string {
	if h.bin == "" {
		return h.env
	}
	return append(slices.Clone(h.env), "PATH="+h.bin+string(os.PathListSeparator)+os.Getenv("PATH"))
}

// inheritedGitConfig are the settings env gives git with GIT_CONFIG_COUNT. One that the shell tool would withhold as a credential is
// left out: git stops at a count with a setting missing.
func inheritedGitConfig(env []string) [][2]string {
	vars := map[string]string{}
	for _, kv := range env {
		if k, v, _ := strings.Cut(kv, "="); strings.HasPrefix(k, "GIT_CONFIG_") {
			vars[k] = v
		}
	}
	n, _ := strconv.Atoi(vars["GIT_CONFIG_COUNT"])
	var out [][2]string
	for i := range min(n, 1000) {
		k, v := "GIT_CONFIG_KEY_"+strconv.Itoa(i), "GIT_CONFIG_VALUE_"+strconv.Itoa(i)
		if vars[k] != "" && !harden.LooksSecret(v, vars[v]) {
			out = append(out, [2]string{vars[k], vars[v]})
		}
	}
	return out
}

// ghCredentialKeys are the credential.<url>.helper settings that ask gh for a password: with gh's configuration hidden, a helper that
// only answers stands in for it, so that private repositories can still be fetched over https.
func ghCredentialKeys(ctx context.Context, dir string) []string {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", "config", "--get-regexp", `^credential\..*helper$`)
	cmd.Dir = dir
	out, _ := cmd.Output()
	var keys []string
	for _, ln := range strings.Split(string(out), "\n") {
		if k, v, _ := strings.Cut(strings.TrimSpace(ln), " "); strings.Contains(v, "auth git-credential") && !slices.Contains(keys, k) {
			keys = append(keys, k)
		}
	}
	return keys
}

// GitModeVar tells the commands of a session its git mode, so that a Sleipnir one of them starts publishes no more than it may.
const GitModeVar = "SLEIPNIR_GIT_MODE"

// sessionGitMode is the git mode of a session that starts with o: the option, else the configuration's. A session resumed without the
// option keeps the mode it last ran in, bounded by a mode the configuration names. The mode of the session this one was started
// from (GitModeVar) bounds all.
func sessionGitMode(o Options, configured string) (string, error) {
	mode, err := perm.NormalGitMode(firstNonEmpty(o.Git, configured))
	if err != nil {
		return "", err
	}
	if prior := LatestStart(o.Dir).Git; o.Git == "" && o.Resume != "" && prior != "" {
		if configured == "" {
			mode = prior
		} else {
			mode = tighterGitMode(prior, mode) // mode is the configured one here
		}
	}
	return tighterGitMode(mode, os.Getenv(GitModeVar)), nil
}

// tighterGitMode is the one of mode and other that allows less (mode when other names none).
func tighterGitMode(mode, other string) string {
	if i := slices.Index(perm.GitModes, other); i >= 0 && i < slices.Index(perm.GitModes, mode) {
		return other
	}
	return mode
}
