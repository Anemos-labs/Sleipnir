package delivery

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/anemos-labs/sleipnir/internal/perm"
	"github.com/anemos-labs/sleipnir/internal/skills/mdfile"
)

type githubFake struct {
	pr                     pull
	threads, summary, runs string
	calls                  []string
	mergeErr               error
	queued, stuck          bool // the PR is in a merge queue; dequeueing it does not take it out
}

func (f *githubFake) exec(_ context.Context, name string, args ...string) ([]byte, error) {
	c := name + " " + strings.Join(args, " ")
	f.calls = append(f.calls, c)
	if name == "gh" && len(args) >= 3 && args[0] == "pr" && args[1] == "view" && strings.HasPrefix(args[2], "--") && slices.Contains(args, "--repo") {
		return []byte("argument required when using the --repo flag"), errors.New("missing PR selector")
	}
	if slices.Contains(args, "--slurp") {
		return nil, errors.New("unknown flag: --slurp")
	}
	switch {
	case strings.HasPrefix(c, "git for-each-ref"):
		return []byte("origin\n"), nil
	case strings.HasPrefix(c, "git remote get-url"):
		return []byte("https://github.com/owner/repo\n"), nil
	case strings.HasPrefix(c, "git config"):
		return nil, nil
	case c == "git rev-parse HEAD":
		return []byte(f.pr.HeadRefOid), nil
	case c == "git symbolic-ref --quiet --short HEAD":
		return []byte("codex/delivery-fix\n"), nil
	case strings.Contains(c, "comments,reviews"):
		if f.summary == "" {
			return []byte(`{"comments":[],"reviews":[]}`), nil
		}
		return []byte(f.summary), nil
	case strings.Contains(c, "pr list"):
		return []byte(f.pr.URL), nil
	case strings.Contains(c, "pr view") && strings.HasSuffix(c, "--jq .baseRefName"):
		return []byte(f.pr.BaseRefName + "\n"), nil
	case strings.HasSuffix(c, "--jq .id"):
		return []byte("PR_1\n"), nil
	case strings.Contains(c, "api graphql") && strings.Contains(c, "isInMergeQueue"):
		if f.queued {
			return []byte(`{"id":"PR_1","state":"OPEN","isInMergeQueue":true,"autoMergeRequest":null}`), nil
		}
		return []byte(`{"id":"PR_1","state":"OPEN","isInMergeQueue":false,"autoMergeRequest":null}`), nil
	case strings.Contains(c, "dequeuePullRequest"):
		if !f.stuck {
			f.queued = false
		}
		return []byte(`{}`), nil
	case strings.Contains(c, "pr view"):
		return json.Marshal(f.pr)
	case strings.Contains(c, "api graphql"):
		if f.threads == "" {
			return []byte(`{"data":{"repository":{"pullRequest":{"reviewThreads":{"nodes":[],"pageInfo":{"hasNextPage":false}}}}}}`), nil
		}
		return []byte(f.threads), nil
	case strings.Contains(c, "squashMergeAllowed"):
		return []byte(`{"mergeCommitAllowed":true}`), nil
	case strings.Contains(c, "defaultBranchRef"):
		return []byte("main\n"), nil
	case strings.Contains(c, "repo view"):
		return []byte("owner/repo\n"), nil
	case strings.Contains(c, "pr merge"):
		return nil, f.mergeErr
	case strings.Contains(c, "run list"):
		if f.runs == "" {
			return []byte(`[]`), nil
		}
		return []byte(f.runs), nil
	}
	return nil, errors.New("unexpected command: " + c)
}

func setup(t *testing.T, options Options) (*Controller, *githubFake) {
	t.Helper()
	f := &githubFake{pr: pull{Number: 4, URL: "https://github.com/owner/repo/pull/4", HeadRefOid: "head-a", State: "OPEN", MergeStateStatus: "CLEAN"}}
	f.pr.BaseRefName = "main"
	f.pr.HeadRepository = &struct{ Name string }{"repo"}
	f.pr.HeadRepositoryOwner = &struct{ Login string }{"owner"}
	c := &Controller{Path: filepath.Join(t.TempDir(), "delivery.json"), Exec: f.exec}
	if err := c.Start("repair cache", options); err != nil {
		t.Fatal(err)
	}
	return c, f
}

func TestReviewAttribution(t *testing.T) {
	c, f := setup(t, Options{AutoFix: true})
	f.summary = `{"reviews":[{"author":{"login":"reviewer"},"state":"COMMENTED","submittedAt":"2026-01-01T12:00:00Z","body":"Check timing"}],
		"comments":[{"author":{"login":"maintainer"},"url":"https://example.org/comment","body":"Fixed"},{"author":null,"body":"Still relevant"}]}`
	d, err := c.Step(t.Context())
	if err != nil || !d.AssessReview {
		t.Fatalf("review assessment: %+v, %v", d, err)
	}
	for _, want := range []string{"@reviewer COMMENTED 2026-01-01T12:00:00Z\nCheck timing", "@maintainer https://example.org/comment\nFixed", "Still relevant"} {
		if !strings.Contains(d.Prompt, want) {
			t.Errorf("missing attribution or feedback: %q", want)
		}
	}
}

func TestChangeStackReviewLinks(t *testing.T) {
	const link = "https://app.coderabbit.ai/change-stack/org/repo/pull/12/overview"
	const other = "https://example.org/docs?scope=public"
	for _, inline := range []bool{false, true} {
		c, f := setup(t, Options{AutoFix: true})
		body := "[Risk](" + link + "?scope=example#details) Check retries. " + other
		if inline {
			f.threads = `{"data":{"repository":{"pullRequest":{"reviewThreads":{"nodes":[{"id":"one","comments":{"nodes":[{"body":"` + body + `"}]}}],"pageInfo":{"hasNextPage":false}}}}}}`
		} else {
			f.summary = `{"comments":[{"author":{"login":"coderabbitai"},"body":"` + body + `"}]}`
		}
		d, err := c.Step(t.Context())
		if err != nil || !d.AssessReview || strings.Contains(d.Prompt, "scope=example") || !strings.Contains(d.Prompt, "[Risk]("+link+") Check retries. "+other) {
			t.Errorf("inline=%v: expected clean link and intact feedback, phase=%s err=%v", inline, d.Phase, err)
		}
	}
}

func TestReviewCapacityNotice(t *testing.T) {
	data, err := os.ReadFile("testdata/capacity.txt")
	if err != nil {
		t.Fatal(err)
	}
	notice := string(data)
	single := strings.NewReplacer("all 2 included reviews", "the included review", "2 reviews per hour", "1 review per hour").Replace(notice)
	for _, tc := range []struct{ author, body, want string }{
		{"coderabbitai", strings.Replace(notice, "<!-- end", "> Check the timeout handling\n<!-- end", 1), "Check the timeout handling"},
		{"coderabbitai", strings.Replace(notice, "## Review limit reached", "## Review limit reached\n> Check the timeout handling", 1), "Check the timeout handling"},
		{"coderabbitai", notice, ""},
		{"coderabbitai", single, ""},
		{"coderabbitai", strings.Replace(single, "1 review per hour.", "1 review per hour. Check the retry.", 1), "Check the retry"},
		{"reviewer", notice, "Review limit reached"},
		{"coderabbitai", notice + "\nCheck the timeout", "Check the timeout"},
		{"coderabbitai", strings.Split(notice, "<!-- end")[0], "Review limit reached"},
	} {
		c, f := setup(t, Options{AutoFix: true, AutoMerge: true})
		body, _ := json.Marshal(tc.body)
		f.summary = `{"comments":[{"author":{"login":"` + tc.author + `"},"body":` + string(body) + `}]}`
		d, err := c.Step(t.Context())
		if err != nil || d.AssessReview != (tc.want != "") || !strings.Contains(d.Prompt, tc.want) || (tc.want == "" && d.Prompt != "") {
			t.Fatalf("%s want %q, got phase %q, assess=%v, err=%v", tc.author, tc.want, d.Phase, d.AssessReview, err)
		}
	}
}

func TestProcessingNoticeBeforeReviewCheckAppears(t *testing.T) {
	c, f := setup(t, Options{AutoFix: true, AutoMerge: true})
	f.summary = `{"comments":[{"author":{"login":"coderabbitai"},"body":"> Currently processing new changes in this PR."}]}`
	if err := json.Unmarshal([]byte(`[{"name":"build","status":"QUEUED"}]`), &f.pr.StatusCheckRollup); err != nil {
		t.Fatal(err)
	}
	d, err := c.Step(t.Context())
	if err != nil || d.AssessReview || d.Prompt != "" || d.Phase != "checking" {
		t.Fatalf("premature review before check registration: phase=%s assess=%v err=%v", d.Phase, d.AssessReview, err)
	}
	// A repository without a dedicated review check must still assess the comment.
	f.pr.StatusCheckRollup[0].Status = "COMPLETED"
	f.pr.StatusCheckRollup[0].Conclusion = "SUCCESS"
	d, err = c.Step(t.Context())
	if err != nil || !d.AssessReview || !strings.Contains(d.Prompt, "Currently processing") {
		t.Fatalf("stale notice stalled delivery: %+v, %v", d, err)
	}
}

