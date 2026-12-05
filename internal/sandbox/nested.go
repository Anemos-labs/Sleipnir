package sandbox

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"
)

// The guards (gitGuards) keep the project's own git configuration read-only inside the container, but a repository nested in the
// project is the container's to write: a command there can make one (x/.git), give it a configuration that runs a program
// (core.fsmonitor), and record it as a submodule in the project's index, which the container may write too (git add needs to).
// The host's next plain `git status` or `git diff` in the project then looks into the nested repository and runs that program on
// the host. After every sandboxed command the helper looks at the nested repositories the project's index records and at the
// submodules' configurations under .git/modules, and removes the settings that make git run a program from them, saying so.

// nestedRunKeys matches, in `git config --name-only` output (lower-cased section and key), the settings of a nested repository that
// make the host's git run a program when it looks into it.
var nestedRunKeys = `^(core\.fsmonitor|core\.hookspath|core\.sshcommand|filter\..*\.(clean|smudge|process)|diff\..*\.(textconv|command)|diff\.external)$`

// runSettings are the program-running settings of the nested repositories of every repository at or above dir, keyed by
// configuration file and setting name, with their values. The helper takes them before a command and after it: what the command
// added or changed is undone, and settings that were there before it (a submodule's git-lfs filter) are left alone.
func runSettings(dir string) map[[2]string][]string {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	out := map[[2]string][]string{}
	for _, root := range repoRoots(dir) {
		for _, cfg := range nestedConfigs(ctx, root) {
			b, err := hostGit(ctx, root, "config", "--file", cfg, "--get-regexp", nestedRunKeys)
			if err != nil {
				continue // none (status 1), or a file git cannot read
			}
			for _, line := range strings.Split(strings.TrimRight(string(b), "\n"), "\n") {
				key, val, _ := strings.Cut(line, " ")
				if key != "" {
					k := [2]string{cfg, key}
					out[k] = append(out[k], val)
				}
			}
		}
	}
	return out
}

// disarmNested undoes, in the nested repositories' configurations, the program-running settings that are in after and not in
// before (runSettings), reporting each on w: a new one is removed, a changed one gets its earlier values back. It is best effort,
// and nothing it does fails the command that ran.
func disarmNested(before, after map[[2]string][]string, w io.Writer) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	keys := make([][2]string, 0, len(after))
	for k := range after {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool { return keys[i][0]+"\x00"+keys[i][1] < keys[j][0]+"\x00"+keys[j][1] })
	for _, k := range keys {
		if slices.Equal(before[k], after[k]) {
			continue
		}
		cfg, key := k[0], k[1]
		dir := filepath.Dir(cfg)
		if _, err := hostGit(ctx, dir, "config", "--file", cfg, "--unset-all", key); err != nil {
			continue
		}
		for _, v := range before[k] {
			_, _ = hostGit(ctx, dir, "config", "--file", cfg, "--add", key, v)
		}
		fmt.Fprintf(w, "sleipnir sandbox: undid %s in %s: a nested repository's setting that would run a program when git runs on the host\n", key, cfg)
	}
}

// nestedConfigs are the configuration files of the repositories nested in the repository at root: those its index records as
// submodules, and those under its .git/modules.
func nestedConfigs(ctx context.Context, root string) []string {
	var configs []string
	for _, p := range gitlinks(ctx, root) {
		if gd := nestedGitDir(filepath.Join(root, filepath.FromSlash(p))); gd != "" {
			configs = append(configs, filepath.Join(gd, "config"))
		}
	}
	_ = filepath.WalkDir(filepath.Join(root, ".git", "modules"), func(p string, d fs.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() && d.Name() == "config" {
			configs = append(configs, p)
		}
		return nil
	})
	var out []string
	for _, cfg := range configs {
		if fi, err := os.Lstat(cfg); err == nil && fi.Mode().IsRegular() {
			out = append(out, cfg)
		}
	}
	return out
}

// repoRoots are the directories at or above dir that hold a .git directory, nearest first: a command may run inside a nested
// repository of the project, and the project is further up.
func repoRoots(dir string) []string {
	var out []string
	for d := filepath.Clean(dir); ; d = filepath.Dir(d) {
		if fi, err := os.Lstat(filepath.Join(d, ".git")); err == nil && fi.IsDir() {
			out = append(out, d)
		}
		if filepath.Dir(d) == d {
			return out
		}
	}
}

// gitlinks are the paths the index of the repository at root records as submodules (mode 160000).
func gitlinks(ctx context.Context, root string) []string {
	out, err := hostGit(ctx, root, "ls-files", "--stage", "-z")
	if err != nil {
		return nil
	}
	var paths []string
	for _, rec := range bytes.Split(out, []byte{0}) {
		if !bytes.HasPrefix(rec, []byte("160000 ")) {
			continue
		}
		if i := bytes.IndexByte(rec, '\t'); i >= 0 {
			paths = append(paths, string(rec[i+1:]))
		}
	}
	return paths
}

// nestedGitDir is the git directory of the repository at path: its .git directory, or the directory its .git file names ("" for
// none). A .git that is a symbolic link is not followed.
func nestedGitDir(path string) string {
	g := filepath.Join(path, ".git")
	fi, err := os.Lstat(g)
	switch {
	case err != nil || fi.Mode()&fs.ModeSymlink != 0:
		return ""
	case fi.IsDir():
		return g
	case fi.Mode().IsRegular():
		b, err := os.ReadFile(g)
		if err != nil {
			return ""
		}
		target, ok := strings.CutPrefix(strings.TrimSpace(string(b)), "gitdir:")
		if !ok {
			return ""
		}
		target = strings.TrimSpace(target)
		if !filepath.IsAbs(target) {
			target = filepath.Join(path, target)
		}
		return target
	}
	return ""
}

// hostGit runs git on the host in root with every setting that could run a program turned off: it looks at what the container
// wrote, so it must not run anything that wrote.
func hostGit(ctx context.Context, root string, args ...string) ([]byte, error) {
	full := append([]string{"-C", root, "-c", "core.fsmonitor=false", "-c", "core.hooksPath=/dev/null", "-c", "diff.external=",
		"-c", "core.untrackedCache=false"}, args...)
	cmd := exec.CommandContext(ctx, "git", full...)
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "GIT_OPTIONAL_LOCKS=0")
	return cmd.Output()
}
