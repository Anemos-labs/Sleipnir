package translate

import (
	"bytes"
	"context"
	"flag"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/anemos-labs/sleipnir/internal/demo"
	"github.com/anemos-labs/sleipnir/internal/events"
)

// runDemo runs a scenario of the repository's demo in-process (the real harness against its mock endpoint) and returns the session's
// log.
func runDemo(t *testing.T, scenario string, during func(path string)) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("SLEIPNIR_HOME", filepath.Join(dir, "state"))
	path := filepath.Join(dir, "session", "events.jsonl")
	if during != nil {
		during(path)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	if _, err := demo.Run(ctx, demo.Options{Scenario: scenario, Scale: 0.25, Topics: 4, Dir: dir}); err != nil {
		t.Fatal(err)
	}
	return path
}

// A session the demo runs now translates within the journal's rules, with the kinds a run with child agents is made of; followed while
// it is written (the shop) and read afterwards (the handbook).
func TestDemoRunsTranslate(t *testing.T) {
	t.Run("handbook", func(t *testing.T) {
		path := runDemo(t, "handbook", nil)
		var evs []events.Event
		if err := events.Scan(path, func(e events.Event) error { evs = append(evs, e); return nil }); err != nil {
			t.Fatal(err)
		}
		for _, logOnly := range []bool{false, true} {
			h := translateLog(t, evs, "", logOnly)
			raws := h.raws()
			checkStream(t, raws)
			for _, k := range []string{`"k":"state"`, `"k":"req"`, `"k":"use"`, `"k":"layers"`} {
				if !containsRaw(raws, k) {
					t.Errorf("logOnly %v: no %s", logOnly, k)
				}
			}
		}
	})
	t.Run("shop", func(t *testing.T) {
		if testing.Short() {
			t.Skip("the shop scenario takes several seconds")
		}
		tr := New(Config{Tab: "shop"})
		defer tr.Close()
		path := runDemo(t, "shop", func(path string) { tr.Follow(path) })
		waitFor(t, func() bool {
			_, evs, _, _ := tr.Journal()
			return containsRaw(evs, `"k":"final"`) && containsRaw(evs, `"merge":{`)
		})
		_, raws, _, _ := tr.Journal()
		checkStream(t, raws)
		for _, k := range []string{`"k":"tool"`, `"k":"agent"`, `"k":"stream"`, `"k":"compact"`, `"k":"ckpt"`, `"who":"main"`} {
			if !containsRaw(raws, k) {
				t.Errorf("no %s in a followed shop run", k)
			}
		}
		// The script's cache outage is a miss the harness reports when the agent's cache was due warm, which a machine that stalls
		// for longer than the cache's lifetime between two requests turns into an expected miss: the break is required whenever the
		// log recorded the anomaly (the golden of the recorded shop log holds it whatever the machine).
		anomalies := 0
		if err := events.Scan(path, func(e events.Event) error {
			if e.Type == events.TypeCacheAnomaly {
				anomalies++
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		t.Logf("%d cache anomalies in the log", anomalies)
		if anomalies > 0 && !containsRaw(raws, `"k":"break"`) {
			t.Errorf("the log recorded %d cache anomalies and the followed run shows no break", anomalies)
		}
	})
}

// updateShop reruns the demo's shop scenario and records its log as testdata/shop.events.jsonl, the log the golden streams and the
// parity facts are made from. The temporary directory of the run is written as /work, so the file does not depend on the machine.
var updateShop = flag.Bool("update-shop", false, "rerun the demo's shop scenario and rewrite testdata/shop.events.jsonl")

// TestRecordShopLog records the shop log (only with -update-shop).
func TestRecordShopLog(t *testing.T) {
	if !*updateShop {
		t.Skip("records testdata/shop.events.jsonl with -update-shop")
	}
	dir := t.TempDir()
	t.Setenv("SLEIPNIR_HOME", filepath.Join(dir, "home"))
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	if _, err := demo.Run(ctx, demo.Options{Scenario: "shop", Dir: dir}); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(dir, "session", "events.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	real, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{real, dir} {
		b = bytes.ReplaceAll(b, []byte(d), []byte("/work"))
	}
	if err := os.WriteFile(filepath.Join("testdata", "shop.events.jsonl"), b, 0o644); err != nil {
		t.Fatal(err)
	}
}
