// Package sandbox runs a session's shell commands inside a container instead of on the host.
//
// The harness stays outside: the agents, the model's keys and the session's files are on the host, and each command is sent
// into one long-lived container per session (docker exec). The project is mounted at the same path inside it, so paths,
// working directories and the files agents edit are the same on both sides, while what a command runs (a build, a test, a
// script from an untrusted repository) is confined to the container: no network unless asked for, every capability dropped,
// no privilege escalation, bounded processes and memory, a non-root user, and none of the host's environment.
package sandbox

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"
)

// DefaultImage is the image a sandbox runs for a project of no language Detect knows: a Debian with git, curl, a C toolchain
// and the common libraries builds expect.
const DefaultImage = "buildpack-deps:bookworm"

// Label marks every container a sandbox starts, so that one left by a process that died can be found and removed.
const Label = "io.sleipnir.sandbox"

// Spec is what a session's sandbox is: the container engine (only docker), its image, and whether its commands may use the
// network. The zero Spec is no sandbox. An empty Image is chosen from the project when the sandbox starts (Detect).
type Spec struct {
	Engine  string `json:"engine,omitempty"`
	Image   string `json:"image,omitempty"`
	Network bool   `json:"network,omitempty"`
}

// Enabled reports whether the spec asks for a sandbox.
func (s Spec) Enabled() bool { return s.Engine != "" }

// String is the spec as --sandbox takes it: docker, or docker=IMAGE when an image was named.
func (s Spec) String() string {
	if !s.Enabled() {
		return ""
	}
	if s.Image == "" {
		return s.Engine
	}
	return s.Engine + "=" + s.Image
}

// Parse reads a --sandbox value: "" or "none" is no sandbox, "docker" a container of the image for the project's language
// (Detect, when it starts), "docker=IMAGE" one of IMAGE. The network stays off; the caller sets Network from --sandbox-network.
func Parse(v string) (Spec, error) {
	v = strings.TrimSpace(v)
	if v == "" || v == "none" || v == "off" {
		return Spec{}, nil
	}
	engine, image, _ := strings.Cut(v, "=")
	if engine != "docker" {
		return Spec{}, fmt.Errorf("--sandbox: %q is not a sandbox: docker, or docker=IMAGE", v)
	}
	image = strings.TrimSpace(image)
	if image == "" {
		return Spec{Engine: engine}, nil
	}
	if err := checkImage(image); err != nil {
		return Spec{}, err
	}
	return Spec{Engine: engine, Image: image}, nil
}

// checkImage refuses an image reference that could be read as an option or that has characters no reference has.
func checkImage(image string) error {
	if strings.HasPrefix(image, "-") || len(image) > 255 {
		return fmt.Errorf("--sandbox: %q is not an image name", image)
	}
	for _, r := range image {
		ok := r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("._-/:@+", r)
		if !ok {
			return fmt.Errorf("--sandbox: %q is not an image name", image)
		}
	}
	return nil
}

// Limits bound what the commands of one sandbox may use together.
type Limits struct {
	// PIDs is the most processes the container may have (a fork bomb stops there).
	PIDs int
	// Memory is the container's memory ceiling, as docker takes it ("8g").
	Memory string
	// Tmp is the size of the in-memory /tmp ("4g").
	Tmp string
}

// DefaultLimits are the limits a sandbox gets when the caller sets none.
var DefaultLimits = Limits{PIDs: 2048, Memory: "8g", Tmp: "4g"}

// Box is a running sandbox: one container that a session's commands are sent into.
type Box struct {
	// Name is the container's name.
	Name string
	// Spec is what the box was started from.
	Spec Spec
	// Mounts are the host directories mounted at the same path inside.
	Mounts []string
	// Toolchain is what Detect chose, when the spec named no image; its Lang is "" otherwise.
	Toolchain Toolchain
	// Fetched says what happened to the dependency fetch before the network went off: "" when none ran, else the command and
	// how it ended.
	Fetched string
	docker  string
}

// Available reports whether a container engine answers: the docker command is on PATH and its daemon replies.
func Available(ctx context.Context) error {
	bin, err := lookDocker()
	if err != nil {
		return err
	}
	return availableAt(ctx, bin)
}

// lookDocker is the docker command on PATH.
func lookDocker() (string, error) {
	bin, err := exec.LookPath("docker")
	if err != nil {
		return "", errors.New("the docker command is not installed (a sandbox needs Docker or a compatible engine with the docker command)")
	}
	return bin, nil
}

