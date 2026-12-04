package research

import (
	"strings"
	"testing"
)

// A research-first run does not hold up the build: its goal and its brief start children on the groundwork no finding can
// change, and its pages are written one child each.
func TestKickoffKeepsTheBuildersBuilding(t *testing.T) {
	r := &Run{Slug: "app", Question: "An app", Project: "Build an app.", Mode: ModeKickoff, Depth: "quick"}
	goal := Objective(r, "Build an app.", "")
	if !strings.Contains(goal, "Child agents the research does not need start at once") {
		t.Errorf("the goal holds the build for the research:\n%s", goal)
	}
	brief := Brief(r)
	for _, want := range []string{"**Builders**", "one writer per page: start a child for each page"} {
		if !strings.Contains(brief, want) {
			t.Errorf("the brief lacks %q", want)
		}
	}
	r.Mode = ModeReport
	if b := Brief(r); strings.Contains(b, "**Builders**") {
		t.Error("a report run has builders")
	}
}

// Every page goes through the research tool: no agent of a report run is started on a kind of work that gives it a worktree, whose
// files would be merged into the project and which the harness sends back to work when it changed none.
func TestReportAgentsAreNotGivenWritingWork(t *testing.T) {
	r := &Run{Slug: "q", Question: "A question", Mode: ModeReport, Depth: "standard"}
	b := Brief(r)
	for _, kind := range []string{"`docs`", "`code`", "`test`"} {
		if strings.Contains(b, kind) {
			t.Errorf("the brief starts agents on %s:\n%s", kind, b)
		}
	}
}

// Quick research is quick: one short round, one to three pages, and no fact-check round in its brief, its milestones or its goal;
// standard research keeps its fact-checkers.
func TestQuickResearchHasNoFactCheckRound(t *testing.T) {
	r := &Run{Slug: "app", Question: "An app", Project: "Build an app.", Mode: ModeKickoff, Depth: "quick"}
	brief, goal := Brief(r), Objective(r, "Build an app.", "")
	for _, no := range []string{"Fact-check", "Fact-checkers", "every page fact-checked"} {
		if strings.Contains(brief, no) || strings.Contains(goal, no) {
			t.Errorf("quick research mentions %q", no)
		}
	}
	if !strings.Contains(brief, "no fact-check round") || !strings.Contains(brief, "### 4. Publish") {
		t.Errorf("quick brief:\n%s", brief)
	}
	r.Depth = "standard"
	if b := Brief(r); !strings.Contains(b, "Fact-checkers") || !strings.Contains(b, "### 5. Fact-check") {
		t.Errorf("standard brief lost its fact-check:\n%s", b)
	}
}

// A report run's goal names its run, so the harness judges it from the ledger; a kickoff run's goal is also the project's and names
// none. Its brief says the bars end the run and that no child is started without a listed problem.
func TestReportGoalNamesItsRunAndTheBriefEndsAtTheBars(t *testing.T) {
	r := &Run{Slug: "agent-memory", Question: "How do agents remember?", Mode: ModeReport, Depth: "standard"}
	for _, spec := range []string{"", "/work/app/.sleipnir/research/agent-memory/BRIEF.md"} {
		if got := ObjectiveSlug(Objective(r, "", spec)); got != "agent-memory" {
			t.Errorf("spec %q: the goal names run %q", spec, got)
		}
	}
	brief := Brief(r)
	for _, want := range []string{"## When the run ends", "start no more and give the others no new turn", "The ledger decides"} {
		if !strings.Contains(brief, want) {
			t.Errorf("the brief lacks %q", want)
		}
	}
	k := &Run{Slug: "app", Question: "An app", Project: "Build an app.", Mode: ModeKickoff, Depth: "quick"}
	if got := ObjectiveSlug(Objective(k, "Build an app.", "")); got != "" {
		t.Errorf("a kickoff goal names run %q", got)
	}
	if strings.Contains(Brief(k), "The ledger decides") {
		t.Error("a kickoff brief says its ledger decides the goal")
	}
}
