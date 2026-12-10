package session

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"
)

// writeLog writes a session log of events (type, agent, data) at times from t0, one second apart, and sets the directory's and the
// log's modification time to mod.
func writeLog(t *testing.T, dir string, t0, mod time.Time, evs ...[3]any) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	for i, e := range evs {
		data, _ := json.Marshal(e[2])
		line, _ := json.Marshal(map[string]any{"seq": i + 1, "ts": t0.Add(time.Duration(i) * time.Second), "type": e[0], "agent": e[1], "data": json.RawMessage(data)})
		b.Write(line)
		b.WriteByte('\n')
	}
	log := filepath.Join(dir, "events.jsonl")
	if err := os.WriteFile(log, []byte(b.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{log, dir} {
		if err := os.Chtimes(p, mod, mod); err != nil {
			t.Fatal(err)
		}
	}
}

func TestStateRootIsTheOneDefinition(t *testing.T) {
	t.Setenv("SLEIPNIR_HOME", "")
	if got := StateRoot("/home/x"); got != filepath.Join("/home/x", ".sleipnir") {
		t.Errorf("StateRoot = %q", got)
	}
	if got, want := StateRoot("/home/x"), stateRoot("/home/x"); got != want {
		t.Errorf("StateRoot %q differs from the session's own %q", got, want)
	}
	t.Setenv("SLEIPNIR_HOME", "/state")
	if got := StateRoot("/home/x"); got != "/state" {
		t.Errorf("SLEIPNIR_HOME is the state directory: %q", got)
	}
	if got := SessionsDir(""); got != filepath.Join("/state", "sessions") {
		t.Errorf("SessionsDir = %q", got)
	}
}

func TestSummarizeReadsWhatAListingShows(t *testing.T) {
	dir := t.TempDir()
	t0 := time.Date(2026, 10, 1, 9, 0, 0, 0, time.UTC)
	writeLog(t, dir, t0, t0,
		[3]any{"session.start", "", map[string]any{"model": "m-1", "cwd": "/p/sub", "root": "/p"}},
		[3]any{"user.input", "mgr", map[string]any{"text": "do the task", "origin": "task"}},
		[3]any{"user.input", "mgr", map[string]any{"text": "   \n "}},
		[3]any{"user.input", "mgr", map[string]any{"text": "  fix\tthe   failing\n test  "}},
		[3]any{"user.input", "mgr", map[string]any{"text": "second prompt"}},
		[3]any{"agent.spawn", "be-1", map[string]any{}},
		[3]any{"session.end", "", map[string]any{"cost_usd": 0.5, "reason": "exit"}},
		[3]any{"session.start", "", map[string]any{"model": "m-2"}},
		[3]any{"perm.state", "", map[string]any{"mode": "bypass", "git": "local"}},
		[3]any{"session.end", "", map[string]any{"cost_usd": 1.25, "reason": "interrupted"}},
	)
	s := Summarize(filepath.Join(dir, "events.jsonl"))
	if s.Model != "m-2" || s.CostUSD != 1.25 || s.Mode != "bypass" {
		t.Errorf("the last run's model, cost and mode: %q %v %q", s.Model, s.CostUSD, s.Mode)
	}
	if s.First != "fix the failing test" {
		t.Errorf("the first prompt a person typed, on one line: %q", s.First)
	}
	if s.Cwd != "/p/sub" || s.Root != "/p" || s.Agents != 2 || s.EndReason != "interrupted" || s.Open {
		t.Errorf("summary: %+v", s)
	}
	if !s.Started.Equal(t0) || !s.Last.Equal(t0.Add(9*time.Second)) {
		t.Errorf("times: %v %v", s.Started, s.Last)
	}
	if s := Summarize(filepath.Join(dir, "none.jsonl")); !reflect.DeepEqual(s, Summary{}) {
		t.Errorf("a log that cannot be read: %+v", s)
	}
}

// A run that wrote no session.end (it is still running, or its process died) costs what its responses report: a 15-hour run on a
// ChatGPT plan reads as the plan's figure, not $0.00, and a run resumed after one that ended adds its responses to that end's figures.
// The agents are the session's: the harness's own writers, and the mailman of an older release's log, are none of them.
func TestSummarizeCountsARunThatHasNotEnded(t *testing.T) {
	dir := t.TempDir()
	t0 := time.Date(2026, 10, 15, 0, 37, 0, 0, time.UTC)
	writeLog(t, dir, t0, t0,
		[3]any{"session.start", "", map[string]any{"model": "gpt-6-luna"}},
		[3]any{"agent.spawn", "harness", map[string]any{"id": "mm-1", "role": "mailman", "service": true}},
		[3]any{"model.response", "mgr", map[string]any{"cost_usd": 0, "list_usd": 1.25}},
		[3]any{"model.response", "be-1", map[string]any{"cost_usd": 0.5}},
		[3]any{"model.response", "mm-1", map[string]any{"cost_usd": 0, "list_usd": 0.75}},
		[3]any{"model.response", "fe-1", map[string]any{"cost_usd": -3}},
		[3]any{"model.response", "fe-1", json.RawMessage(`{"cost_usd":1,"list_usd":1e400}`)},
		[3]any{"board.op", "harness", map[string]any{}},
		[3]any{"workspace.create", "_integration", map[string]any{}},
		[3]any{"mail.send", "harness", map[string]any{}},
	)
	s := Summarize(filepath.Join(dir, "events.jsonl"))
	if !s.Open || s.CostUSD != 0.5 || s.ListUSD != 2 || !s.Plan {
		t.Errorf("an open run: cost %v, list %v, plan %v, open %v", s.CostUSD, s.ListUSD, s.Plan, s.Open)
	}
	if s.Agents != 3 {
		t.Errorf("agents %d (want mgr, be-1, fe-1)", s.Agents)
	}
	writeLog(t, dir, t0, t0,
		[3]any{"session.start", "", map[string]any{"model": "m"}},
		[3]any{"model.response", "mgr", map[string]any{"cost_usd": 0.25}},
		[3]any{"session.end", "", map[string]any{"cost_usd": 1.5, "reason": "exit"}},
		[3]any{"session.start", "", map[string]any{"model": "m"}},
		[3]any{"model.response", "mgr", map[string]any{"cost_usd": 0.25}},
	)
	if s := Summarize(filepath.Join(dir, "events.jsonl")); s.CostUSD != 1.75 || s.Plan {
		t.Errorf("a resumed run: the end's figure and the responses after it: %v (plan %v)", s.CostUSD, s.Plan)
	}
	writeLog(t, dir, t0, t0,
		[3]any{"session.start", "", map[string]any{"model": "m"}},
		[3]any{"model.response", "mgr", map[string]any{"cost_usd": 0.25}},
		[3]any{"session.end", "", map[string]any{"cost_usd": 0.3, "reason": "exit"}},
	)
	if s := Summarize(filepath.Join(dir, "events.jsonl")); s.CostUSD != 0.3 {
		t.Errorf("an ended run: its session.end says what it cost: %v", s.CostUSD)
	}
}

// A session that ran /model resumes on the model it last ran on: the summary applies the model.switch events after the
// session.start, so a listing and a resume name the switch's model and provider, not the one the session started with.
func TestSummarizeAppliesTheLastModelSwitch(t *testing.T) {
	dir := t.TempDir()
	t0 := time.Date(2026, 11, 2, 8, 0, 0, 0, time.UTC)
	writeLog(t, dir, t0, t0,
		[3]any{"session.start", "", map[string]any{"model": "m-a", "provider": "openai", "cwd": "/p"}},
		[3]any{"user.input", "mgr", map[string]any{"text": "go"}},
		[3]any{"model.switch", "", map[string]any{"from": "m-a", "to": "m-b", "provider": "anthropic"}},
		[3]any{"model.response", "mgr", map[string]any{"cost_usd": 0.1}},
		[3]any{"session.end", "", map[string]any{"cost_usd": 0.2, "reason": "exit"}},
	)
	s := Summarize(filepath.Join(dir, "events.jsonl"))
	if s.Model != "m-b" || s.Provider != "anthropic" {
		t.Errorf("the summary names %q on %q, want the last switch m-b on anthropic", s.Model, s.Provider)
	}
	// A switch without a provider leaves the start's provider in place: the bare id alone cannot route a resume.
	writeLog(t, dir, t0, t0,
		[3]any{"session.start", "", map[string]any{"model": "m-a", "provider": "openai"}},
		[3]any{"model.switch", "", map[string]any{"from": "m-a", "to": "m-b"}},
	)
	if s := Summarize(filepath.Join(dir, "events.jsonl")); s.Model != "m-b" || s.Provider != "openai" {
		t.Errorf("a provider-less switch: %q on %q, want m-b on openai", s.Model, s.Provider)
	}
}

func TestListRecordedNewestFirstWithLocksAndNames(t *testing.T) {
	home := t.TempDir()
	t.Setenv("SLEIPNIR_HOME", filepath.Join(home, "state"))
	root := SessionsDir(home)
	now := time.Now()
	// On the second, which is the resolution of a stacked filesystem's timestamps (ecryptfs keeps no fraction), so that a time
	// the test set is a time it can compare against.
	now = now.Truncate(time.Second)
	old, older := now.Add(-48*time.Hour), now.Add(-96*time.Hour)
	a := filepath.Join(root, "20261001-090000-aaaaaa")
	b := filepath.Join(root, "20261002-090000-bbbbbb")
	writeLog(t, a, older, older,
		[3]any{"session.start", "", map[string]any{"model": "m"}},
		[3]any{"user.input", "", map[string]any{"text": "first"}},
		[3]any{"agent.snapshot", "main", map[string]any{}},
		[3]any{"session.end", "", map[string]any{"cost_usd": 0.1, "reason": "exit"}},
	)
	writeLog(t, b, old, old,
		[3]any{"session.start", "", map[string]any{"model": "m"}},
		[3]any{"user.input", "", map[string]any{"text": "second"}},
	)
	if err := os.MkdirAll(filepath.Join(root, "notes"), 0o755); err != nil { // not a session: no log
		t.Fatal(err)
	}
	if err := UpdateMeta(a, func(m *Meta) { m.Name = "shop" }); err != nil {
		t.Fatal(err)
	}
	list, err := ListRecorded(home, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 || list[0].ID != filepath.Base(b) || list[1].ID != filepath.Base(a) {
		t.Fatalf("newest first, sessions only: %+v", list)
	}
	if !list[1].Resumable || list[1].Name != "shop" || list[1].Interrupted || list[1].First != "first" || list[1].Bytes == 0 {
		t.Errorf("a: %+v", list[1])
	}
	if list[0].Resumable || !list[0].Interrupted || list[0].Locked || list[0].Live {
		t.Errorf("b ended without a session.end and nothing holds it: interrupted, not live: %+v", list[0])
	}
	if !list[1].LastWritten.Equal(older) {
		t.Errorf("the rename kept the directory's time: %v, want %v", list[1].LastWritten, older)
	}

	// a session a process holds is locked, live, and not interrupted (it is still being written)
	unlock, err := lockDir(b)
	if err != nil {
		t.Fatal(err)
	}
	list, _ = ListRecorded(home, now)
	if !list[0].Locked || !list[0].Live || list[0].Interrupted {
		t.Errorf("held: %+v", list[0])
	}
	unlock()
	if Locked(b) {
		t.Error("released, it is not held")
	}
	// probing never creates the lock file
	if Locked(a) {
		t.Error("nothing holds a")
	}
	if _, err := os.Stat(filepath.Join(a, ".lock")); err == nil {
		t.Error("probing a session created its lock file")
	}
}

func TestListRecordedWithoutState(t *testing.T) {
	t.Setenv("SLEIPNIR_HOME", filepath.Join(t.TempDir(), "none"))
	list, err := ListRecorded("", time.Now())
	if err != nil || len(list) != 0 {
		t.Fatalf("no state directory: %v %v", list, err)
	}
}

func TestValidID(t *testing.T) {
	for id, ok := range map[string]bool{
		"20261009-221530-a91c3e": true, "20261009-221530-A91C3E": false, "../20261009-221530-a91c3e": false, "": false,
		"20261009-221530-a91c3e/..": false, "2026100-221530-a91c3e": false,
	} {
		if ValidID(id) != ok {
			t.Errorf("ValidID(%q) != %v", id, ok)
		}
	}
}

// Probing a session's lock never takes it: a session starting at that moment (its lockDir) never finds it "in use" because of the
// probe. On Linux the probe reads the kernel's lock table.
func TestLockedProbeNeverCollidesWithAStart(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the probe takes the lock where there is no lock table")
	}
	if readFlocks() == nil {
		t.Skip("no /proc/locks here")
	}
	dir := t.TempDir()
	writeLog(t, dir, time.Now(), time.Now(), [3]any{"session.start", "", map[string]any{}})
	unlock, err := lockDir(dir) // creates the lock file
	if err != nil {
		t.Fatal(err)
	}
	if !Locked(dir) {
		t.Fatal("a held session is not locked")
	}
	unlock()
	stop := make(chan struct{})
	done := make(chan int)
	go func() {
		n := 0
		for {
			select {
			case <-stop:
				done <- n
				return
			default:
				Locked(dir)
				n++
			}
		}
	}()
	failed := 0
	for range 3000 {
		u, err := lockDir(dir)
		if err != nil {
			failed++
			continue
		}
		u()
	}
	close(stop)
	if probes := <-done; failed > 0 {
		t.Fatalf("%d of 3000 starts found the session in use during %d probes", failed, probes)
	}
}

func TestParseFlocks(t *testing.T) {
	table := parseFlocks([]byte("1: FLOCK  ADVISORY  WRITE 4321 fd:01:131073 0 EOF\n1: -> FLOCK  ADVISORY  WRITE 99 fd:01:5 0 EOF\n2: POSIX  ADVISORY  WRITE 7 08:02:9 0 EOF\n3: FLOCK ADVISORY WRITE 1 00:2a:77 0 EOF\n"))
	want := map[flockKey]bool{{0xfd, 1, 131073}: true, {0, 0x2a, 77}: true}
	if !reflect.DeepEqual(table.held, want) {
		t.Errorf("held %v", table.held)
	}
}

// A listing forgets the sessions it no longer finds; a plan reads the logs of the rows a person reads, not of every session.
func TestListingCacheEvictsAndPlanReadsBoundedLogs(t *testing.T) {
	home := t.TempDir()
	t.Setenv("SLEIPNIR_HOME", filepath.Join(home, "state"))
	root := SessionsDir(home)
	old := time.Now().Add(-90 * 24 * time.Hour)
	var dirs []string
	for i := range maxPlanDetail + 5 {
		d := filepath.Join(root, fmt.Sprintf("20250101-%06d-aaaaaa", i))
		writeLog(t, d, old, old.Add(time.Duration(i)*time.Second), [3]any{"user.input", "", map[string]any{"text": "first"}})
		dirs = append(dirs, d)
	}
	p, err := PlanPrune(home, time.Now(), 30*24*time.Hour, 0, nil)
	if err != nil || len(p.Delete) != maxPlanDetail+5 {
		t.Fatalf("plan: %v %d", err, len(p.Delete))
	}
	if p.Delete[0].First != "first" || p.Delete[maxPlanDetail].First != "" || p.Delete[maxPlanDetail].Bytes == 0 {
		t.Errorf("rows %+v / %+v", p.Delete[0], p.Delete[maxPlanDetail])
	}
	if _, err := ListRecorded(home, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(dirs[0]); err != nil {
		t.Fatal(err)
	}
	if _, err := ListRecorded(home, time.Now()); err != nil {
		t.Fatal(err)
	}
	listCache.Lock()
	_, kept := listCache.m[dirs[0]]
	_, other := listCache.m[dirs[1]]
	listCache.Unlock()
	if kept || !other {
		t.Errorf("the cache keeps a deleted session (%v) or forgot a live one (%v)", kept, !other)
	}
}

// A listing row carries the provider the session ran on: a resume that names the model alone would route it to the default
// provider, so the page qualifies a bare id with this before it offers it.
func TestRecordedCarriesTheProviderItRanOn(t *testing.T) {
	dir := t.TempDir()
	t0 := time.Date(2026, 10, 1, 9, 0, 0, 0, time.UTC)
	writeLog(t, dir, t0, t0,
		[3]any{"session.start", "", map[string]any{"model": "claude-x", "provider": "anthropic", "cwd": "/p/a", "root": "/p"}},
		[3]any{"user.input", "", map[string]any{"text": "go"}},
	)
	s := Summarize(filepath.Join(dir, "events.jsonl"))
	if s.Provider != "anthropic" || s.Model != "claude-x" {
		t.Errorf("the summary carries the pair: %+v", s)
	}
	fi, err := os.Stat(dir)
	if err != nil {
		t.Fatal(err)
	}
	li, err := os.Stat(filepath.Join(dir, "events.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	r := recordedOf("demo-session", dir, fi, li, readListing(dir, fi, li))
	if r.Provider != "anthropic" || r.Model != "claude-x" {
		t.Errorf("the listing row carries the pair: %+v", r)
	}
}

// A torn last line (a crash in the middle of a write) is not an event: the summary takes neither its time nor its agent.
func TestSummarizeIgnoresATornLastLine(t *testing.T) {
	dir := t.TempDir()
	t0 := time.Date(2026, 10, 15, 0, 37, 0, 0, time.UTC)
	writeLog(t, dir, t0, t0,
		[3]any{"session.start", "", map[string]any{"model": "m"}},
		[3]any{"model.response", "mgr", map[string]any{"cost_usd": 0.25}},
	)
	path := filepath.Join(dir, "events.jsonl")
	want := Summarize(path)
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString(`{"seq":99,"ts":"2026-10-15T09:00:00Z","session":"s","agent":"be-7","type":"tool.call","data":{"na`)
	_ = f.Close()
	got := Summarize(path)
	if !got.Last.Equal(want.Last) || got.Agents != want.Agents {
		t.Fatalf("after a torn line: last %v agents %d, want %v and %d", got.Last, got.Agents, want.Last, want.Agents)
	}
}
