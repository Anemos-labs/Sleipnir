package main

import (
	"sync"
	"testing"
)

// Two closes at once of the only two tabs: one is let through and the other is told it is the last, so the strip never ends empty;
// a close whose unpinning failed puts its tab back where it was.
func TestTwoClosesAtOnceLeaveOneTab(t *testing.T) {
	for round := 0; round < 200; round++ {
		a, b := &webTab{}, &webTab{}
		h := &webHostImpl{tabs: []*webTab{a, b}, closing: map[*webTab]bool{}}
		var wg sync.WaitGroup
		var mu sync.Mutex
		allowed := 0
		for _, tab := range []*webTab{a, b} {
			wg.Add(1)
			go func() {
				defer wg.Done()
				if _, ok := h.detachTab(tab); ok {
					mu.Lock()
					allowed++
					mu.Unlock()
				}
			}()
		}
		wg.Wait()
		if allowed != 1 || len(h.tabs) != 1 || len(h.closing) != 1 {
			t.Fatalf("round %d: %d closes allowed, %d tabs left, %d closing", round, allowed, len(h.tabs), len(h.closing))
		}
	}
	a, b, c := &webTab{}, &webTab{}, &webTab{}
	h := &webHostImpl{tabs: []*webTab{a, b, c}, closing: map[*webTab]bool{}}
	i, ok := h.detachTab(b)
	if !ok || i != 1 {
		t.Fatalf("detach: %d %v", i, ok)
	}
	if j, ok := h.detachTab(b); !ok || j != -1 {
		t.Fatalf("a second close of a closing tab: %d %v", j, ok)
	}
	h.reattachTab(b, i)
	if len(h.tabs) != 3 || h.tabs[1] != b || len(h.closing) != 0 {
		t.Fatalf("reattached: %v closing %d", h.tabs, len(h.closing))
	}
}
