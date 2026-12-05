package perm

import (
	"context"
	"sync"
	"testing"
	"time"
)

// The time a check waits for an answer is measured for the call that made it, the time it waited in line behind another agent's
// question included: a write that took milliseconds showed 16 s, the time another agent's question was on the screen before its own.
func TestAskWaitCountsTheWaitBehindAnotherQuestion(t *testing.T) {
	f := newFixture(t)
	const answer = 150 * time.Millisecond
	asked := make(chan struct{}, 2)
	e := askEngine(t, f, Config{}, func(ctx context.Context, r Request) Decision {
		asked <- struct{}{}
		time.Sleep(answer) // a person reads the question
		return Decision{Allow: true}
	})
	first, second := f.request(bash("make one")), f.request(bash("make two"))
	second.Agent = "a2"
	var wg sync.WaitGroup
	wg.Add(1)
	go func() { defer wg.Done(); e.Check(bg, first) }()
	<-asked // the first question is on the screen
	ctx, w := WithAskWait(bg)
	if d := e.Check(ctx, second); !d.Allow {
		t.Fatalf("the second request was refused: %+v", d)
	}
	wg.Wait()
	if got := w.Waited(); got < answer+answer/2 {
		t.Errorf("the second call waited %v for its answer, want its own question's time and most of the first's (at least %v)", got, answer+answer/2)
	}
	ctx, w = WithAskWait(bg)
	if d := e.Check(ctx, f.request(read("{root}/a.go"))); !d.Allow || w.Waited() != 0 {
		t.Errorf("a request allowed without a question waited %v (%+v)", w.Waited(), d)
	}
}