// availableAt is Available for the docker command at bin.
func availableAt(ctx context.Context, bin string) error {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, bin, "version", "--format", "{{.Server.Version}}").CombinedOutput()
	if err != nil {
		return fmt.Errorf("docker does not answer: %s", firstLine(out, err))
	}
	return nil
}

// Start starts the sandbox of a session: it pulls the image when it is missing, then runs a container that does nothing but
// wait, with each of mounts bound at its own path (read-write) and workdir as its working directory. The caller sends commands
// in through Wrap and removes the container with Close.
//
// A spec that names no image gets the one for the language of the project in workdir (Detect). When that language has a
// fetch that runs none of the project's code (go mod download) and the spec keeps the network off, the container
// starts on the network, the fetch fills the module cache in its HOME, and the container is then cut from the network before
// Start returns: the session's commands build and test offline. A fetch that fails is reported in Fetched, not an error; a
// container that cannot be cut from the network is removed and is one.
func Start(ctx context.Context, spec Spec, mounts []string, workdir string, lim Limits) (*Box, error) {
	if !spec.Enabled() {
		return nil, errors.New("no sandbox was asked for")
	}
	if spec.Engine != "docker" {
		return nil, fmt.Errorf("unknown sandbox engine %q", spec.Engine)
	}
	if runtime.GOOS == "windows" {
		return nil, errors.New("a sandbox mounts the project at the same path inside the container, which needs a Unix host")
	}
	if lim.PIDs <= 0 {
		lim.PIDs = DefaultLimits.PIDs
	}
	if lim.Memory == "" {
		lim.Memory = DefaultLimits.Memory
	}
	if lim.Tmp == "" {
		lim.Tmp = DefaultLimits.Tmp
	}
	paths, err := mountPaths(mounts)
	if err != nil {
		return nil, err
	}
	bin, err := lookDocker()
	if err != nil {
		return nil, err
	}
	// the helper runs this docker on the host for every command, and Start runs it before any: one inside a mounted directory
	// could be replaced from the container, so it is refused before it is ever run
	if err := dockerOutside(bin, paths); err != nil {
		return nil, err
	}
	if err := availableAt(ctx, bin); err != nil {
		return nil, err
	}
	image := spec.Image
	var tc Toolchain
	if image == "" {
		tc = Detect(workdir)
		image = tc.Image
	}
	if err := checkImage(image); err != nil {
		return nil, err
	}
	if err := ensureImage(ctx, bin, image); err != nil {
		return nil, err
	}
	name := "sleipnir-sbx-" + randomHex(6)
	fetch := len(tc.Fetch) > 0 && !spec.Network && workdir != ""
	args := RunArgs(name, image, spec.Network || fetch, paths, workdir, lim, os.Getuid(), os.Getgid(), os.Getpid())
	rctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	if out, err := exec.CommandContext(rctx, bin, args...).CombinedOutput(); err != nil {
		return nil, fmt.Errorf("the sandbox did not start: %s", firstLine(out, err))
	}
	b := &Box{Name: name, Spec: Spec{Engine: spec.Engine, Image: image, Network: spec.Network}, Mounts: paths, Toolchain: tc, docker: bin}
	// HOME is on the in-memory /tmp: tools that write caches there (go, npm, pip) find it, and nothing of the host's home is inside.
	if out, err := exec.CommandContext(rctx, bin, "exec", name, "mkdir", "-p", "/tmp/home").CombinedOutput(); err != nil {
		_ = b.Close()
		return nil, fmt.Errorf("the sandbox did not start: %s", firstLine(out, err))
	}
	if fetch {
		b.Fetched = b.fetch(ctx, workdir, tc.Fetch)
		dctx, dcancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
		err := b.offline(dctx)
		dcancel()
		if err != nil {
			_ = b.Close()
			return nil, fmt.Errorf("the sandbox could not be cut from the network after fetching the dependencies, so it was removed: %w", err)
		}
	}
	return b, nil
}

// fetchTimeout bounds the dependency fetch of a sandbox that starts.
const fetchTimeout = 10 * time.Minute

