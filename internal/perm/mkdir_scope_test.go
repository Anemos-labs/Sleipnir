package perm

import (
	"context"
	"strings"
	"testing"
)

// mkdir -p, touch and rmdir of a directory above the home directory change nothing inside ~/.ssh, so their refusal does not name
// it: they ask as any write outside the workspace does, and the reason says scratch files go in $TMPDIR. rm -r of it is still refused.
func TestMkdirAboveHomeIsNotACredentialWrite(t *testing.T) {
	f := newFixture(t)
	e := f.engine(t, Config{Mode: ModeDefault, Tmp: f.outside, Prompter: func(context.Context, Request) Decision { return Decision{} }})
	for _, c := range []string{"mkdir -p " + f.base, "mkdir -p " + f.base + "/run", "touch " + f.base, "rmdir " + f.base} {
		cl := e.Classify(f.request(rq{tool: "bash", cmd: c, writes: true, cwd: "{root}"}))
		if cl.Verdict != Ask || strings.Contains(cl.Why, ".ssh") || !strings.Contains(cl.Why, "$TMPDIR ("+f.outside+")") {
			t.Errorf("%s: %v %s", c, cl.Verdict, cl.Why)
		}
	}
	for _, c := range []string{"rm -r " + f.base, "mkdir -p " + f.home + "/.ssh/x", "touch " + f.home + "/.ssh/authorized_keys"} {
		if cl := e.Classify(f.request(rq{tool: "bash", cmd: c, writes: true, cwd: "{root}"})); cl.Verdict != Deny || !strings.Contains(cl.Why, ".ssh") {
			t.Errorf("%s: %v %s", c, cl.Verdict, cl.Why)
		}
	}
	// accept-edits mode allows a mkdir in the scratch directory, and names it for one outside the workspace
	ae := f.engine(t, Config{Mode: ModeAcceptEdits, Tmp: f.outside, Prompter: func(context.Context, Request) Decision { return Decision{} }})
	if cl := ae.Classify(f.request(rq{tool: "bash", cmd: "mkdir -p " + f.outside + "/run", writes: true, cwd: "{root}"})); cl.Verdict != Allow {
		t.Errorf("mkdir in $TMPDIR in accept-edits mode: %v %s", cl.Verdict, cl.Why)
	}
}