func TestReviewWaitsForCodeRabbitProcessing(t *testing.T) {
	c, f := setup(t, Options{AutoFix: true, AutoMerge: true})
	f.summary = `{"comments":[{"author":{"login":"coderabbitai"},"body":"> Currently processing new changes in this PR. This may take a few minutes, please wait..."}]}`
	if err := json.Unmarshal([]byte(`[{"name":"coderabbit-gate","status":"IN_PROGRESS"},{"name":"build","status":"QUEUED"}]`), &f.pr.StatusCheckRollup); err != nil {
		t.Fatal(err)
	}
	d, err := c.Step(t.Context())
	if err != nil || d.AssessReview || d.Prompt != "" || d.Phase != "checking" {
		t.Fatalf("processing notice triggered work: %+v, %v", d, err)
	}
	notice := f.summary
	// The expanded processing notice carries the same run metadata as the
	// rate-limit template, without its block quotes.
	fixture, err := os.ReadFile("testdata/capacity.txt")
	if err != nil {
		t.Fatal(err)
	}
	_, config, _ := strings.Cut(string(fixture), "> Run configuration\n")
	config, _, _ = strings.Cut(config, "<!-- end of auto-generated comment")
	body := "> [!NOTE]\n> \n> \n> Currently processing new changes in this PR. This may take a few minutes, please wait...\n\nReview info\n\nRun configuration\n\n" + strings.ReplaceAll(config, "> ", "")
	encoded, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	f.summary = `{"comments":[{"author":{"login":"coderabbitai"},"body":` + string(encoded) + `}]}`
	d, err = c.Step(t.Context())
	if err != nil || d.AssessReview || d.Phase != "checking" {
		t.Fatalf("expanded notice triggered work: %+v, %v", d, err)
	}
	for _, tc := range []struct{ summary, gate, build, want string }{
		{`{"comments":[{"author":{"login":"coderabbitai"},"body":"Final finding"}]}`, "", "", "Final finding"},
		{strings.Replace(notice, "coderabbitai", "reviewer", 1), "", "", "Currently processing"},
		{strings.Replace(notice, "> Currently", `Fix the timeout.\n> Currently`, 1), "", "", "Fix the timeout"},
		{strings.Replace(notice, "wait...", `wait...\nFix the retry.`, 1), "", "", "Fix the retry"},
		{notice, "SUCCESS", "", "Currently processing"},
		{notice, "", "FAILURE", "build: FAILURE"},
	} {
		f.summary = tc.summary
		f.pr.StatusCheckRollup[0].Conclusion = tc.gate
		f.pr.StatusCheckRollup[1].Conclusion = tc.build
		d, err = c.Step(t.Context())
		if err != nil || !d.AssessReview || !strings.Contains(d.Prompt, tc.want) {
			t.Fatalf("missed %q: %+v, %v", tc.want, d, err)
		}
	}
}

func TestReviewPromptIdentifiesReviewedCommit(t *testing.T) {
	c, f := setup(t, Options{AutoFix: true})
	f.summary = `{"reviews":[
		{"state":"COMMENTED","commit":{"oid":"abcdef0123456789abcdef0123456789abcdef01"},"body":"Earlier finding"},
		{"state":"COMMENTED","commit":null,"body":"Unattributed finding"}
	]}`
	d, err := c.Step(t.Context())
	if err != nil || !d.AssessReview || !strings.Contains(d.Prompt, "reviewed commit abcdef0123456789abcdef0123456789abcdef01\nEarlier finding") || !strings.Contains(d.Prompt, "Unattributed finding") {
		t.Fatalf("review evidence: %q, %v", d.Prompt, err)
	}
}

func TestReviewIgnoresReactionsButRechecksClippedEdits(t *testing.T) {
	c, f := setup(t, Options{AutoFix: true})
	padding := strings.Repeat("x", 5000)
	check := func(middle, count string, want bool) {
		t.Helper()
		f.summary = `{"comments":[{"body":"` + padding + middle + padding + `","reactionGroups":[{"users":{"totalCount":` + count + `}}]}]}`
		d, err := c.Step(t.Context())
		if err != nil || d.AssessReview != want {
			t.Fatalf("assessment=%v, want %v: %v", d.AssessReview, want, err)
		}
	}
	check("original", "0", true)
	if err := c.RecordReview(`{"delivery_review":"clear"}`); err != nil {
		t.Fatal(err)
	}
	check("original", "1", false)
	check("new finding", "1", true)
}

