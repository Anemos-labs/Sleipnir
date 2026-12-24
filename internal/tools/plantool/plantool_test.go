package plantool

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/anemos-labs/sleipnir/internal/plan"
	"github.com/anemos-labs/sleipnir/internal/tools"
)

func run(t *testing.T, tool *Tool, agent, in string) *tools.Result {
	t.Helper()
	res, err := tool.Run(context.Background(), &tools.Call{Name: "plan", Input: []byte(in), Env: &tools.Env{Agent: agent}})
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func TestLongPlanKeepsOpenStepsInBothReminders(t *testing.T) {
	st := plan.NewStore()
	var history []plan.Item
	for i := 1; i <= 49; i++ {
		history = append(history, plan.Item{Step: fmt.Sprintf("build revision %d", i), Status: plan.Done})
	}
	st.Set("main", history)
	r := run(t, New(st), "main", `{"items":[{"step":"review","status":"doing"},{"step":"verify"}]}`)
	items := st.Get("main")
	if len(items) != 51 || len(st.DoneSteps("main")) != 49 || !strings.Contains(r.Text, "49 of 51 steps done") {
		t.Fatal(r.Text)
	}
	t.Logf("receipt:\n%s", r.Text)
	if plan.Reminder(items[:10]) != plan.Lines(items[:10]) || strings.Count(plan.Reminder(items[:11]), "[x]") != 5 {
		t.Error("history should fold only after ten finished steps")
	}
	for _, text := range []string{r.Text, plan.Frame(items)} {
		if strings.Count(text, "[x]") != 5 || !strings.Contains(text, "44 finished steps") || !strings.Contains(text, "[x] 49. build revision 49") ||
			!strings.Contains(text, "[>] 50. review") || !strings.Contains(text, "[ ] 51. verify") {
			t.Errorf("unexpected reminder (%d completed rows)", strings.Count(text, "[x]"))
		}
	}
	items[1].Status = plan.Pending
	if !strings.Contains(plan.Frame(items), "[ ] 2. build revision 2") {
		t.Error("lost reopened step among finished steps")
	}
}

func TestThePlanToolKeepsOnePlanPerAgentAndSaysWhatIsWrong(t *testing.T) {
	st := plan.NewStore()
	tool := New(st)
	if !tool.Spec().ReadOnly {
		t.Error("the plan changes nothing but the plan: it must not ask the person")
	}
	r := run(t, tool, "a1", `{"items":[{"step":"read the test","status":"done"},{"step":"fix it","status":"doing"},{"step":"run go test"}]}`)
	if r.IsError || !strings.Contains(r.Text, "1 of 3 steps done") || !strings.Contains(r.Text, "[>] 2. fix it") {
		t.Fatalf("%+v", r)
	}
	if st.Open("a1") != 2 || st.Open("a2") != 0 {
		t.Errorf("per agent: %d %d", st.Open("a1"), st.Open("a2"))
	}
	for _, bad := range []string{`{}`, `{"items":[]}`, `not json`, `{"items":[{"step":""}]}`} {
		if r := run(t, tool, "a1", bad); !r.IsError {
			t.Errorf("%s was accepted: %+v", bad, r)
		}
	}
	if st.Open("a1") != 2 {
		t.Error("a refused plan must leave the old one")
	}
}

// A check's advice is added to a saved plan's result, and the plan is kept: an estimate the tool reads as hours weighs the
// progress it reports.
func TestThePlanToolAddsTheCheckAndWeighsTheEstimates(t *testing.T) {
	st := plan.NewStore()
	var seen string
	tool := New(st).WithCheck(func(agent string, items []plan.Item) string {
		seen = agent
		return "no step names milestone M3"
	})
	r := run(t, tool, "mgr", `{"items":[{"step":"api","status":"done","effort":1,"milestone":"M1"},{"step":"ui","effort":"9h","milestone":"m2"}]}`)
	if r.IsError || seen != "mgr" || !strings.Contains(r.Text, "about 10% of 10h estimated") || !strings.HasSuffix(r.Text, "no step names milestone M3") ||
		!strings.Contains(r.Text, "[ ] 2. ui (M2, 9h)") {
		t.Fatalf("%+v", r)
	}
	if got := st.Get("mgr"); len(got) != 2 || got[1].Effort != 9 || got[1].Milestone != "M2" {
		t.Errorf("kept: %+v", got)
	}
}

// Any agent may hand its steps to child agents, several at once: its plan may have a step doing for each.
func TestAPlanMayHaveSeveralStepsDoing(t *testing.T) {
	st := plan.NewStore()
	tool := New(st)
	in := `{"items":[{"step":"store","status":"doing"},{"step":"web ui","status":"doing"},{"step":"ci","status":"doing"},{"step":"review"}]}`
	for _, agent := range []string{"main", "auth-1"} {
		res, err := tool.Run(context.Background(), &tools.Call{Name: "plan", Input: []byte(in), Env: &tools.Env{Agent: agent, Role: "worker"}})
		if err != nil {
			t.Fatal(err)
		}
		if res.IsError || st.Open(agent) != 4 {
			t.Fatalf("%s's plan of three steps in hand: %+v", agent, res)
		}
	}
	if items, err := plan.NormalizeDelegated(st.Get("main")); err != nil || len(items) != 4 {
		t.Fatalf("the saved plan does not replay: %v %v", items, err)
	}
}

// An estimate written at the end of a step's text is its effort; other numbers in the text are not. A plan sent again unchanged gets
// no advice a second time, which would have a model send it over and over; a changed one does.
func TestAnEstimateInTheTextCountsAndAnUnchangedPlanGetsNoAdviceAgain(t *testing.T) {
	st := plan.NewStore()
	tool := New(st).WithCheck(func(string, []plan.Item) string { return "ADVICE" })
	in := `{"items":[{"step":"write the page. ~0.5h"},{"step":"check it (30 min)"},{"step":"wait 5 minutes"},{"step":"ship M3 (2h)","effort":4}]}`
	if r := run(t, tool, "a", in); r.IsError || !strings.Contains(r.Text, "ADVICE") {
		t.Fatalf("first: %+v", r)
	}
	got := st.Get("a")
	for i, w := range []plan.Item{{Step: "write the page.", Effort: 0.5}, {Step: "check it", Effort: 0.5}, {Step: "wait 5 minutes"}, {Step: "ship M3 (2h)", Effort: 4}} {
		if got[i].Step != w.Step || got[i].Effort != w.Effort {
			t.Errorf("step %d: %+v, want %+v", i+1, got[i], w)
		}
	}
	if r := run(t, tool, "a", in); r.IsError || strings.Contains(r.Text, "ADVICE") || !strings.Contains(r.Text, "nothing changed") {
		t.Errorf("the same plan again: %+v", r)
	}
	if r := run(t, tool, "a", strings.Replace(in, `"step":"wait 5 minutes"`, `"step":"wait 5 minutes","status":"done"`, 1)); !strings.Contains(r.Text, "ADVICE") {
		t.Errorf("a changed plan: %+v", r)
	}
}

// A model that leaves the status field out writes it into the text: the plan moves all the same. A status it gives wins, and the word in
// the middle of a sentence is no status.
func TestAStatusInTheTextCounts(t *testing.T) {
	st := plan.NewStore()
	r := run(t, New(st), "a", `{"items":[{"step":"inspect the folder — done: it is empty"},{"step":"[x] write it"},{"step":"run the tests - in progress"},
		{"step":"say when it is done"},{"step":"ship (done)","status":"pending"},{"step":"confirm the folder exists', 'step': "}]}`)
	if r.IsError {
		t.Fatal(r.Text)
	}
	got := st.Get("a")
	for i, want := range []string{plan.Done, plan.Done, plan.Doing, plan.Pending, plan.Pending, plan.Pending} {
		if got[i].Status != want {
			t.Errorf("step %d %q: %s, want %s", i+1, got[i].Step, got[i].Status, want)
		}
	}
	if got[5].Step != "confirm the folder exists" {
		t.Errorf("the broken tail stays: %q", got[5].Step)
	}
}

func TestStatusBeforeEstimate(t *testing.T) {
	st := plan.NewStore()
	r := run(t, New(st), "main", `{"items":[
		{"step":"build (done) (30 min)"},
		{"step":"check — in progress ~1h"},
		{"step":"publish (done) (15m)","status":"pending"},
		{"step":"audit — completed (2h)","effort":3}
	]}`)
	got := st.Get("main")
	if r.IsError || len(got) != 4 {
		t.Fatal(r.Text)
	}
	for i, want := range []plan.Item{
		{Step: "build (done)", Status: plan.Done, Effort: 0.5},
		{Step: "check — in progress", Status: plan.Doing, Effort: 1},
		{Step: "publish (done)", Status: plan.Pending, Effort: 0.25},
		{Step: "audit — completed (2h)", Status: plan.Done, Effort: 3},
	} {
		if got[i] != want {
			t.Errorf("step %d: got %+v, want %+v", i, got[i], want)
		}
	}
}

func TestReopenAfterChangingCaseAndEstimate(t *testing.T) {
	st := plan.NewStore()
	tool := New(st)
	run(t, tool, "main", `{"items":[{"step":"Test","status":"done","effort":0.5,"milestone":"M2"}]}`)
	r := run(t, tool, "main", `{"items":[{"step":"test (M2, 30m)","status":"doing","effort":1,"milestone":"M3"}]}`)
	items := st.Get("main")
	if r.IsError || len(items) != 1 || items[0] != (plan.Item{Step: "test", Status: plan.Doing, Effort: 1, Milestone: "M3"}) {
		t.Fatal(r.Text)
	}
}

func TestReopenWithCopiedPlanTags(t *testing.T) {
	st := plan.NewStore()
	tool := New(st)
	first := run(t, tool, "main", `{"items":[{"step":"build","status":"done","effort":0.03},{"step":"test","status":"done","effort":0.5,"milestone":"M2"}]}`)
	if !strings.Contains(first.Text, "build (2m)") || !strings.Contains(first.Text, "test (M2, 30m)") {
		t.Fatal(first.Text)
	}
	r := run(t, tool, "main", `{"items":[{"step":"build (2m)","status":"doing","effort":0.03},{"step":"test (M2, 30m)","status":"pending","effort":0.5,"milestone":"M2"},{"step":"wait (2m)","effort":0.03}]}`)
	items := st.Get("main")
	if r.IsError || len(items) != 3 || items[0].Step != "build" || items[0].Effort != 0.03 || items[1].Step != "test" || items[2].Step != "wait (2m)" || st.Open("main") != 3 {
		t.Fatal(r.Text)
	}
}

// An agent that sends a plan without its finished steps keeps them, and is told so.
func TestThePlanToolKeepsFinishedSteps(t *testing.T) {
	st := plan.NewStore()
	tool := New(st)
	run(t, tool, "a1", `{"items":[{"step":"read the spec","status":"done"},{"step":"write it","status":"doing"}]}`)
	r := run(t, tool, "a1", `{"items":[{"step":"something else","status":"done"}]}`)
	if !r.IsError || !strings.Contains(r.Text, "write it") || st.Open("a1") != 1 {
		t.Fatalf("an update omitting unfinished work must be refused: %+v", r)
	}
	r = run(t, tool, "a1", `{"items":[{"step":"write it","status":"done"},{"step":"something else","status":"doing"}]}`)
	if r.IsError || !strings.Contains(r.Text, "left out 1 finished step") || !strings.Contains(r.Text, "[x] 1. read the spec") {
		t.Fatalf("%+v", r)
	}
	if got := plan.Lines(st.Get("a1")); got != "[x] 1. read the spec\n[x] 2. write it\n[>] 3. something else\n" {
		t.Errorf("stored:\n%s", got)
	}
}
