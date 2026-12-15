package gitx

import (
	"context"
	"io"
	"strings"
)

// KnownCommits returns only full commit IDs present locally. Remote branches
// can point at objects not yet fetched, which git log would reject.
func (r *Repo) KnownCommits(ctx context.Context, ids []string, width int) []string {
	var input strings.Builder
	for _, id := range ids {
		if len(id) == width && (width == 40 || width == 64) && isHex(id) {
			input.WriteString(id + "\n")
		}
	}
	if input.Len() == 0 {
		return nil
	}
	out, err := r.run(ctx, call{args: []string{"cat-file", "--batch-check=%(objectname) %(objecttype)"}, stdin: strings.NewReader(input.String())})
	if err != nil {
		return nil
	}
	var known []string
	for line := range strings.SplitSeq(out.text(), "\n") {
		if id, ok := strings.CutSuffix(line, " commit"); ok && len(id) == width && isHex(id) {
			known = append(known, id)
		}
	}
	return known
}

// LogTo streams the log to w. Pass excluded tips on stdin so a repository
// with many branches cannot exceed the operating system's argument limit.
func (r *Repo) LogTo(ctx context.Context, w io.Writer, exclude []string, args ...string) error {
	args = append([]string{"log"}, args...)
	if err := checkGitArgs(args); err != nil {
		return err
	}
	c := call{args: args, stdout: w}
	if len(exclude) != 0 {
		var in strings.Builder
		for _, id := range exclude {
			if (len(id) != 40 && len(id) != 64) || !isHex(id) {
				return newErr(KindInvalid, "log", "invalid excluded commit")
			}
			in.WriteString("^" + id + "\n")
		}
		c.args = append([]string{"log", "--stdin"}, args[1:]...)
		c.stdin = strings.NewReader(in.String())
	}
	_, err := r.run(ctx, c)
	return err
}

// Contains reports whether a text file of one of the revisions has text in a line, or (word) as a word in any case.
func (r *Repo) Contains(ctx context.Context, text string, word bool, revs []string) (bool, error) {
	if len(revs) == 0 || text == "" || strings.ContainsAny(text, "\x00\n") {
		return false, nil
	}
	args := []string{"grep", "-q", "-I", "-F", "-e", text}
	if word {
		args = []string{"grep", "-q", "-I", "-F", "-w", "-i", "-e", text}
	}
	// Keep advertised branch tips below the command-line limit, including on Windows.
	for len(revs) > 0 {
		n := min(len(revs), 256)
		out, err := r.run(ctx, call{args: append(append(args, revs[:n]...), "--"), okExit: []int{1}})
		if err != nil || out.exit == 0 {
			return err == nil, err
		}
		revs = revs[n:]
	}
	return false, nil
}

// ConfigValues returns the configuration settings whose keys match the regular expression keys, as "key value" lines in git's order
// (system, user, repository). With global it reads the user's own configuration only.
func (r *Repo) ConfigValues(ctx context.Context, global bool, keys string) ([]string, error) {
	args := []string{"config", "--includes"}
	if global {
		args = append(args, "--global")
	}
	out, err := r.run(ctx, call{args: append(args, "--get-regexp", keys), okExit: []int{1}})
	if err != nil {
		return nil, err
	}
	return strings.FieldsFunc(out.text(), func(c rune) bool { return c == '\n' }), nil
}