// fetch runs argv in the container from dir and says how it ended, for the session's notice.
func (b *Box) fetch(ctx context.Context, dir string, argv []string) string {
	fctx, cancel := context.WithTimeout(ctx, fetchTimeout)
	defer cancel()
	cmd := strings.Join(argv, " ")
	out, err := exec.CommandContext(fctx, b.docker, append([]string{"exec", "--workdir", dir, b.Name}, argv...)...).CombinedOutput()
	switch {
	case fctx.Err() == context.DeadlineExceeded:
		return cmd + " stopped after " + fetchTimeout.String()
	case err != nil:
		return cmd + " failed: " + firstLine(out, err)
	}
	return cmd + " fetched the dependencies"
}

// offline disconnects the container from every network it is on, and checks that none is left.
func (b *Box) offline(ctx context.Context) error {
	out, err := exec.CommandContext(ctx, b.docker, "inspect", "--format", "{{range $k, $v := .NetworkSettings.Networks}}{{$k}} {{end}}", b.Name).Output()
	if err != nil {
		return fmt.Errorf("docker inspect: %s", firstLine(out, err))
	}
	for _, n := range strings.Fields(string(out)) {
		if o, err := exec.CommandContext(ctx, b.docker, "network", "disconnect", "--force", n, b.Name).CombinedOutput(); err != nil {
			return fmt.Errorf("docker network disconnect %s: %s", n, firstLine(o, err))
		}
	}
	out, err = exec.CommandContext(ctx, b.docker, "inspect", "--format", "{{len .NetworkSettings.Networks}}", b.Name).Output()
	if err != nil {
		return fmt.Errorf("docker inspect: %s", firstLine(out, err))
	}
	if n := strings.TrimSpace(string(out)); n != "0" {
		return fmt.Errorf("the container is still on %s networks", n)
	}
	return nil
}

// Has reports whether prog is on the container's PATH.
func (b *Box) Has(ctx context.Context, prog string) bool {
	return exec.CommandContext(ctx, b.docker, "exec", b.Name, "sh", "-c", `command -v "$1" >/dev/null`, "sh", prog).Run() == nil
}

// RunArgs is the docker command line (after "docker") that starts a sandbox container: detached, removed when it stops,
// labelled with the process that owns it, with an init that reaps orphans, no network unless network is set, every capability
// dropped, no privilege escalation, the limits, the host user's ids, an in-memory /tmp and HOME, and each path bound at itself.
// The entrypoint is replaced so that an image's own start script does not run.
func RunArgs(name, image string, network bool, paths []string, workdir string, lim Limits, uid, gid, owner int) []string {
	net := "none"
	if network {
		net = "bridge"
	}
	host, _ := os.Hostname()
	args := []string{"run", "--detach", "--rm", "--name", name,
		"--label", Label + "=1", "--label", Label + ".owner=" + strconv.Itoa(owner), "--label", Label + ".host=" + host,
		"--init", "--network", net, "--cap-drop", "ALL", "--security-opt", "no-new-privileges",
		"--pids-limit", strconv.Itoa(lim.PIDs), "--memory", lim.Memory,
		"--tmpfs", "/tmp:rw,exec,nosuid,size=" + lim.Tmp,
		"--env", "HOME=/tmp/home", "--env", "TMPDIR=/tmp",
	}
	if uid >= 0 {
		args = append(args, "--user", strconv.Itoa(uid)+":"+strconv.Itoa(gid))
	}
	for _, p := range paths {
		args = append(args, "--volume", p+":"+p)
	}
	for _, g := range gitMounts(paths) {
		v := g.path + ":" + g.path
		if g.readOnly {
			v += ":ro"
		}
		args = append(args, "--volume", v)
	}
	if workdir != "" {
		args = append(args, "--workdir", workdir)
	}
	return append(args, "--entrypoint", "sleep", image, "infinity")
}

