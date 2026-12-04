package gitx

import (
	"context"
	"io"
	"strings"
)

// LogTo writes the output of git log with args to w as git produces it, without the output cap of Git.
func (r *Repo) LogTo(ctx context.Context, w io.Writer, args ...string) error {
	args = append([]string{"log"}, args...)
	if err := checkGitArgs(args); err != nil {
		return err
	}
	_, err := r.run(ctx, call{args: args, stdout: w})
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
	out, err := r.run(ctx, call{args: append(append(args, revs...), "--"), okExit: []int{1}})
	if err != nil {
		return false, err
	}
	return out.exit == 0, nil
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