func TestRepairSameObjectiveAndInspectBotSummaries(t *testing.T) {
	c, f := setup(t, Options{AutoFix: true, AutoMerge: true})
	f.summary = `{"comments":[{"body":"CodeRabbit: cache indexes lose their absolute offset","url":"https://example/comment"}]}`
	d, err := c.Step(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(d.Prompt, "repair cache") || !strings.Contains(d.Prompt, "CodeRabbit") || !strings.Contains(d.Prompt, "child agents") {
		t.Fatalf("missing repair context: %+v", d)
	}
	if strings.Contains(strings.Join(f.calls, "\n"), "pr merge") {
		t.Fatal("merged with findings")
	}
	if err := c.RecordReview(`{"delivery_review":"clear"}`); err != nil {
		t.Fatal(err)
	}
	d, err = c.Step(context.Background())
	if err != nil || d.Prompt != "" {
		t.Fatalf("unchanged summary repeatedly invoked model: %+v %v", d, err)
	}
	f.pr.HeadRefOid = "head-b"
	d, err = c.Step(context.Background())
	if err != nil || d.Prompt == "" {
		t.Fatalf("new head not reviewed: %+v %v", d, err)
	}
}

func TestPullStampTracksReruns(t *testing.T) {
	stamp := func(raw string) [32]byte {
		t.Helper()
		s, err := pullStamp([]byte(raw))
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	first := stamp(`{"statusCheckRollup":[{"name":"ci","detailsUrl":"run/1"},{"name":"lint"}]}`)
	if first != stamp(`{"statusCheckRollup":[{"name":"lint"},{"name":"ci","detailsUrl":"run/1"}]}`) {
		t.Fatal("changed stamp for reordered checks")
	}
	if first == stamp(`{"statusCheckRollup":[{"name":"lint"},{"name":"ci","detailsUrl":"run/2"}]}`) {
		t.Fatal("ignored rerun with the same check name")
	}
}

func TestStalledChecksIgnoreRollupOrder(t *testing.T) {
	c, f := setup(t, Options{AutoMerge: true})
	if err := json.Unmarshal([]byte(`[{"name":"build","status":"QUEUED"},{"name":"lint","status":"QUEUED"}]`), &f.pr.StatusCheckRollup); err != nil {
		t.Fatal(err)
	}
	if d, err := c.Step(t.Context()); err != nil || d.Phase != "checking" {
		t.Fatalf("initial checks: %s %v", d.Phase, err)
	}
	c.waitSince = time.Now().Add(-time.Hour)
	slices.Reverse(f.pr.StatusCheckRollup)
	if _, err := c.Step(t.Context()); err == nil || !strings.Contains(err.Error(), "no GitHub progress") {
		t.Fatalf("check order reset the wait: %v", err)
	}
	f.pr.StatusCheckRollup[0].Status = "IN_PROGRESS"
	if d, err := c.Step(t.Context()); err != nil || d.Phase != "checking" {
		t.Fatalf("started check should reset the wait: %s %v", d.Phase, err)
	}
}

func TestStalledCheckPausesOnlyAfterNoProgress(t *testing.T) {
	c, f := setup(t, Options{AutoMerge: true})
	f.pr.MergeStateStatus = "BLOCKED"
	ctx := context.Background()
	if _, err := c.Step(ctx); err != nil {
		t.Fatal(err)
	}
	c.waitSince = time.Now().Add(-time.Hour)
	f.pr.HeadRefOid = "new-head"
	if _, err := c.Step(ctx); err != nil {
		t.Fatal(err)
	}
	c.waitSince = time.Now().Add(-time.Hour)
	if _, err := c.Step(ctx); err == nil || !strings.Contains(err.Error(), "no GitHub progress") {
		t.Fatalf("stalled: %v", err)
	}
}

func TestFirstInlineReplyDoesNotReplayTopLevelComment(t *testing.T) {
	c, f := setup(t, Options{AutoFix: true})
	const comment = `{"comments":[{"body":"Check the release notes"}]`
	f.summary = comment + `}`
	if d, err := c.Step(t.Context()); err != nil || !d.AssessReview {
		t.Fatalf("initial assessment: %s, %v", d.Phase, err)
	}
	if err := c.RecordReview(`{"delivery_review":"blocked"}`); err != nil {
		t.Fatal(err)
	}
	f.summary = comment + `,"reviews":[{"state":"COMMENTED","body":""}]}`
	if d, err := c.Step(t.Context()); err != nil || d.AssessReview || d.Phase != "review blocked" {
		t.Fatalf("first empty review changed blocked verdict: %s, %v", d.Phase, err)
	}
}

func TestEmptyCommentReviewDoesNotReplaySummary(t *testing.T) {
	c, f := setup(t, Options{AutoFix: true})
	const prefix = `{"reviews":[{"body":"Earlier finding","state":"COMMENTED"}`
	f.summary = prefix + `]}`
	if d, err := c.Step(t.Context()); err != nil || !d.AssessReview {
		t.Fatalf("initial assessment: %s, %v", d.Phase, err)
	}
	if err := c.RecordReview(`{"delivery_review":"clear"}`); err != nil {
		t.Fatal(err)
	}
	for _, body := range []string{"", ` \r\n\t `} {
		f.summary = prefix + `,{"id":"reply","state":"COMMENTED","body":"` + body + `"}]}`
		if d, err := c.Step(t.Context()); err != nil || d.AssessReview {
			t.Fatalf("blank inline reply %q replayed review: %s, %v", body, d.Phase, err)
		}
	}
	f.summary = prefix + `,{"id":"reply","state":"COMMENTED","body":"New finding"}]}`
	if d, err := c.Step(t.Context()); err != nil || !d.AssessReview || !strings.Contains(d.Prompt, "New finding") {
		t.Fatalf("missed edited review: %s, %v", d.Phase, err)
	}
}

func TestInlineReviewKeepsTailAndTracksHiddenEdits(t *testing.T) {
	c, f := setup(t, Options{AutoFix: true})
	for _, edit := range []string{"first version", "second version"} {
		body := "Opening finding" + strings.Repeat("界", 7000) + edit + strings.Repeat("x", 5000) + "Closing recommendation"
		f.threads = `{"data":{"repository":{"pullRequest":{"reviewThreads":{"nodes":[{"id":"one","comments":{"nodes":[{"body":"` + body + `"}]}}],"pageInfo":{"hasNextPage":false}}}}}}`
		d, err := c.Step(t.Context())
		if err != nil || !d.AssessReview {
			t.Fatalf("missing assessment for %s: phase %s, %v", edit, d.Phase, err)
		}
		if !strings.Contains(d.Prompt, "Opening finding") || !strings.Contains(d.Prompt, "Closing recommendation") || strings.Contains(d.Prompt, edit) {
			t.Errorf("expected both ends and an omitted middle for %s", edit)
		}
		if err := c.RecordReview(`{"delivery_review":"blocked"}`); err != nil {
			t.Fatal(err)
		}
	}
}

func TestCombinedInlineReviewsKeepFinalThread(t *testing.T) {
	c, f := setup(t, Options{AutoFix: true})
	var threads []string
	for _, id := range []string{"first", "second", "third", "fourth", "fifth", "sixth", "seventh", "eighth", "ninth", "last"} {
		threads = append(threads, `{"id":"`+id+`","comments":{"nodes":[{"body":"`+strings.Repeat("界", 5000)+` advice for `+id+`"}]}}`)
	}
	f.threads = `{"data":{"repository":{"pullRequest":{"reviewThreads":{"nodes":[` + strings.Join(threads, ",") + `],"pageInfo":{"hasNextPage":false}}}}}}`
	d, err := c.Step(t.Context())
	if err != nil || !d.AssessReview {
		t.Fatalf("missing assessment: %s, %v", d.Phase, err)
	}
	_, evidence, ok := strings.Cut(d.Prompt, "Thread first:")
	if !ok || !strings.Contains(evidence, "advice for first") || !strings.Contains(evidence, "Thread last:") || !strings.Contains(evidence, "advice for last") {
		t.Error("combined review lost its first or final finding")
	}
	if strings.Count(evidence, "middle truncated") != 1 || len([]rune(evidence)) > 24100 {
		t.Error("expected bounded evidence with a visible omission marker")
	}
	if err := c.RecordReview(`{"delivery_review":"blocked"}`); err != nil {
		t.Fatal(err)
	}
	f.threads = strings.Replace(f.threads, "advice for fifth", "revised advice for fifth", 1)
	if next, err := c.Step(t.Context()); err != nil || !next.AssessReview || next.Prompt != d.Prompt {
		t.Fatalf("edit outside the excerpt should trigger reassessment without changing the prompt: %s, %v", next.Phase, err)
	}
}

func TestInlineResolutionRestartsWaitWithoutAutoFix(t *testing.T) {
	c, f := setup(t, Options{AutoMerge: true})
	for _, resolved := range []string{"false", "true"} {
		f.threads = `{"data":{"repository":{"pullRequest":{"reviewThreads":{"nodes":[{"id":"one","isResolved":` + resolved + `},{"id":"two"}],"pageInfo":{"hasNextPage":false}}}}}}`
		if d, err := c.Step(context.Background()); err != nil || d.Phase != "repairing" || d.AssessReview {
			t.Fatalf("resolved=%s: %+v %v", resolved, d, err)
		}
		c.waitSince = time.Now().Add(-time.Hour)
	}
	if _, err := c.Step(context.Background()); err == nil || !strings.Contains(err.Error(), "no GitHub progress") {
		t.Fatalf("unchanged thread: %v", err)
	}
}

func TestMissingMergeRequestStopsPolling(t *testing.T) {
	for _, status := range []string{"CLEAN", "BLOCKED"} {
		t.Run(status, func(t *testing.T) {
			c, f := setup(t, Options{AutoMerge: true})
			ctx := context.Background()
			if _, err := c.Step(ctx); err != nil {
				t.Fatal(err)
			}
			c.State.SettledAt = time.Now().Add(-2 * time.Minute)
			c.State.MergeEnabled = true
			f.queued = true
			if d, err := c.Step(ctx); err != nil || d.Phase != "merging" {
				t.Fatalf("queued: %+v %v", d, err)
			}
			f.pr.MergeStateStatus = status
			f.queued = false
			if d, err := c.Step(ctx); err == nil || !strings.Contains(err.Error(), "no longer pending") || c.State.MergeEnabled {
				t.Fatalf("lost request: %+v %v", d, err)
			}
			if strings.Contains(strings.Join(f.calls, "\n"), "--auto ") {
				t.Fatal("silently re-enabled a cancelled merge")
			}
		})
	}
}

func TestMergeMatchesHeadAndUsesAllowedMethod(t *testing.T) {
	c, f := setup(t, Options{AutoMerge: true})
	if _, err := c.Step(context.Background()); err != nil {
		t.Fatal(err)
	}
	c.State.SettledAt = time.Now().Add(-2 * time.Minute)
	d, err := c.Step(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if d.Done || d.Phase != "merging" {
		t.Fatalf("merge request is not completion: %+v", d)
	}
	if !strings.Contains(strings.Join(f.calls, "\n"), "--auto --merge --match-head-commit head-a") {
		t.Fatalf("unsafe merge command: %v", f.calls)
	}
	saved, err := Load(c.Path, f.exec)
	if err != nil || !saved.State.MergeEnabled {
		t.Fatalf("merge intent not durable: %+v %v", saved, err)
	}
	if err := saved.Pause(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(f.calls, "\n"), "--disable-auto") || saved.State.MergeEnabled || saved.State.Phase != "paused" {
		t.Fatal("pause failed to revoke merge")
	}
}

func TestRepairIdentifiesFailedActionsJob(t *testing.T) {
	c, f := setup(t, Options{AutoFix: true})
	const job = "https://github.com/owner/repo/actions/runs/123/job/456"
	if err := json.Unmarshal([]byte(`[
		{"name":"build","conclusion":"FAILURE","detailsUrl":"`+job+`?extra=private#logs"},
		{"name":"lint","conclusion":"FAILURE","detailsUrl":"https://github.com/other/repo/actions/runs/123/job/999"},
		{"name":"test","conclusion":"FAILURE","detailsUrl":"https://outside.example/report"}
	]`), &f.pr.StatusCheckRollup); err != nil {
		t.Fatal(err)
	}
	d, err := c.Step(t.Context())
	if err != nil || !d.AssessReview || !strings.Contains(d.Prompt, "build: FAILURE "+job) || !strings.Contains(d.Prompt, "lint: FAILURE") || !strings.Contains(d.Prompt, "test: FAILURE") {
		t.Fatalf("missing job or failure: %+v, %v", d, err)
	}
	for _, unwanted := range []string{"private", "#logs", "other/repo", "outside.example"} {
		if strings.Contains(d.Prompt, unwanted) {
			t.Errorf("unexpected URL component %q", unwanted)
		}
	}
}

func TestCancelledActionsReplacement(t *testing.T) {
	const runs = `[
		{"databaseId":124,"workflowDatabaseId":7,"number":11,"headSha":"head-a","headBranch":"topic","event":"pull_request","status":"completed","conclusion":"success","updatedAt":"2026-01-01T12:01:00Z"},
		{"databaseId":123,"workflowDatabaseId":7,"number":10,"headSha":"head-a","headBranch":"topic","event":"pull_request","status":"completed","conclusion":"cancelled","updatedAt":"2026-01-01T12:00:00Z"}]`
	for _, tc := range []struct {
		name, metadata string
		replaced       bool
	}{
		{"newer success", runs, true},
		{"later cancelled rerun", strings.Replace(runs, "12:00:00", "12:02:00", 1), false},
		{"older success", strings.Replace(runs, `"number":11`, `"number":9`, 1), false},
		{"different workflow", strings.Replace(runs, `"workflowDatabaseId":7`, `"workflowDatabaseId":8`, 1), false},
		{"different head", strings.Replace(runs, "head-a", "head-b", 1), false},
		{"incomplete lookup", `[]`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, f := setup(t, Options{AutoFix: true, AutoMerge: true})
			f.pr.HeadRefName = "topic"
			f.runs = tc.metadata
			if err := json.Unmarshal([]byte(`[
				{"name":"title","status":"COMPLETED","conclusion":"SUCCESS","detailsUrl":"https://github.com/owner/repo/actions/runs/124/job/222"},
				{"name":"title","status":"COMPLETED","conclusion":"CANCELLED","detailsUrl":"https://github.com/owner/repo/actions/runs/123/job/111"}
			]`), &f.pr.StatusCheckRollup); err != nil {
				t.Fatal(err)
			}
			d, err := c.Step(t.Context())
			if err != nil || d.AssessReview == tc.replaced || (tc.replaced && c.State.SettledAt.IsZero()) {
				t.Fatalf("phase=%s assessment=%v, err=%v", d.Phase, d.AssessReview, err)
			}
		})
	}
}

func TestRepairWaitsForChangedChecks(t *testing.T) {
	for _, summary := range []string{"", `{"comments":[{"body":"Review"}]}`} {
		c, f := setup(t, Options{AutoFix: true, AutoMerge: true})
		f.summary = summary
		if err := json.Unmarshal([]byte(`[{"name":"CI","conclusion":"CANCELLED"}]`), &f.pr.StatusCheckRollup); err != nil {
			t.Fatal(err)
		}
		for i, verdict := range []string{"clear", "blocked", "invalid"} {
			d, err := c.Step(context.Background())
			if err != nil || !d.AssessReview || d.Prompt == "" || d.ReadOnly {
				t.Fatalf("missing assessment: %+v, %v", d, err)
			}
			if err := c.RecordReview(`{"delivery_review":"` + verdict + `"}`); err != nil {
				t.Fatal(err)
			}
			d, err = c.Step(context.Background())
			if err != nil || d.Prompt != "" || d.Done || c.State.MergeEnabled || !c.State.SettledAt.IsZero() {
				t.Fatalf("unchanged failure after %s: %+v, %v", verdict, d, err)
			}
			f.pr.StatusCheckRollup[0].Conclusion = []string{"FAILURE", "TIMED_OUT", "SUCCESS"}[i]
		}
	}
}

func TestFailedChecksRevokePendingMergeAndDoNotCallModelWhenFixDisabled(t *testing.T) {
	c, f := setup(t, Options{AutoMerge: true})
	c.State.MergeEnabled = true
	json.Unmarshal([]byte(`[{"name":"CI","conclusion":"FAILURE"}]`), &f.pr.StatusCheckRollup)
	d, err := c.Step(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if d.Done || d.Prompt != "" || d.Wait <= 0 || c.State.MergeEnabled {
		t.Fatalf("failed checks: %+v %+v", d, c.State)
	}
}

func TestReleaseEvidenceLimitations(t *testing.T) {
	const start = `{"data":{"repository":{"releases":{"nodes":[{"tagName":"v1","publishedAt":"today","tagCommit":{"oid":"sha"},"releaseAssets":{"totalCount":1,"nodes":[`
	const end = `]}}]}}}}`
	for _, tc := range []struct {
		body string
		err  error
		want string
	}{
		{"", errors.New("delivery permission denied: private details"), "do not retry"},
		{`{"errors":[{}]}`, nil, "lookup unavailable"},
		{start + end, nil, "incomplete"},
		{start + `{"name":"` + strings.Repeat("x", 16001) + `","size":3}` + end, nil, "too large"},
		{`{"data":{"repository":{"releases":{"nodes":[]}}}}`, nil, "no matching"},
	} {
		c := Controller{Exec: func(context.Context, string, ...string) ([]byte, error) { return []byte(tc.body), tc.err }}
		c.State.Repo = "owner/repo"
		if got := c.publishedReleases(t.Context(), "sha"); !strings.Contains(got, tc.want) || strings.Contains(got, "private details") {
			t.Errorf("want %q, got %.100s", tc.want, got)
		}
	}
}

func TestReleasePromptIncludesOnlyPublishedMergeAssets(t *testing.T) {
	c, f := setup(t, Options{AutoMerge: true})
	f.pr.State, f.pr.MergeCommit.Oid = "MERGED", "merged-sha"
	f.runs = `[{"name":"ci","url":"ci-link","status":"completed","conclusion":"success","headSha":"merged-sha"}]`
	c.Exec = func(ctx context.Context, name string, args ...string) ([]byte, error) {
		if strings.Contains(strings.Join(args, " "), "tagCommit") {
			return []byte(`{"data":{"repository":{"releases":{"nodes":[
			{"tagName":"wrong","publishedAt":"today","tagCommit":{"oid":"other"},"releaseAssets":{"totalCount":1,"nodes":[{"name":"other.zip","size":42}]}},
			{"tagName":"draft","isDraft":true,"publishedAt":"today","tagCommit":{"oid":"merged-sha"},"releaseAssets":{"totalCount":1,"nodes":[{"name":"draft.zip","size":42}]}},
			{"tagName":"v1.2.3","publishedAt":"today","tagCommit":{"oid":"merged-sha"},"releaseAssets":{"totalCount":1,"nodes":[{"name":"app.zip","size":42}]}}
		]}}}}`), nil
		}
		return f.exec(ctx, name, args...)
	}
	if _, err := c.Step(t.Context()); err != nil {
		t.Fatal(err)
	}
	c.State.SettledAt = time.Now().Add(-2 * time.Minute)
	d, err := c.Step(t.Context())
	if err != nil || !d.AssessRelease || d.Done || !strings.Contains(d.Prompt, "ci-link") || !strings.Contains(d.Prompt, "v1.2.3") || !strings.Contains(d.Prompt, "app.zip") || strings.Contains(d.Prompt, "draft.zip") || strings.Contains(d.Prompt, "other.zip") {
		t.Fatalf("release assessment: %+v %v", d, err)
	}
}

func TestClosedPRClearsMergeIntentWithoutRevocation(t *testing.T) {
	c, f := setup(t, Options{AutoMerge: true})
	c.State.PR, c.State.Head, c.State.MergeEnabled = f.pr.URL, f.pr.HeadRefOid, true
	if err := c.Save(); err != nil {
		t.Fatal(err)
	}
	f.pr.State = "CLOSED"
	if _, err := c.Step(t.Context()); err == nil || !strings.Contains(err.Error(), "closed without merging") {
		t.Fatalf("expected closure, got %v", err)
	}
	restarted, err := Load(c.Path, f.exec)
	if err != nil {
		t.Fatal(err)
	}
	if restarted.State.MergeEnabled {
		t.Fatal("closed PR retained a pending merge after restart")
	}
	if strings.Contains(strings.Join(f.calls, "\n"), "--disable-auto") {
		t.Fatal("attempted to revoke a closed PR")
	}
}

func TestRestartDuringFirstPostMergeLookup(t *testing.T) {
	c, f := setup(t, Options{AutoMerge: true})
	c.State.PR, c.State.Head, c.State.MergeEnabled = f.pr.URL, f.pr.HeadRefOid, true
	if err := c.Save(); err != nil {
		t.Fatal(err)
	}
	f.pr.State, f.pr.MergeCommit.Oid = "MERGED", "merged-sha"
	interrupted := errors.New("workflow lookup interrupted")
	c.Exec = func(ctx context.Context, name string, args ...string) ([]byte, error) {
		if name == "gh" && len(args) >= 2 && args[0] == "run" && args[1] == "list" {
			restarted, err := Load(c.Path, f.exec)
			if err != nil {
				t.Fatal(err)
			}
			if restarted.State.MergeEnabled || restarted.State.PR != f.pr.URL {
				t.Errorf("restart during workflow lookup: PR=%q mergeEnabled=%v", restarted.State.PR, restarted.State.MergeEnabled)
			}
			return nil, interrupted
		}
		return f.exec(ctx, name, args...)
	}
	if _, err := c.Step(t.Context()); !errors.Is(err, interrupted) {
		t.Fatalf("expected workflow lookup error, got %v", err)
	}
}

func TestPauseAfterMerge(t *testing.T) {
	for _, observed := range []bool{true, false} {
		c, f := setup(t, Options{AutoMerge: true})
		c.State.PR, c.State.MergeEnabled = f.pr.URL, true
		f.pr.State, f.pr.MergeCommit.Oid = "MERGED", "merged-sha"
		f.mergeErr = errors.New("merged pull requests reject cancellation")
		if observed {
			if _, err := c.Step(t.Context()); err != nil {
				t.Fatal(err)
			}
		}
		if err := c.Pause(t.Context()); err != nil {
			t.Errorf("observed=%v: %v", observed, err)
			continue
		}
		if observed && strings.Contains(strings.Join(f.calls, "\n"), "--disable-auto") {
			t.Error("attempted revocation during release verification")
		}
		saved, err := Load(c.Path, f.exec)
		if err != nil || saved.State.MergeEnabled || saved.State.Phase != "paused" {
			t.Fatalf("stale intent after pause: %+v %v", saved, err)
		}
	}
}

func TestWorkflowOrderDoesNotRestartReleaseVerification(t *testing.T) {
	c, f := setup(t, Options{AutoMerge: true})
	f.pr.State, f.pr.MergeCommit.Oid = "MERGED", "merged-sha"
	const ci = `{"name":"ci","status":"completed","conclusion":"success","headSha":"merged-sha"}`
	const release = `{"name":"release","status":"completed","conclusion":"success","headSha":"merged-sha"}`
	f.runs = "[" + ci + "," + release + "]"
	if _, err := c.Step(t.Context()); err != nil {
		t.Fatal(err)
	}
	c.State.SettledAt = time.Now().Add(-2 * time.Minute)
	f.runs = "[" + release + "," + ci + "]"
	if d, err := c.Step(t.Context()); err != nil || !d.AssessRelease {
		t.Fatalf("reordered runs restarted verification: %s, %v", d.Phase, err)
	}
	f.runs = strings.Replace(f.runs, "success", "skipped", 1)
	if d, err := c.Step(t.Context()); err != nil || d.AssessRelease || d.Done {
		t.Fatalf("changed result did not restart verification: %s, %v", d.Phase, err)
	}
}

func TestPendingWorkflowDoesNotHidePostMergeFailure(t *testing.T) {
	c, f := setup(t, Options{AutoMerge: true})
	f.pr.State, f.pr.MergeCommit.Oid = "MERGED", "merged-sha"
	f.runs = `[{"name":"release","status":"in_progress","headSha":"merged-sha"},
		{"name":"ci","status":"completed","conclusion":"failure","headSha":"merged-sha","url":"https://example.com/failed-run"}]`
	if _, err := c.Step(t.Context()); err == nil || !strings.Contains(err.Error(), "ci https://example.com/failed-run") {
		t.Fatalf("expected the failed CI run despite pending release, got %v", err)
	}
}

func TestPendingReleaseDoesNotResetStallTimer(t *testing.T) {
	c, f := setup(t, Options{AutoMerge: true})
	f.pr.State, f.pr.MergeCommit.Oid = "MERGED", "merged-sha"
	f.runs = `[{"name":"ci","status":"completed","conclusion":"success","headSha":"merged-sha"}]`
	if _, err := c.Step(t.Context()); err != nil {
		t.Fatal(err)
	}
	c.State.SettledAt = time.Now().Add(-2 * time.Minute)
	if d, err := c.Step(t.Context()); err != nil || !d.AssessRelease {
		t.Fatalf("initial verification: %s %v", d.Phase, err)
	}
	if err := c.RecordRelease(`{"delivery_release":"pending","commit":"merged-sha","evidence":"waiting for publication"}`); err != nil {
		t.Fatal(err)
	}
	if d, err := c.Step(t.Context()); err != nil || d.Prompt != "" {
		t.Fatalf("quiet window: %s %v", d.Phase, err)
	}
	c.waitSince = time.Now().Add(-31 * time.Minute)
	c.State.SettledAt = time.Now().Add(-2 * time.Minute)
	if _, err := c.Step(t.Context()); err == nil || !strings.Contains(err.Error(), "no GitHub progress") {
		t.Fatalf("unchanged release should time out before another model call: %v", err)
	}
	f.runs = `[{"name":"release","status":"in_progress","headSha":"merged-sha"}]`
	if d, err := c.Step(t.Context()); err != nil || d.Done || d.Prompt != "" {
		t.Fatalf("new workflow should restart polling: %s %v", d.Phase, err)
	}
}

func TestPostMergeNoRuns(t *testing.T) {
	c, f := setup(t, Options{AutoMerge: true})
	f.pr.State, f.pr.MergeCommit.Oid = "MERGED", "merged-sha"
	f.runs = `[]`
	d, err := c.Step(t.Context())
	if err != nil || d.Done || d.Prompt != "" || d.Phase != "merged, no workflows listed yet" || c.State.Phase != d.Phase {
		t.Fatalf("empty workflow list: %+v, %v", d, err)
	}
	c.State.SettledAt = time.Now().Add(-2 * time.Minute)
	d, err = c.Step(t.Context())
	if err != nil || d.Done || !d.AssessRelease || d.Prompt == "" {
		t.Fatalf("empty list must still reach verification: %+v, %v", d, err)
	}
}

func TestPostMergeProgress(t *testing.T) {
	c, f := setup(t, Options{AutoMerge: true})
	f.pr.State, f.pr.MergeCommit.Oid = "MERGED", "merged-sha"
	for _, step := range []struct{ runs, phase string }{
		{`[{"name":"ci","status":"in_progress","headSha":"merged-sha"}]`, "merged, waiting for base checks"},
		{`[{"name":"release","status":"queued","headSha":"merged-sha"}]`, "merged, waiting for release workflow"},
		{`[{"name":"release","status":"completed","conclusion":"success","headSha":"merged-sha"}]`, "merged, waiting for workflows to settle"},
	} {
		f.runs = step.runs
		d, err := c.Step(t.Context())
		if err != nil || d.Done || d.Phase != step.phase || c.State.Phase != step.phase {
			t.Fatalf("want %q, got %q (saved %q), err=%v", step.phase, d.Phase, c.State.Phase, err)
		}
		t.Log(d.Phase)
	}
	c.State.SettledAt = time.Now().Add(-2 * time.Minute)
	d, err := c.Step(t.Context())
	if err != nil || !d.AssessRelease || d.Phase != "merged, verifying release" {
		t.Fatalf("release assessment: %q, %v", d.Phase, err)
	}
}

func TestMergeCompletionWaitsForMainAndRelease(t *testing.T) {
	c, f := setup(t, Options{AutoMerge: true})
	f.pr.State = "MERGED"
	f.pr.MergeCommit.Oid = "merged-sha"
	f.runs = `[{"name":"ci","status":"in_progress","headSha":"merged-sha"}]`
	d, err := c.Step(context.Background())
	if err != nil || d.Done || d.Prompt != "" {
		t.Fatalf("pending main: %+v %v", d, err)
	}
	f.runs = `[{"name":"ci","status":"completed","conclusion":"success","headSha":"merged-sha"}]`
	if _, err := c.Step(context.Background()); err != nil {
		t.Fatal(err)
	}
	c.State.SettledAt = time.Now().Add(-2 * time.Minute)
	d, err = c.Step(context.Background())
	if err != nil || d.Done || !strings.Contains(d.Prompt, "published artifacts") {
		t.Fatalf("release evidence: %+v %v", d, err)
	}
	if err := c.RecordRelease("still checking"); err != nil {
		t.Fatal(err)
	}
	f.runs = `[{"name":"release","status":"completed","conclusion":"success","headSha":"merged-sha"}]`
	if d, err := c.Step(t.Context()); err != nil || d.Prompt != "" || d.Done {
		t.Fatalf("changed workflows must restart the quiet window: %+v %v", d, err)
	}
	c.State.SettledAt = time.Now().Add(-2 * time.Minute)
	if d, err := c.Step(t.Context()); err != nil || !strings.Contains(d.Prompt, "Workflow runs:") {
		t.Fatalf("changed workflows must get fresh evidence: %+v %v", d, err)
	}
	if err := c.RecordRelease("pending"); err != nil {
		t.Fatal(err)
	}
	if d, err := c.Step(t.Context()); err != nil || !d.AssessRelease || !d.ReadOnly {
		t.Fatalf("missing correction: %+v %v", d, err)
	}
	if err := c.RecordRelease(`{"delivery_release":"pending","commit":"merged-sha","evidence":"release queued"}`); err != nil {
		t.Fatal(err)
	}
	d, err = c.Step(t.Context())
	if err != nil || d.Done || d.Prompt != "" || d.Wait <= 0 {
		t.Fatalf("pending release should poll without another model call: %+v %v", d, err)
	}
	c.State.SettledAt = time.Now().Add(-2 * time.Minute)
	d, err = c.Step(t.Context())
	if err != nil || d.Done || !d.AssessRelease {
		t.Fatalf("pending release was not reassessed after waiting: %+v %v", d, err)
	}
	for _, response := range []string{"done", `{"delivery_release":"verified","commit":"other-sha","evidence":"passed"}`, `{"delivery_release":"verified","commit":"merged-sha","evidence":""}`} {
		if err := c.RecordRelease(response); err != nil {
			t.Fatal(err)
		}
		d, err = c.Step(context.Background())
		if err != nil || d.Done || !d.AssessRelease {
			t.Fatalf("accepted unverified response %q: %+v %v", response, d, err)
		}
		if !d.ReadOnly || !strings.Contains(d.Prompt, "merged-sha") || strings.Contains(d.Prompt, "Workflow runs:") {
			t.Fatalf("expected a read-only correction, got %q", d.Prompt)
		}
		if err := c.RecordRelease(response); err == nil || c.State.ReleaseEvidence != "" {
			t.Fatalf("second invalid release verdict did not pause: %q", response)
		}
		c, err = Load(c.Path, f.exec)
		if err != nil {
			t.Fatal(err)
		}
		if d, err := c.Step(t.Context()); err != nil || !d.AssessRelease || !strings.Contains(d.Prompt, "Workflow runs:") {
			t.Fatalf("resume did not restore full verification: %+v %v", d, err)
		}
	}
	if err := c.RecordRelease(`{"delivery_release":"blocked","commit":"merged-sha","evidence":"GitHub access refused"}`); err == nil || !strings.Contains(err.Error(), "release verification blocked") {
		t.Fatalf("blocked verification should stop the retry loop: %v", err)
	}
	d, err = c.Step(context.Background())
	if err != nil || d.Done || !d.AssessRelease || !strings.Contains(d.Prompt, "blocked") {
		t.Fatalf("resume must still require verification: %+v %v", d, err)
	}
	if err := c.RecordRelease(`{"delivery_release":"verified","commit":"merged-sha","evidence":"CI succeeded; release tag matches merge; artifacts downloaded and checksums passed"}`); err != nil {
		t.Fatal(err)
	}
	d, err = c.Step(context.Background())
	if err != nil || !d.Done || d.Phase != "merged" {
		t.Fatalf("completion: %+v %v", d, err)
	}
}

func TestPauseFailureRemainsRecoverable(t *testing.T) {
	c, f := setup(t, Options{AutoMerge: true})
	c.State.MergeEnabled = true
	f.mergeErr = errors.New("network unavailable")
	if err := c.Pause(context.Background()); err == nil {
		t.Fatal("lost cancellation failure")
	}
	saved, err := Load(c.Path, f.exec)
	if err != nil {
		t.Fatal(err)
	}
	if !saved.State.MergeEnabled || saved.State.Phase != "paused" {
		t.Fatalf("lost pending remote action: %+v", saved.State)
	}
}

func TestOutputLimitAndFreshObjectiveAuthorization(t *testing.T) {
	var b cappedOutput
	large := make([]byte, 9<<20)
	n, err := b.Write(large)
	if err != nil || n != len(large) || b.Len() != 8<<20 || !b.overflow {
		t.Fatal("unbounded output")
	}
	c, _ := setup(t, Options{AutoMerge: true})
	c.State.PR = "old-pr"
	if err := c.Start("next objective", Options{}); err != nil {
		t.Fatal(err)
	}
	if c.State.AutoMerge || c.State.PR != "" || c.State.MergeEnabled {
		t.Fatalf("authorization leaked: %+v", c.State)
	}
}

func TestNewHeadRevokesQueuedMergeBeforeWaiting(t *testing.T) {
	c, f := setup(t, Options{AutoMerge: true})
	c.State.PR, c.State.Head, c.State.MergeEnabled = f.pr.URL, "old-head", true
	if err := json.Unmarshal([]byte(`[{"name":"CI","status":"IN_PROGRESS"}]`), &f.pr.StatusCheckRollup); err != nil {
		t.Fatal(err)
	}
	d, err := c.Step(context.Background())
	if err != nil || d.Done || d.Phase != "checking" || c.State.MergeEnabled {
		t.Fatalf("new head: %+v %+v %v", d, c.State, err)
	}
	if !strings.Contains(strings.Join(f.calls, "\n"), "--disable-auto") {
		t.Fatal("left old merge authorization active")
	}
	saved, err := Load(c.Path, f.exec)
	if err != nil || saved.State.MergeEnabled || saved.State.Head != f.pr.HeadRefOid {
		t.Fatalf("checkpoint: %+v %v", saved, err)
	}
}

func TestNewObjectiveCannotDiscardPendingMerge(t *testing.T) {
	c, _ := setup(t, Options{AutoMerge: true})
	c.State.MergeEnabled = true
	if err := c.Start("another objective", Options{}); err == nil {
		t.Fatal("discarded pending merge")
	}
	if c.State.Objective != "repair cache" || !c.State.MergeEnabled {
		t.Fatal("lost original objective")
	}
}

func TestReviewUsesCurrentDescription(t *testing.T) {
	c, f := setup(t, Options{AutoMerge: true})
	f.summary = `{"body":"Initial description"}`
	d, err := c.Step(context.Background())
	if err != nil || d.AssessReview {
		t.Fatalf("description alone triggered review: %+v %v", d, err)
	}
	for _, body := range []string{"Initial description", "Revised description"} {
		f.summary = `{"body":"` + body + `","reviews":[{"body":"Missing checklist"}]}`
		d, err = c.Step(context.Background())
		if err != nil || !d.AssessReview || !strings.Contains(d.Prompt, body) || !strings.Contains(d.Prompt, "Missing checklist") {
			t.Fatalf("missing current evidence: %+v %v", d, err)
		}
		if err := c.RecordReview(`{"delivery_review":"blocked"}`); err != nil {
			t.Fatal(err)
		}
	}
}

func TestAutoFixWaitsForChangedReviewEvidence(t *testing.T) {
	c, f := setup(t, Options{AutoFix: true, AutoMerge: true})
	f.summary = `{"comments":[{"body":"Review limit reached"}]}`
	ctx := context.Background()
	d, err := c.Step(ctx)
	if err != nil || !d.AssessReview || d.ReadOnly {
		t.Fatalf("initial review: %+v %v", d, err)
	}
	if err := c.RecordReview(`{"delivery_review":"blocked"}`); err != nil {
		t.Fatal(err)
	}
	d, err = c.Step(ctx)
	if err != nil || d.Prompt != "" || d.AssessReview || d.Done || d.Wait <= 0 || d.Phase != "review blocked" {
		t.Fatalf("unchanged blocker: %+v %v", d, err)
	}
	f.summary = `{"comments":[{"body":"Review complete"}]}`
	d, err = c.Step(ctx)
	if err != nil || !d.AssessReview || d.ReadOnly {
		t.Fatalf("changed evidence: %+v %v", d, err)
	}
}

func TestBlockedReviewTracksThreadsAndFailures(t *testing.T) {
	c, f := setup(t, Options{AutoFix: true, AutoMerge: true})
	f.summary = `{"comments":[{"body":"Review"}]}`
	check := func(want bool) {
		t.Helper()
		d, err := c.Step(context.Background())
		if err != nil || d.AssessReview != want || d.Done || (!want && d.Prompt != "") {
			t.Fatalf("want assessment %t, got %s: %v", want, d.Phase, err)
		}
		if want {
			if err := c.RecordReview(`{"delivery_review":"blocked"}`); err != nil {
				t.Fatal(err)
			}
		}
	}
	check(true)
	if err := json.Unmarshal([]byte(`[{"name":"CI","conclusion":"FAILURE"},{"context":"lint","state":"ERROR"}]`), &f.pr.StatusCheckRollup); err != nil {
		t.Fatal(err)
	}
	check(true)
	slices.Reverse(f.pr.StatusCheckRollup)
	check(false)
	f.pr.StatusCheckRollup[0].Context = "build"
	check(true)
	for _, id := range []string{"A", "B"} {
		f.threads = `{"data":{"repository":{"pullRequest":{"reviewThreads":{"nodes":[{"id":"` + strings.Repeat("x", 25000) + `"},{"id":"` + id + `"}],"pageInfo":{"hasNextPage":false}}}}}}`
		check(true)
		check(false)
	}
}

func TestMissingReviewVerdictGetsOneReadOnlyCorrection(t *testing.T) {
	for _, outcome := range []string{"missing", "corrected", "changed"} {
		t.Run(outcome, func(t *testing.T) {
			c, f := setup(t, Options{AutoFix: true, AutoMerge: true})
			f.summary = `{"comments":[{"body":"Original finding"}]}`
			if d, err := c.Step(t.Context()); err != nil || !d.AssessReview {
				t.Fatalf("initial review: %+v %v", d, err)
			}
			if err := c.RecordReview("Checked."); err != nil {
				t.Fatal(err)
			}
			if outcome == "changed" {
				f.summary = `{"comments":[{"body":"New finding"}]}`
			}
			d, err := c.Step(t.Context())
			if err != nil || !d.AssessReview || !strings.Contains(d.Prompt, "delivery_review") {
				t.Fatalf("follow-up: %+v %v", d, err)
			}
			if outcome == "changed" {
				if d.ReadOnly || !strings.Contains(d.Prompt, "New finding") {
					t.Fatal("changed evidence needs a fresh review")
				}
				return
			}
			if !d.ReadOnly || strings.Contains(d.Prompt, "Original finding") {
				t.Fatal("replayed full review instead of requesting the verdict")
			}
			if outcome == "missing" {
				if err := c.RecordReview("Checked again."); err == nil || c.State.ReviewVerdict == "clear" {
					t.Fatal("did not stop after a second missing verdict")
				}
			} else if err := c.RecordReview(`{"delivery_review":"clear"}`); err != nil || c.State.ReviewVerdict != "clear" {
				t.Fatal("ignored corrected verdict")
			}
		})
	}
}

func TestReportedReviewBlockerPreventsMerge(t *testing.T) {
	c, f := setup(t, Options{AutoMerge: true})
	f.summary = `{"comments":[{"body":"Possible regression"}]}`
	d, err := c.Step(context.Background())
	if err != nil || !d.AssessReview || !d.ReadOnly {
		t.Fatalf("review not requested as a read-only turn with auto-fix off: %+v %v", d, err)
	}
	if err := c.RecordReview("I have inspected it."); err != nil {
		t.Fatal(err)
	}
	if c.State.ReviewVerdict != "pending" {
		t.Fatal("implicit acknowledgement cleared findings")
	}
	if err := c.RecordReview(`{"delivery_review":"blocked"}`); err != nil {
		t.Fatal(err)
	}
	c.State.SettledAt = time.Now().Add(-2 * time.Minute)
	d, err = c.Step(context.Background())
	if err != nil || d.Done || d.Prompt != "" || d.Phase != "review blocked" {
		t.Fatalf("blocker ignored: %+v %v", d, err)
	}
	if strings.Contains(strings.Join(f.calls, "\n"), "--auto") {
		t.Fatal("merged despite manager's blocker")
	}
	saved, err := Load(c.Path, f.exec)
	if err != nil || saved.State.ReviewVerdict != "blocked" {
		t.Fatalf("lost verdict: %+v %v", saved, err)
	}
	f.pr.HeadRefOid = "new-head"
	d, err = c.Step(context.Background())
	if err != nil || !d.AssessReview {
		t.Fatalf("new head not assessed: %+v %v", d, err)
	}
}

func TestCancelDuringBaseCheckStillRevokesMerge(t *testing.T) {
	c, f := setup(t, Options{AutoMerge: true})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	if _, err := c.Step(ctx); err != nil {
		t.Fatal(err)
	}
	c.State.SettledAt = time.Now().Add(-2 * time.Minute)
	c.Exec = func(run context.Context, name string, args ...string) ([]byte, error) {
		if slices.Contains(args, ".baseRefName") {
			cancel()
		}
		if err := run.Err(); err != nil {
			return nil, err
		}
		if slices.Contains(args, "--disable-auto") {
			if _, ok := run.Deadline(); !ok {
				t.Fatal("unbounded cleanup")
			}
		}
		return f.exec(run, name, args...)
	}
	if _, err := c.Step(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("lost cancellation: %v", err)
	}
	saved, err := Load(c.Path, f.exec)
	if err != nil || saved.State.MergeEnabled || !strings.Contains(strings.Join(f.calls, "\n"), "--disable-auto") {
		t.Fatalf("merge not revoked after interruption: %+v %v", saved, err)
	}
}

func TestRetargetAfterMergeRequestReportsFailedRevocation(t *testing.T) {
	c, f := setup(t, Options{AutoMerge: true})
	if _, err := c.Step(t.Context()); err != nil {
		t.Fatal(err)
	}
	c.State.SettledAt = time.Now().Add(-2 * time.Minute)
	refused := errors.New("revocation refused")
	c.Exec = func(ctx context.Context, name string, args ...string) ([]byte, error) {
		if slices.Contains(args, ".baseRefName") {
			return []byte("other"), nil
		}
		if slices.Contains(args, "--disable-auto") {
			return nil, refused
		}
		return f.exec(ctx, name, args...)
	}
	_, err := c.Step(t.Context())
	if !errors.Is(err, refused) || strings.Contains(err.Error(), "is revoked") || !strings.Contains(err.Error(), "check the PR") || !c.State.MergeEnabled {
		t.Fatalf("unconfirmed revocation: %v, pending=%v", err, c.State.MergeEnabled)
	}
}

func TestMergeCommandFailureRevokesIntentOrPreservesUnknownState(t *testing.T) {
	for _, revokeFails := range []bool{false, true} {
		c, f := setup(t, Options{AutoMerge: true})
		if _, err := c.Step(context.Background()); err != nil {
			t.Fatal(err)
		}
		c.State.SettledAt = time.Now().Add(-2 * time.Minute)
		c.Exec = func(ctx context.Context, name string, args ...string) ([]byte, error) {
			command := strings.Join(args, " ")
			if strings.Contains(command, "--auto") {
				return nil, errors.New("merge request failed")
			}
			if revokeFails && strings.Contains(command, "--disable-auto") {
				return nil, errors.New("revocation failed")
			}
			return f.exec(ctx, name, args...)
		}
		if _, err := c.Step(context.Background()); err == nil {
			t.Fatal("merge error lost")
		}
		saved, err := Load(c.Path, f.exec)
		if err != nil || saved.State.MergeEnabled != revokeFails {
			t.Fatalf("intent: %+v %v", saved, err)
		}
	}
}

func TestReviewVerdictAcceptsOnlyTheFinalStructuredBlock(t *testing.T) {
	c, _ := setup(t, Options{AutoMerge: true})
	c.State.ReviewVerdict = "pending"
	if err := c.RecordReview("```json\n{\"delivery_review\":\"clear\"}\n```"); err != nil {
		t.Fatal(err)
	}
	if c.State.ReviewVerdict != "clear" {
		t.Fatal("rejected final fenced verdict")
	}
	c.State.ReviewVerdict = "pending"
	if err := c.RecordReview("{\"delivery_review\":\"clear\"}\nActually, a blocker remains."); err != nil {
		t.Fatal(err)
	}
	if c.State.ReviewVerdict != "pending" {
		t.Fatal("accepted a verdict preceding contradictory prose")
	}
}

func TestDiscoveryPinsPRAndReadsEveryReviewPage(t *testing.T) {
	c, f := setup(t, Options{AutoFix: true})
	c.Exec = func(ctx context.Context, name string, args ...string) ([]byte, error) {
		if slices.Contains(args, "graphql") {
			if strings.Contains(strings.Join(args, " "), `after:null`) {
				return []byte(`{"data":{"repository":{"pullRequest":{"reviewThreads":{"nodes":[],"pageInfo":{"hasNextPage":true,"endCursor":"page-two"}}}}}}`), nil
			}
			return []byte(`{"data":{"repository":{"pullRequest":{"reviewThreads":{"nodes":[{"id":"late-thread","isResolved":false,"comments":{"nodes":[{"body":"repair this finding"}]}}],"pageInfo":{"hasNextPage":false}}}}}}`), nil
		}
		return f.exec(ctx, name, args...)
	}
	d, err := c.Step(context.Background())
	if err != nil || !strings.Contains(d.Prompt, "late-thread") {
		t.Fatalf("paginated discovery: %+v %v", d, err)
	}
	if c.State.PR != f.pr.URL {
		t.Fatalf("PR not pinned: %+v", c.State)
	}
	f.calls = nil
	if _, err := c.Step(context.Background()); err != nil {
		t.Fatal(err)
	}
	for _, call := range f.calls {
		if strings.HasPrefix(call, "git ") {
			t.Fatalf("rediscovered branch after pinning PR: %s", call)
		}
	}
}

func TestDiscoveryIdentity(t *testing.T) {
	for _, kind := range []string{"fork", "unknown", "base", "later fork"} {
		t.Run(kind, func(t *testing.T) {
			c, f := setup(t, Options{AutoFix: true})
			if kind == "later fork" {
				if _, err := c.Step(context.Background()); err != nil {
					t.Fatal(err)
				}
			}
			switch kind {
			case "fork", "later fork":
				f.pr.HeadRepositoryOwner.Login = "outsider"
			case "unknown":
				f.pr.HeadRepository = nil
			case "base":
				f.pr.BaseRefName = "other"
			}
			if _, err := c.Step(context.Background()); err == nil {
				t.Fatal("authorized mismatched identity")
			}
			if kind != "later fork" && c.State.PR != "" {
				t.Fatal("pinned rejected PR")
			}
		})
	}
}

func TestRejectedDiscoveryCanResumeWithCorrectedBase(t *testing.T) {
	c, f := setup(t, Options{AutoFix: true})
	f.pr.BaseRefName = "release"
	if _, err := c.Step(context.Background()); err == nil {
		t.Fatal("accepted wrong base")
	}
	if c.State.PR != "" || c.State.PushRepo != "" || c.State.Base != "" {
		t.Fatalf("persisted rejected binding: %+v", c.State)
	}
	if err := c.Save(); err != nil {
		t.Fatal(err)
	}
	run := func(ctx context.Context, name string, args ...string) ([]byte, error) {
		if name == "git" && args[0] == "config" {
			return []byte("release"), nil
		}
		return f.exec(ctx, name, args...)
	}
	resumed, err := Load(c.Path, run)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := resumed.Step(context.Background()); err != nil {
		t.Fatal(err)
	}
	if resumed.State.PR == "" || resumed.State.Base != "release" || resumed.State.PushRepo != "owner/repo" {
		t.Fatalf("corrected binding not pinned: %+v", resumed.State)
	}
}

func TestDiscoveryConfiguredPushAndBase(t *testing.T) {
	c, f := setup(t, Options{AutoFix: true})
	f.pr.HeadRepositoryOwner.Login = "fork-owner"
	f.pr.BaseRefName = "release"
	c.Exec = func(ctx context.Context, name string, args ...string) ([]byte, error) {
		if name == "git" && args[0] == "config" {
			return []byte("release"), nil
		}
		if name == "gh" && slices.Contains(args, "https://github.com/owner/repo") {
			return []byte("fork-owner/repo"), nil
		}
		return f.exec(ctx, name, args...)
	}
	if _, err := c.Step(context.Background()); err != nil {
		t.Fatal(err)
	}
	if c.State.PushRepo != "fork-owner/repo" || c.State.Base != "release" {
		t.Fatalf("binding: %+v", c.State)
	}
}

func TestReviewPaginationFailsClosed(t *testing.T) {
	for _, page := range []string{
		`{"pageInfo":{"hasNextPage":false}}`,
		`{"nodes":null,"pageInfo":{"hasNextPage":false}}`,
		`{"nodes":[]}`,
		`{"nodes":[],"pageInfo":{"hasNextPage":true}}`,
		`{"nodes":[],"pageInfo":{"hasNextPage":true,"endCursor":"repeat"}}`,
		`{"nodes":[],"pageInfo":{"hasNextPage":"invalid"}}`,
	} {
		t.Run(page, func(t *testing.T) {
			c, f := setup(t, Options{AutoFix: true})
			f.threads = `{"data":{"repository":{"pullRequest":{"reviewThreads":` + page + `}}}}`
			if _, err := c.Step(context.Background()); err == nil {
				t.Fatal("accepted incomplete pagination")
			}
		})
	}
}

func TestGeneratedStepCommandsRespectGuardedAsks(t *testing.T) {
	c, f := setup(t, Options{AutoFix: true})
	root := t.TempDir()
	e, err := perm.NewEngine(perm.Config{Mode: perm.ModeBypass, Git: perm.GitHub, Root: root, Home: t.TempDir(), Ask: []string{"Edit(./.sleipnir/**)", "Edit(./.claude/**)", "Edit(./.git/hooks/**)", "Edit(./.git/config)", "Edit(~/.sleipnir/**)", "Edit(~/.claude/**)"}})
	if err != nil {
		t.Fatal(err)
	}
	pages := 0
	c.Exec = func(ctx context.Context, name string, args ...string) ([]byte, error) {
		words := []string{name}
		for _, arg := range args {
			words = append(words, mdfile.ShellQuote(arg))
		}
		command := strings.Join(words, " ")
		v := e.Classify(perm.Request{Tool: "Bash", Cwd: root, Command: command})
		// Windows currently rejects URL and GraphQL colons as unsupported path streams.
		// Assert that exact hard denial, not a protected-file ask or any other denial.
		windowsOperand := ""
		for _, arg := range args {
			if arg == "https://github.com/owner/repo/pull/4" || arg == "https://github.com/owner/repo" ||
				arg == `query=query{repository(owner:"owner",name:"repo"){pullRequest(number:4){reviewThreads(first:100,after:null){nodes{id isResolved comments(first:100){nodes{body url author{login}}}} pageInfo{hasNextPage endCursor}}}}}` ||
				arg == `query=query{repository(owner:"owner",name:"repo"){pullRequest(number:4){reviewThreads(first:100,after:"next"){nodes{id isResolved comments(first:100){nodes{body url author{login}}}} pageInfo{hasNextPage endCursor}}}}}` {
				windowsOperand = arg
				break
			}
		}
		if runtime.GOOS == "windows" && windowsOperand != "" {
			want := "Windows streams, device names, and names ending in dots or spaces are not supported: " + windowsOperand
			if v.Verdict != perm.Deny || v.Tier != "hard" || v.NoOneToAsk || strings.Contains(v.Rule, "Edit(") || v.Why != want {
				t.Fatalf("unexpected Windows operand classification: %+v\n%s", v, command)
			}
		} else if v.Verdict != perm.Allow || strings.Contains(v.Rule, "Edit(") {
			t.Fatalf("generated command blocked: %+v\n%s", v, command)
		}
		if slices.Contains(args, "graphql") {
			pages++
			if pages == 1 {
				return []byte(`{"data":{"repository":{"pullRequest":{"reviewThreads":{"nodes":[],"pageInfo":{"hasNextPage":true,"endCursor":"next"}}}}}}`), nil
			}
		}
		return f.exec(ctx, name, args...)
	}
	if _, err := c.Step(context.Background()); err != nil {
		t.Fatal(err)
	}
	if pages != 2 {
		t.Fatalf("pages = %d", pages)
	}
}

func TestDiscoveryNumericBranchUsesResolvedURL(t *testing.T) {
	c, f := setup(t, Options{AutoFix: true})
	c.Exec = func(ctx context.Context, name string, args ...string) ([]byte, error) {
		if name == "git" && args[0] == "symbolic-ref" {
			return []byte("94\n"), nil
		}
		if name == "gh" && len(args) > 2 && args[0] == "pr" {
			switch args[1] {
			case "list":
				if !slices.Contains(args, "--head") || !slices.Contains(args, "94") {
					t.Fatalf("missing head branch filter: %v", args)
				}
			case "view":
				if args[2] != f.pr.URL {
					t.Fatalf("ambiguous PR selector: %v", args)
				}
			}
		}
		return f.exec(ctx, name, args...)
	}
	if _, err := c.Step(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestWorktreeDiscovery(t *testing.T) {
	for _, scenario := range []string{"matched", "not checked out", "different PR branch", "different PR commit", "local branch moved"} {
		t.Run(scenario, func(t *testing.T) {
			ctx := context.Background()
			c, f := setup(t, Options{AutoMerge: true})
			f.pr.HeadRefName = "topic"
			if scenario == "different PR branch" {
				f.pr.HeadRefName = "other"
			}
			if scenario == "different PR commit" {
				f.pr.HeadRefOid = "other"
			}
			c.Exec = func(ctx context.Context, name string, args ...string) ([]byte, error) {
				switch {
				case args[0] == "symbolic-ref":
					return nil, errors.New("detached session HEAD")
				case args[0] == "check-ref-format":
					return nil, nil
				case args[0] == "for-each-ref" && strings.Contains(args[1], "worktreepath"):
					path := "topic directory"
					if scenario == "not checked out" {
						path = ""
					}
					return []byte("refs/heads/topic\x00head-a\x00" + path + "\n"), nil
				case args[0] == "rev-parse":
					if args[1] != "refs/heads/topic" || scenario == "local branch moved" {
						return []byte("other"), nil
					}
					return []byte("head-a"), nil
				case args[0] == "pr" && args[1] == "list" && !slices.Contains(args, "topic"):
					return nil, nil
				}
				return f.exec(ctx, name, args...)
			}
			err := c.RecordWorktree(ctx, `{"delivery_worktree":"topic","head":"head-a"}`)
			if err == nil {
				_, err = c.Step(ctx)
			}
			if scenario == "matched" {
				if err != nil || c.State.PR != f.pr.URL {
					t.Fatalf("worktree PR not discovered: %+v %v", c.State, err)
				}
			} else if err == nil || c.State.PR != "" {
				t.Fatalf("expected refusal before binding: %+v %v", c.State, err)
			}
		})
	}
}

func TestDiscoveryWithoutPRRequestsOpening(t *testing.T) {
	c, f := setup(t, Options{AutoFix: true})
	c.Exec = func(ctx context.Context, name string, args ...string) ([]byte, error) {
		if name == "gh" && len(args) > 2 && args[0] == "pr" && args[1] == "list" {
			if !slices.Contains(args, "codex/delivery-fix") {
				t.Fatalf("missing working branch selector: %v", args)
			}
			return nil, nil
		}
		return f.exec(ctx, name, args...)
	}
	d, err := c.Step(context.Background())
	if err != nil || d.Phase != "opening" || !strings.Contains(d.Prompt, "codex/delivery-fix") || !strings.Contains(d.Prompt, "delivery_worktree") {
		t.Fatalf("missing PR: %+v %v", d, err)
	}
}

// Discovery searches the checkout's current branch. A PR opened on another branch (or a checkout that moves away from it)
// is invisible to discovery, and re-asking cannot find it: delivery must pause with a reason instead of re-issuing the
// opening prompt forever. A delivery that finds its PR never trips the bound.
func TestRepeatedDiscoveryFailurePausesInsteadOfLooping(t *testing.T) {
	found := false
	c, f := setup(t, Options{AutoFix: true, AutoMerge: true})
	c.Exec = func(ctx context.Context, name string, args ...string) ([]byte, error) {
		if name == "gh" && len(args) > 2 && args[0] == "pr" && args[1] == "list" {
			if !found {
				return nil, nil
			}
			return []byte(f.pr.URL + "\n"), nil
		}
		return f.exec(ctx, name, args...)
	}
	for i := 1; i <= maxOpenAttempts; i++ {
		d, err := c.Step(context.Background())
		if err != nil || d.Phase != "opening" || d.Prompt == "" {
			t.Fatalf("round %d should ask for the PR: %+v %v", i, d, err)
		}
	}
	if _, err := c.Step(context.Background()); err == nil {
		t.Fatal("repeated empty discovery never gave up")
	} else if !strings.Contains(err.Error(), "no open pull request") {
		t.Fatalf("unexplained pause: %v", err)
	}
	saved, err := Load(c.Path, c.Exec)
	if err != nil || saved.State.Phase != "opening" {
		t.Fatalf("the opening round was not checkpointed: %+v %v", saved, err)
	}
	if saved.State.OpenAttempts <= 0 {
		t.Fatalf("the attempt count was not checkpointed: %+v", saved.State)
	}
	// The counter bounds only a failure to discover: once the PR appears the delivery proceeds and it resets.
	c.State.OpenAttempts = maxOpenAttempts
	found = true
	if _, err := c.Step(context.Background()); err != nil || c.State.OpenAttempts != 0 {
		t.Fatalf("found PR did not reset the bound: %+v %v", c.State, err)
	}
}

func TestDiscoveryRefusesAmbiguityAndHeadMismatch(t *testing.T) {
	for _, scenario := range []string{"ambiguous", "head mismatch"} {
		t.Run(scenario, func(t *testing.T) {
			c, f := setup(t, Options{AutoFix: true, AutoMerge: true})
			c.Exec = func(ctx context.Context, name string, args ...string) ([]byte, error) {
				if scenario == "ambiguous" && name == "gh" && len(args) > 1 && args[1] == "list" {
					return []byte(f.pr.URL + "\nhttps://github.com/owner/repo/pull/5\n"), nil
				}
				if scenario == "head mismatch" && name == "git" && args[0] == "rev-parse" {
					return []byte("other-head\n"), nil
				}
				return f.exec(ctx, name, args...)
			}
			_, err := c.Step(context.Background())
			guidance := "one matching open PR"
			if scenario == "head mismatch" {
				guidance = "commit and push the intended checkout"
			}
			if err == nil || !strings.Contains(err.Error(), guidance) {
				t.Fatalf("expected actionable refusal: %v", err)
			}
			if c.State.PR != "" || c.State.Head != "" || c.State.MergeEnabled {
				t.Fatalf("authorized mismatching discovery: %+v", c.State)
			}
		})
	}
}

// Revoking a merge request takes the PR out of a merge queue and is believed only when GitHub shows nothing pending; a PR
// retargeted after the request has it revoked.
func TestRevokingAMergeIsConfirmedAndCoversTheQueue(t *testing.T) {
	c, f := setup(t, Options{AutoMerge: true})
	c.State.MergeEnabled, c.State.PR = true, f.pr.URL
	f.queued = true
	if err := c.Pause(context.Background()); err != nil || c.State.MergeEnabled {
		t.Fatalf("pause of a queued PR: %v, still enabled %v", err, c.State.MergeEnabled)
	}
	if !strings.Contains(strings.Join(f.calls, "\n"), "dequeuePullRequest") {
		t.Fatal("the PR was not taken out of the queue")
	}
	c.State.MergeEnabled, f.queued, f.stuck = true, true, true
	if err := c.Pause(context.Background()); err == nil || !c.State.MergeEnabled {
		t.Fatalf("a PR that stays queued was taken for revoked: %v", err)
	}

	c, f = setup(t, Options{AutoMerge: true})
	if _, err := c.Step(context.Background()); err != nil {
		t.Fatal(err)
	}
	c.State.MergeEnabled = true
	f.pr.BaseRefName = "release"
	if _, err := c.Step(context.Background()); err == nil {
		t.Fatal("a retargeted PR was accepted")
	}
	if !strings.Contains(strings.Join(f.calls, "\n"), "--disable-auto") || c.State.MergeEnabled {
		t.Fatalf("the merge request of a retargeted PR was not revoked: %v", f.calls)
	}
}

// A long bot review keeps the findings at its end, and its markup does not use up the room for them.
func TestReviewTextKeepsTheEndOfALongReview(t *testing.T) {
	var b strings.Builder
	b.WriteString("<!-- generated -->\n**Actionable comments posted: 1**\n")
	for i := 0; i < 400; i++ {
		b.WriteString(`<details><summary><picture><img src="https://example.com/i.svg" width="16"></picture> Inline comment</summary>a finding in the diff</details>` + "\n\n\n")
	}
	b.WriteString("Outside diff comments:\nReview comments at @internal/x.go:\n- Line 4: close the file on the error path.\n")
	got := reviewText(b.String(), 8000)
	if !strings.Contains(got, "close the file on the error path") || !strings.Contains(got, "Actionable comments posted") {
		t.Errorf("the start or the end of the review was lost:\n%s", got)
	}
	if strings.Contains(got, "<picture>") || strings.Contains(got, "generated") {
		t.Error("markup was kept")
	}
	if n := len([]rune(got)); n > 8100 {
		t.Errorf("%d runes; want about 8000", n)
	}
	if got := reviewText("  <b>short</b>  ", 8000); got != "short" {
		t.Errorf("short body: %q", got)
	}
}

func TestReviewTextDistinguishesQuotedCommentsFromMetadata(t *testing.T) {
	if got := reviewText("<span title=\"`\">First</span><!-- hidden --><span title=\"`\">Second</span>", 8000); got != "FirstSecond" {
		t.Fatalf("attribute backticks exposed markup: %q", got)
	}
	const example = "Replace `<!-- old -->` with:\n```html\n<!-- new -->\n<p>Example</p>\n```"
	got := reviewText("<!-- `hidden` -->\n"+example+"\n<!-- generated -->", 8000)
	if got != example {
		t.Fatalf("review text: %q", got)
	}
}

// Removing markup leaves comparisons, autolinks and code alone.
func TestReviewTextKeepsComparisonsAndCode(t *testing.T) {
	in := "<b>Bound the loop</b> while elapsed < timeout && retries > 0, see <https://example.com/x>.\n`if a<b && c>d {` and\n```go\nfor i := 0; i<n && n>0; i++ {}\n```"
	got := reviewText(in, 8000)
	for _, want := range []string{"elapsed < timeout && retries > 0", "<https://example.com/x>", "`if a<b && c>d {`", "i<n && n>0"} {
		if !strings.Contains(got, want) {
			t.Errorf("lost %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "<b>") {
		t.Errorf("kept a tag: %s", got)
	}
}

// Long reviews do not crowd out a comment that carries a finding, and the whole stays within its bound.
func TestJoinSharesKeepsBothReviewsAndComments(t *testing.T) {
	reviews := strings.Repeat("review text\n", 3*8000/12)
	comments := "https://example.com/c/1\nOutside diff: close the file on the error path.\n"
	got := joinShares(reviews, comments, 24000)
	if !strings.Contains(got, "close the file on the error path") {
		t.Error("the comment was crowded out by the reviews")
	}
	if n := len([]rune(got)); n > 24100 {
		t.Errorf("%d runes; want about 24000", n)
	}
	if got := joinShares("r", strings.Repeat("c", 30000), 24000); !strings.HasPrefix(got, "r") || len([]rune(got)) > 24100 {
		t.Errorf("short reviews with long comments: %d runes", len([]rune(got)))
	}
}
