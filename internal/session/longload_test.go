package session_test

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/anemos-labs/sleipnir/internal/events"
	"github.com/anemos-labs/sleipnir/internal/events/eventstest"
	"github.com/anemos-labs/sleipnir/internal/provider/mock"
	"github.com/anemos-labs/sleipnir/internal/session"
)

// longSession is a resumable session whose log holds steps synthetic steps of the main agent (eventstest.LongLog) between two real
// runs, the second of which saved the snapshot a resume starts from. It returns the options that resume it.
func longSession(tb testing.TB, steps int) session.Options {
	tb.Helper()
	repo := newRepo(tb)
	client, model := startMock(tb, func(*mock.Call) mock.Reply { return mock.Reply{Text: "ok"} })
	o := opts(tb, repo, client, model)
	run := func() {
		s, err := session.New(context.Background(), o)
		if err != nil {
			tb.Fatal(err)
		}
		if o.Resume != "" {
			// The synthetic log ends mid-plan. The greeting starts a separate task.
			s.ClearGoalPlan()
		}
		if _, err := s.Run(context.Background(), "hello"); err != nil {
			tb.Fatal(err)
		}
		if err := s.Close(); err != nil {
			tb.Fatal(err)
		}
		o.Resume = o.Dir
	}
	run()
	if err := eventstest.LongLog(o.Dir, filepath.Base(o.Dir), session.RootAgent, steps); err != nil {
		tb.Fatal(err)
	}
	run()
	return o
}

// resumeTime opens the session o resumes and closes it again, and reports how long the opening took.
func resumeTime(tb testing.TB, o session.Options) time.Duration {
	tb.Helper()
	t0 := time.Now()
	s, err := session.New(context.Background(), o)
	took := time.Since(t0)
	if err != nil {
		tb.Fatal(err)
	}
	if err := s.Close(); err != nil {
		tb.Fatal(err)
	}
	return took
}

// decodeTime is how long decoding every event of the log in dir once takes (events.Scan): the unit a resume's cost is measured in,
// so that the bound holds on a slow machine and under the race detector alike.
func decodeTime(tb testing.TB, dir string) time.Duration {
	tb.Helper()
	t0 := time.Now()
	n := 0
	if err := events.Scan(filepath.Join(dir, "events.jsonl"), func(events.Event) error { n++; return nil }); err != nil {
		tb.Fatal(err)
	}
	if n < 1000 {
		tb.Fatalf("the log holds %d events", n)
	}
	return time.Since(t0)
}

// Resuming a long session reads its log a few times over, but decodes little of it: the readers that restore plans, the goal,
// permissions, agents, effort, hooks and layers turn the lines they do not want away by their envelope, the main agent's turns are
// counted without being decoded, and the archive of its turns is re-indexed only when something first recalls one. A resume that
// decoded the whole log several times (the archive re-index, which also re-read every turn's blob, a resume check that decoded
// every line, a scan for the snapshot that decoded every turn) took eight times as long as one decoding of it on this log (eleven
// on one of 200,000 events); this one is held to six.
func TestResumingALongSessionDecodesLittleOfItsLog(t *testing.T) {
	if testing.Short() || raceEnabled {
		t.Skip("writes and resumes a 30 MB session log, and measures time: not under -short or the race detector")
	}
	o := longSession(t, 6000) // 36,000 events, about 30 MB
	unit := min(decodeTime(t, o.Dir), decodeTime(t, o.Dir))
	took := min(resumeTime(t, o), resumeTime(t, o))
	const bound = 6
	if took > bound*unit {
		t.Errorf("resuming took %v, %.1f times the %v of one decoding of the log (at most %d)", took, float64(took)/float64(unit), unit, bound)
	}
	t.Logf("resume %v, one decoding of the log %v (%.1fx)", took, unit, float64(took)/float64(unit))
}

// BenchmarkResumeLongSession resumes a session of 200,000 events (33,000 steps of the main agent, about 170 MB).
func BenchmarkResumeLongSession(b *testing.B) {
	o := longSession(b, 33_000)
	b.ResetTimer()
	for b.Loop() {
		resumeTime(b, o)
	}
}