// mountPaths is every directory to bind: each mount and, when it differs, the path its symlinks resolve to, so that a working
// directory read either way exists inside. A directory that does not exist is made first (docker would make it as root).
func mountPaths(mounts []string) ([]string, error) {
	var out []string
	seen := map[string]bool{}
	add := func(p string) {
		if p != "" && !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	for _, m := range mounts {
		if m == "" {
			continue
		}
		abs, err := filepath.Abs(m)
		if err != nil {
			return nil, err
		}
		if err := checkMountable(abs); err != nil {
			return nil, err
		}
		if err := os.MkdirAll(abs, 0o755); err != nil {
			return nil, err
		}
		add(filepath.Clean(abs))
		if real, err := filepath.EvalSymlinks(abs); err == nil {
			if err := checkMountable(real); err != nil {
				return nil, err
			}
			add(real)
		}
	}
	// A guard (a linked worktree's config too) is mounted over itself from its host path, and docker follows a link there: a
	// guard that is a link would put whatever it names (a directory of keys) into the container. Such a repository is not
	// mounted at all.
	for _, g := range gitMounts(out) {
		if g.link {
			return nil, fmt.Errorf("the sandbox will not mount %s: it is a symbolic link", g.path)
		}
	}
	return out, nil
}

// checkMountable refuses the root, a path docker would read as more than one field of --volume, and a directory that is the
// home directory or holds it.
func checkMountable(p string) error {
	if filepath.Dir(p) == p || strings.ContainsAny(p, ":,") {
		return fmt.Errorf("the sandbox cannot mount %s", p)
	}
	return refuseHome(p)
}

// refuseHome refuses a directory that is the user's home or holds it: mounted, it would hand the commands the keys, the ssh
// configuration and the harness's own credentials kept there. Without a home to compare with, it refuses (fails closed).
func refuseHome(dir string) error {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return fmt.Errorf("the sandbox cannot tell where your home directory is, so it mounts nothing: %v", err)
	}
	homes := []string{filepath.Clean(home)}
	if real, err := filepath.EvalSymlinks(home); err == nil {
		homes = append(homes, real)
	}
	d := filepath.Clean(dir)
	for _, h := range homes {
		if h == d || strings.HasPrefix(h, strings.TrimSuffix(d, string(filepath.Separator))+string(filepath.Separator)) {
			return fmt.Errorf("the sandbox will not mount %s: it holds your home directory (%s), with its keys and credentials. Run the session from a project directory", dir, h)
		}
	}
	return nil
}

// gitGuards are the files of a repository that make the host's git run a program (core.fsmonitor, core.hooksPath and the
// filters in the configuration, the hooks themselves). Inside the container they are mounted read-only over the project, so a
// command there cannot plant something that runs on the host the next time git runs there.
var gitGuards = []string{"config", "config.worktree", "hooks", "info"}

// gitMount is a mount over a path's git directory: the directory itself, mounted again so that it is a mount point (which a
// command inside cannot rename away and replace with a copy it controls), and the guards over it, read-only.
type gitMount struct {
	path     string
	readOnly bool
	link     bool // a guard that is a symbolic link
}

// gitMounts are the mounts over each path's git directory. A repository's .git directory is mounted read-write as itself, and
// the guards that exist read-only over it (docker would make a missing one, as root, on the host); a linked worktree's .git
// file, which names the git directory, is mounted read-only.
func gitMounts(paths []string) []gitMount {
	var out []gitMount
	for _, p := range paths {
		gd := filepath.Join(p, ".git")
		fi, err := os.Lstat(gd)
		if err != nil {
			continue
		}
		if fi.Mode().IsRegular() {
			out = append(out, gitMount{gd, true, false})
			continue
		}
		if !fi.IsDir() {
			continue
		}
		out = append(out, gitMount{gd, false, false})
		for _, g := range gitGuards {
			if gi, err := os.Lstat(filepath.Join(gd, g)); err == nil {
				out = append(out, gitMount{filepath.Join(gd, g), true, gi.Mode()&os.ModeSymlink != 0})
			}
		}
		// A file the configuration includes from inside the project is configuration the host's git reads as much as
		// .git/config itself (a core.sshCommand for the progress push): it is guarded the same way.
		for _, inc := range projectIncludes(filepath.Join(gd, "config"), paths) {
			if linkAbove(inc, paths) || !dirInside(inc, paths) {
				// through a link to a directory, outside the project or in it: the container could put a directory of its own in the
				// link's place and write the file the host's git reads. Marked as a link, which keeps the repository from being mounted.
				out = append(out, gitMount{inc, true, true})
				continue
			}
			if ii, err := os.Lstat(inc); err == nil && !ii.IsDir() {
				out = append(out, gitMount{inc, true, ii.Mode()&os.ModeSymlink != 0})
			}
		}
		if ents, err := os.ReadDir(filepath.Join(gd, "worktrees")); err == nil {
			for _, e := range ents {
				f := filepath.Join(gd, "worktrees", e.Name(), "config.worktree")
				if wi, err := os.Lstat(f); err == nil {
					out = append(out, gitMount{f, true, wi.Mode()&os.ModeSymlink != 0})
				}
			}
		}
	}
	// A path is mounted once: the engine refuses two mounts on one destination (an included file that is also a guard, or one
	// included by two projects).
	seen := map[string]bool{}
	return slices.DeleteFunc(out, func(m gitMount) bool {
		dup := seen[m.path]
		seen[m.path] = true
		return dup
	})
}

