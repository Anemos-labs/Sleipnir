package agent

import (
	"strings"
	"testing"
)

// A notice sent with SendIf that no longer holds when the agent takes its mail is dropped unread; the rest arrive in order.
func TestAStaleNoticeIsDroppedWhenTheMailIsTaken(t *testing.T) {
	a := &Agent{}
	decided := false
	a.Send("[mail m1 from mgr] first")
	a.SendIf("[mail m2 request from harness] T23 has waited in review", func() bool { return !decided })
	a.SendIf("[mail m3 from harness] still true", func() bool { return true })
	decided = true
	var got []string
	for _, b := range a.takeInbox() {
		got = append(got, b.Text)
	}
	text := strings.Join(got, "\n")
	if strings.Contains(text, "m2") || !strings.Contains(text, "[mail m1 from mgr] first\n[mail m3 from harness] still true") {
		t.Fatalf("the mail taken was %q", text)
	}
	if n := a.PendingInbox(); n != 0 {
		t.Fatalf("%d messages left in the inbox", n)
	}
	a.SendIf("[mail m4 from harness] gone", func() bool { return false })
	if blocks := a.takeInbox(); blocks != nil {
		t.Fatalf("an inbox of stale notices gave %v", blocks)
	}
}

// A stale notice is not counted as waiting mail: the wake of a finished child and the inbox turn ask whether anything
// waits to read, and must not run a turn over a note takeInbox would drop (the child's report was read by agent wait already).
func TestAPendingInboxDoesNotCountStaleNotices(t *testing.T) {
	a := &Agent{}
	if n := a.PendingInbox(); n != 0 {
		t.Fatalf("an empty inbox counts %d", n)
	}
	read := false
	a.SendIf("[harness] Your child agent c1 finished. Read its report with agent action wait (id c1).", func() bool { return !read })
	a.SendIf("[mail m2 from harness] still true", func() bool { return true })
	if n := a.PendingInbox(); n != 2 {
		t.Fatalf("the inbox counts %d waiting messages, want 2 (both notices still hold)", n)
	}
	read = true // the agent read the report through agent wait meanwhile
	if n := a.PendingInbox(); n != 1 {
		t.Fatalf("the inbox counts %d waiting messages after the report was read, want 1 (the live notice only)", n)
	}
}
