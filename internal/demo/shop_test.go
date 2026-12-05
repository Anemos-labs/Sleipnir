package demo

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/anemos-labs/sleipnir/internal/events"
	"github.com/anemos-labs/sleipnir/internal/session"
	"github.com/anemos-labs/sleipnir/internal/tree"
)

// The shop scenario is the showcase: the main agent and its children build a small shop in git worktrees, and the log it writes is
// what the README's recordings are made from. So it is tested for the things the recordings show, not only for finishing: worktrees and
// their merges, a child sent back to fix the merged result, the repetition guard, a compaction, and a result in the checkout that
// passes the project's own check.
func TestTheShopIsBuiltByChildAgentsInWorktrees(t *testing.T) {
	if testing.Short() {
		t.Skip("the shop scenario runs a session for several seconds")
	}
	for _, tool := range []string{"git", "sh"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("the shop scenario needs %s", tool)
		}
	}
	var out bytes.Buffer
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	// A quarter of the time the shop takes (and of its cache lifetime): the same story, in about a fifth of a minute.
	rep, err := Run(ctx, Options{Scenario: "shop", Scale: 0.25, Dir: t.TempDir(), Out: &out})
	if err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	t.Log("\n" + out.String())
	if rep.Children != 8 || rep.ChildrenDone != 8 {
		t.Fatalf("%d of %d children finished, want 8 of 8", rep.ChildrenDone, rep.Children)
	}
	if rep.Agents != 9 {
		t.Errorf("%d agents took part, want the main agent, three scouts, four writers and a reviewer", rep.Agents)
	}
	c, err := CountShop(rep.Dir)
	if err != nil {
		t.Fatal(err)
	}
	if c.Worktrees != 5 {
		t.Errorf("%d worktrees, want one for each of the four writers and the reviewer's copy (scouts are read-only)", c.Worktrees)
	}
	if c.Merged < 5 {
		t.Errorf("%d merges, want the four writers' work and the web's fix merged into the checkout", c.Merged)
	}
	if c.SentBack < 1 {
		t.Errorf("no child was sent back: two writers each keep the one-DefaultPort rule in their own tree and break it together")
	}
	if c.Nudges < 1 {
		t.Errorf("the repetition guard never spoke: a writer runs the same failing check four times")
	}
	if c.Compactions < 1 {
		t.Errorf("no thread was folded: the writer that reads the most has a thread over the soft limit")
	}
	if rep.HitRatio < 0.5 {
		t.Errorf("hit ratio %.2f: the shared prefix is not being shared", rep.HitRatio)
	}

	// What the children made is in the checkout, and it passes the project's own check.
	ws := rep.Workspace
	for _, f := range []string{"shop/catalogue/items.go", "shop/catalogue/store.go", "shop/cart/cart.go", "shop/web/handlers.go", "tests/smoke.sh"} {
		if _, err := os.Stat(filepath.Join(ws, f)); err != nil {
			t.Errorf("the result lacks %s: %v", f, err)
		}
	}
	cart, _ := os.ReadFile(filepath.Join(ws, "shop/cart/cart.go"))
	if strings.Contains(string(cart), "TODO(rounding)") {
		t.Errorf("the cart still says TODO(rounding): the writer was stopped before it fixed it")
	}
	check := exec.Command("sh", "verify.sh")
	check.Dir = ws
	if b, err := check.CombinedOutput(); err != nil {
		t.Errorf("the project's check fails on the result: %v\n%s", err, b)
	}

	// The main agent checks the merged result only after the last writer's piece was merged, and the reviewer starts after the web's fix.
	var lastMerge, firstCheck, reviewerSpawn, webFix uint64
	if err := events.Scan(filepath.Join(rep.Dir, "events.jsonl"), func(e events.Event) error {
		var p struct {
			ID    string
			Name  string
			Turn  int
			State string
			Input struct{ Command string }
		}
		if json.Unmarshal(e.Data, &p) != nil {
			return nil
		}
		switch {
		case e.Type == tree.EventMerge && firstCheck == 0:
			lastMerge = e.Seq
		case e.Type == events.TypeToolCall && e.Agent == session.RootAgent && p.Name == "bash" && firstCheck == 0:
			firstCheck = e.Seq
		case e.Type == tree.EventState && e.Agent == "fe-1" && p.Turn == 2 && p.State == tree.StateIdle:
			webFix = e.Seq
		case e.Type == tree.EventSpawn && e.Agent == "rv-1":
			reviewerSpawn = e.Seq
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if lastMerge == 0 || firstCheck == 0 || webFix == 0 || reviewerSpawn == 0 {
		t.Fatalf("the log lacks a merge (%d), the main agent's check (%d), the web's second turn (%d) or the reviewer's spawn (%d)", lastMerge, firstCheck, webFix, reviewerSpawn)
	}
	if firstCheck < lastMerge {
		t.Errorf("the main agent ran its check (seq %d) before the last merge (seq %d)", firstCheck, lastMerge)
	}
	if reviewerSpawn < webFix {
		t.Errorf("the reviewer started (seq %d) before the web's fix was done (seq %d)", reviewerSpawn, webFix)
	}
}

func TestAnUnknownScenarioIsRefused(t *testing.T) {
	if _, err := Run(context.Background(), Options{Scenario: "casino"}); err == nil || !strings.Contains(err.Error(), "unknown scenario") {
		t.Fatalf("got %v", err)
	}
}

// The shop's check is a real script: it passes on the project as it starts, and fails on the two mistakes the scenario plants.
func TestTheShopsCheckPassesOnTheStartAndFailsOnItsRules(t *testing.T) {
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("needs sh")
	}
	run := func(dir string) (string, bool) {
		cmd := exec.Command("sh", "verify.sh")
		cmd.Dir = dir
		b, err := cmd.CombinedOutput()
		return string(b), err == nil
	}
	dir := t.TempDir()
	for name, body := range shopFiles() {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if out, ok := run(dir); !ok {
		t.Fatalf("the project as it starts must pass its own check:\n%s", out)
	}
	write := func(name, body string) {
		t.Helper()
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("shop/catalogue/port.go", "package catalogue\n\nconst DefaultPort = 8080\n")
	if out, ok := run(dir); !ok {
		t.Fatalf("one DefaultPort is the rule:\n%s", out)
	}
	write("shop/web/port.go", "package web\n\nconst DefaultPort = 8080\n")
	if out, ok := run(dir); ok || !strings.Contains(out, "2 definitions of DefaultPort") {
		t.Fatalf("two DefaultPort definitions must fail the check (the check of the merged result):\n%s", out)
	}
	write("shop/web/port.go", "const X = 1\n")
	if out, ok := run(dir); ok || !strings.Contains(out, "package clause") {
		t.Fatalf("a Go file with no package clause must fail:\n%s", out)
	}
	write("shop/web/port.go", "package web\n\n// FIXME\n")
	if out, ok := run(dir); ok || !strings.Contains(out, "FIXME") {
		t.Fatalf("FIXME must fail:\n%s", out)
	}
}

// The cart's own check is what a writer loops on: it fails while the marker is there and passes when it is gone.
func TestTheCartsCheckFailsUntilTheRoundingIsDone(t *testing.T) {
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("needs sh")
	}
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "shop/cart"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "checks.sh"), []byte(checksScript), 0o644); err != nil {
		t.Fatal(err)
	}
	for body, want := range map[string]bool{cartGoFirst: false, cartGoFixed: true} {
		if err := os.WriteFile(filepath.Join(dir, "shop/cart/cart.go"), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command("sh", "checks.sh")
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		if (err == nil) != want {
			t.Errorf("checks.sh on %.40q...: passed=%v, want %v\n%s", body, err == nil, want, out)
		}
	}
}