// dockerOutside refuses a docker command that is inside one of the mounted paths, by its path or by what its links name.
func dockerOutside(bin string, paths []string) error {
	if real, err := filepath.EvalSymlinks(bin); err != nil || dirInside(filepath.Join(real, "x"), paths) || dirInside(filepath.Join(bin, "x"), paths) {
		return fmt.Errorf("the sandbox will not use the docker command at %s: it is inside a directory the sandbox mounts", bin)
	}
	return nil
}

// linkAbove reports whether a directory between the mounted path p is under and p itself is a link (or cannot be read): a link
// there could be replaced from the container. A p under none of paths is reported too.
func linkAbove(p string, paths []string) bool {
	dir := filepath.Clean(filepath.Dir(p))
	for _, root := range paths {
		root = filepath.Clean(root)
		rel, err := filepath.Rel(root, dir)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			continue
		}
		cur := root
		for _, seg := range strings.Split(rel, string(filepath.Separator)) {
			if seg == "." || seg == "" {
				continue
			}
			cur = filepath.Join(cur, seg)
			fi, err := os.Lstat(cur)
			if err != nil || fi.Mode()&os.ModeSymlink != 0 {
				return true
			}
		}
		return false
	}
	return true
}

// dirInside reports whether the directory of p, with every link in it followed, is inside one of paths (also followed): the
// engine mounts a source by what its links name.
func dirInside(p string, paths []string) bool {
	d, err := filepath.EvalSymlinks(filepath.Dir(p))
	if err != nil {
		return false
	}
	for _, root := range paths {
		r, err := filepath.EvalSymlinks(root)
		if err != nil {
			continue
		}
		if rel, err := filepath.Rel(r, d); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return true
		}
	}
	return false
}

// projectIncludes are the files a git configuration file includes (include.path, includeIf.<cond>.path, and theirs, a few
// levels deep) that lie inside one of the mounted paths. A file outside them is not mounted into the container at all.
func projectIncludes(config string, paths []string) []string {
	var out []string
	seen := map[string]bool{}
	var walk func(file string, depth int)
	walk = func(file string, depth int) {
		if depth > 4 || seen[file] {
			return
		}
		seen[file] = true
		b, err := readSmallRegular(file, 1<<20)
		if err != nil {
			return
		}
		section := ""
		for _, line := range strings.Split(strings.ReplaceAll(string(b), "\\\n", ""), "\n") {
			line = strings.TrimSpace(line)
			if line == "" || line[0] == '#' || line[0] == ';' {
				continue
			}
			if line[0] == '[' {
				end := strings.IndexByte(line, ']')
				if end < 0 {
					continue
				}
				section = strings.ToLower(strings.SplitN(strings.TrimSpace(line[1:end])+" ", " ", 2)[0])
				section = strings.SplitN(section, ".", 2)[0]
				if line = strings.TrimSpace(line[end+1:]); line == "" {
					continue
				}
			}
			k, v, ok := strings.Cut(line, "=")
			if !ok || (section != "include" && section != "includeif") || !strings.EqualFold(strings.TrimSpace(k), "path") {
				continue
			}
			v = gitConfigValue(strings.TrimLeft(v, " \t"))
			if v == "" || strings.HasPrefix(v, "~") {
				continue // the home directory is not mounted
			}
			if !filepath.IsAbs(v) {
				v = filepath.Join(filepath.Dir(file), v)
			}
			v = filepath.Clean(v)
			for _, p := range paths {
				if v == p || strings.HasPrefix(v, p+string(filepath.Separator)) {
					if !seen[v] {
						out = append(out, v)
						walk(v, depth+1)
					}
					break
				}
			}
		}
	}
	walk(config, 0)
	return out
}

