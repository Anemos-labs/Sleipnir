package agent_test

import (
	"context"
	"strings"
	"testing"

	"github.com/anemos-labs/sleipnir/internal/core"
	"github.com/anemos-labs/sleipnir/internal/kv"
	"github.com/anemos-labs/sleipnir/internal/provider/mock"
)

// The assignment RunTask hands over is task data: compaction keeps it in the assignment notes, word for word, and never
// among the person's instructions, whatever the compactor proposes.
func TestRunTaskAssignmentSurvivesCompaction(t *testing.T) {
	const card = "Your part: the parser. Every consumer uses cursor pagination and the shared types."
	r := newRig(t, rigOpts{}, func(c *mock.Call) mock.Reply {
		found := false
		for _, m := range c.Messages {
			found = found || strings.Contains(m.Content, card)
		}
		if !found {
			t.Error("the request does not carry the assignment")
		}
		return mock.Reply{Text: "complete"}
	})
	if _, err := r.agent.RunTask(context.Background(), "", card); err != nil {
		t.Fatal(err)
	}
	stack := r.agent.Stack()
	th := kv.NewThread()
	for _, tr := range stack.Thread.Turns {
		th.Append(tr)
	}
	for range 4 {
		th.Append(core.Turn{Role: core.RoleUser, Origin: core.OriginSystem, Blocks: []core.Block{core.Text("continue")}})
		th.Append(core.Turn{Role: core.RoleAssistant, Origin: core.OriginModel, Blocks: []core.Block{core.Text("checked")}})
	}
	stack.Thread = th.Snapshot()
	pol := kv.DefaultApplyPolicy()
	patch := kv.MechanicalPatch(&stack, core.NewBytesEstimator(), 1, pol)
	patch.Notes = []kv.NoteOp{{Op: "set", Key: "assignment", Text: "invent a different contract"}}
	res, err := kv.Apply(&stack, patch, core.NewBytesEstimator(), pol)
	if err != nil {
		t.Fatal(err)
	}
	assignment, _ := res.Notes.Segment("assignment")
	ins, _ := res.Notes.Segment("instructions")
	if assignment.Text != card || strings.Contains(ins.Text, card) {
		t.Fatalf("the assignment was lost or became a user instruction: assignment=%q instructions=%q", assignment.Text, ins.Text)
	}
}