// gitConfigValue is the value of a git configuration line as git reads it: double quotes are taken off and keep what is between
// them, a backslash escapes the next character, and outside quotes a # or ; starts a comment and blanks at the end are dropped.
func gitConfigValue(raw string) string {
	var b strings.Builder
	quoted, pending := false, []byte(nil) // the blanks since the last other byte, kept only when more text follows
	for i := 0; i < len(raw); i++ {
		c := raw[i]
		switch {
		case c == '\\' && i+1 < len(raw):
			i++
			b.Write(pending)
			pending = pending[:0]
			switch raw[i] {
			case 'n':
				b.WriteByte('\n')
			case 't':
				b.WriteByte('\t')
			case 'b':
				b.WriteByte('\b')
			default:
				b.WriteByte(raw[i])
			}
		case c == '"':
			b.Write(pending)
			pending, quoted = pending[:0], !quoted
		case !quoted && (c == '#' || c == ';'):
			return b.String()
		case !quoted && (c == ' ' || c == '\t'):
			pending = append(pending, c)
		default:
			b.Write(pending)
			pending = pending[:0]
			b.WriteByte(c)
		}
	}
	return b.String()
}

// readSmallRegular reads a regular file of at most max bytes.
func readSmallRegular(p string, max int64) ([]byte, error) {
	fi, err := os.Stat(p)
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() || fi.Size() > max {
		return nil, errors.New("not a small regular file")
	}
	return os.ReadFile(p)
}

// ensureImage pulls image when the engine does not have it yet.
func ensureImage(ctx context.Context, bin, image string) error {
	ictx, cancel := context.WithTimeout(ctx, 30*time.Second)
	err := exec.CommandContext(ictx, bin, "image", "inspect", "--format", "{{.Id}}", image).Run()
	cancel()
	if err == nil {
		return nil
	}
	pctx, cancel := context.WithTimeout(ctx, 15*time.Minute)
	defer cancel()
	if out, err := exec.CommandContext(pctx, bin, "pull", "--quiet", image).CombinedOutput(); err != nil {
		return fmt.Errorf("the sandbox image %s could not be pulled: %s", image, firstLine(out, err))
	}
	return nil
}

// Wrap is the argument prefix a shell command runs under to run in the box: exe (this program) re-entered as the exec helper
// (ExecMain), which sends the command into the container from the directory it was started in.
func (b *Box) Wrap(exe string) []string {
	if filepath.IsAbs(b.docker) {
		// the docker command found when the box started, before any command ran in it: the helper does not search a PATH whose
		// directories the project, which the box mounts writable, may hold
		return []string{exe, ExecCommand, b.Name, b.docker, "--"}
	}
	return []string{exe, ExecCommand, b.Name, "--"}
}

// removeTimeout bounds the engine's removal of a container when a session closes; a container a removal that timed out leaves
// behind is pruned at the next start (Prune). A variable so that a test on a loaded engine can wait longer.
var removeTimeout = 30 * time.Second

// Close removes the container and everything running in it.
func (b *Box) Close() error {
	if b == nil || b.Name == "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), removeTimeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, b.docker, "rm", "--force", b.Name).CombinedOutput()
	if err != nil && !bytes.Contains(out, []byte("No such container")) {
		return fmt.Errorf("removing sandbox %s: %s", b.Name, firstLine(out, err))
	}
	return nil
}

// Prune removes the sandboxes of this host whose owning process is gone: a session that crashed leaves its container running,
// and the next one to start cleans it up. Errors are ignored: pruning is best effort.
func Prune(ctx context.Context) {
	bin, err := exec.LookPath("docker")
	if err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	host, _ := os.Hostname()
	out, err := exec.CommandContext(ctx, bin, "ps", "--all", "--filter", "label="+Label+"=1", "--filter", "label="+Label+".host="+host,
		"--format", `{{.Names}} {{.Label "`+Label+`.owner"}}`).Output()
	if err != nil {
		return
	}
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		name, owner, ok := strings.Cut(strings.TrimSpace(line), " ")
		if !ok || !strings.HasPrefix(name, "sleipnir-sbx-") {
			continue
		}
		pid, err := strconv.Atoi(owner)
		if err != nil || pid <= 0 || processAlive(pid) {
			continue
		}
		_ = exec.CommandContext(ctx, bin, "rm", "--force", name).Run()
	}
}

// randomHex is n random bytes in hex.
func randomHex(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return strconv.FormatInt(time.Now().UnixNano(), 16)
	}
	return hex.EncodeToString(b)
}

// firstLine is the first non-empty line of a command's output, or the error when it printed nothing.
func firstLine(out []byte, err error) string {
	for _, l := range strings.Split(string(out), "\n") {
		if l = strings.TrimSpace(l); l != "" {
			if len(l) > 300 {
				l = l[:300]
			}
			return l
		}
	}
	if err != nil {
		return err.Error()
	}
	return "no output"
}
