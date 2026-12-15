package state

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func TestJobLabelsInFeed(t *testing.T) {
	for _, key := range []string{"id", "job_id"} {
		t.Run(key, func(t *testing.T) { checkJobLabelsInFeed(t, key) })
	}
}

func checkJobLabelsInFeed(t *testing.T, key string) {
	b, st := newB(), New()
	job := map[string]any{"id": "job_70", "command": "make lint", "description": "Check formatting", "status": "started"}
	apply(t, st, b.Emit("w", "tool.job", job))
	job["status"], job["urls"] = "serving", []string{"http://localhost:1234"}
	apply(t, st, b.Emit("w", "tool.job", job))
	job["status"], job["exit"] = "exited", 2
	apply(t, st, b.Emit("w", "tool.job", job))
	apply(t, st, b.Call("main", "c", "bash_output", map[string]any{key: "job_70"}))
	apply(t, st, b.Result("main", "c", "bash_output", false, 1))
	feed := st.Snapshot().Feed
	if len(feed) != 3 || !strings.Contains(feed[0].Text, "http://localhost:1234") || !strings.Contains(feed[1].Text, "exited 2") || feed[1].Glyph != GlyphFail {
		t.Fatalf("job activity lost: %+v", feed)
	}
	for _, line := range feed {
		if !strings.Contains(line.Text, "Check formatting") || strings.Contains(line.Text, "job_70") || !strings.Contains(strings.ToLower(line.Text), "bash") {
			t.Errorf("job activity needs a tool and description, got %+v", line)
		}
	}
}

func TestJobLabelsFromOlderEvents(t *testing.T) {
	b, st := newB(), New()
	apply(t, st, b.Emit("main", "tool.job", map[string]any{"id": "job_1", "command": "make lint", "status": "started"}))
	apply(t, st, b.Emit("main", "tool.job", map[string]any{"id": "job_2", "command": "make test", "status": "started"}))
	apply(t, st, b.Call("main", "c", "bash_kill", map[string]any{"id": "job_1"}))
	if got := agentOf(t, st.Snapshot(), "main").ToolSummary; got != "make lint" {
		t.Fatalf("job without a description should use its own command, got %q", got)
	}
	st.Reset()
	apply(t, st, b.Call("main", "c", "bash_output", map[string]any{"id": "job_1"}))
	if got := agentOf(t, st.Snapshot(), "main").ToolSummary; got != "job_1" {
		t.Fatalf("job from another session should not supply a label, got %q", got)
	}
}

func TestFeedIsABoundedRingOfShortCleanLines(t *testing.T) {
	b := newB()
	st := New()
	n := FeedCap + 57
	for i := 0; i < n; i++ {
		id := fmt.Sprintf("c%d", i)
		apply(t, st, b.Call("w", id, "bash", map[string]any{"command": fmt.Sprintf("echo %d", i)}))
		b.Advance(ms(3))
		apply(t, st, b.Result("w", id, "bash", i%2 == 0, 3))
	}
	sn := st.Snapshot()
	if len(sn.Feed) != FeedCap {
		t.Fatalf("feed has %d lines", len(sn.Feed))
	}
	last := sn.Feed[len(sn.Feed)-1]
	if last.Text != fmt.Sprintf("bash echo %d", n-1) || last.Kind != FeedToolErr || last.Glyph != GlyphFail || last.Detail != "3 ms" || last.Agent != "w" || last.Seq != b.Seq() {
		t.Errorf("last line %+v", last)
	}
	if first := sn.Feed[0]; first.Seq >= last.Seq || first.Text != fmt.Sprintf("bash echo %d", n-FeedCap) {
		t.Errorf("first line %+v", first)
	}
	if ok := sn.Feed[len(sn.Feed)-2]; ok.Kind != FeedTool || ok.Glyph != GlyphOK {
		t.Errorf("a result that succeeded: %+v", ok)
	}

	// Text that comes from a model, a tool or a peer is made one short line with nothing in it that a terminal would act on.
	st2 := New()
	evil := "rm -rf /\x1b]52;c;Y2xpcGJvYXJk\x07\x1b[2J‮reversed​ zero\nwidth\r\n" + strings.Repeat("A", 500)
	apply(t, st2, b.Call("w", "e1", "bash", map[string]any{"command": evil}))
	apply(t, st2, b.Result("w", "e1", "bash", false, 1))
	apply(t, st2, b.Emit("w", "mail.send", map[string]any{"id": "m", "from": "w\x1b[31m", "to": "mgr\x00", "text": evil}))
	bs, _ := json.Marshal(st2.Snapshot())
	for _, bad := range []string{`\u001b`, `\u0007`, `\u0000`, `‮`, `​`, `\n`, `\r`} {
		if strings.Contains(string(bs), bad) {
			t.Errorf("the snapshot holds %s", bad)
		}
	}
	for _, l := range st2.Snapshot().Feed {
		if n := len([]rune(l.Text)); n > textLine {
			t.Errorf("a feed line of %d runes: %q", n, l.Text)
		}
	}
	if a := agentOf(t, st2.Snapshot(), "w"); len([]rune(a.ToolSummary)) > textShort {
		t.Errorf("summary %q", a.ToolSummary)
	}
}

func TestCleanMakesAnyTextOneSafeLine(t *testing.T) {
	cases := []struct {
		in   string
		max  int
		want string
	}{
		{"", 10, ""},
		{"plain", 10, "plain"},
		{"  padded \t and\n\nspread  ", 40, "padded and spread"},
		{"a\x1b[31mred", 40, "a [31mred"},
		{"bell\x07here", 40, "bell here"},
		{"zero​width‮flip", 40, "zerowidthflip"},
		{"line sep", 40, "line sep"},
		{"toolongtoolong", 8, "toolong…"},
		{"ab cd ef", 3, "ab…"},
		{"ab cd ef", 1, "…"},
		{"日本語のテキスト", 4, "日本語…"},
		{"bad\xffbyte", 40, "bad�byte"},
		{"x", 0, ""},
		{"\x00\x01\x02", 10, ""},
	}
	for _, c := range cases {
		if got := clean(c.in, c.max); got != c.want {
			t.Errorf("clean(%q, %d) = %q, want %q", c.in, c.max, got, c.want)
		}
	}
	if got := clean(strings.Repeat("é", 100), 10); len([]rune(got)) != 10 || !strings.HasSuffix(got, "…") {
		t.Errorf("a cut ends in an ellipsis and is exactly max runes: %q", got)
	}
}

func TestFormattersAreExact(t *testing.T) {
	for in, want := range map[int64]string{-5: "0 ms", 0: "0 ms", 340: "340 ms", 999: "999 ms", 1000: "1.0 s", 1400: "1.4 s", 9949: "9.9 s", 10000: "10 s", 59999: "59 s", 60000: "1m00s", 125000: "2m05s", 3600000: "1h00m", 3720000: "1h02m"} {
		if got := fmtDur(in); got != want {
			t.Errorf("fmtDur(%d) = %q, want %q", in, got, want)
		}
	}
	for in, want := range map[int]string{0: "0", 999: "999", 1000: "1.0k", 2400: "2.4k", 9999: "10.0k", 10000: "10k", 31200: "31k", 999999: "999k", 1000000: "1.0M", 1200000: "1.2M"} {
		if got := fmtTok(in); got != want {
			t.Errorf("fmtTok(%d) = %q, want %q", in, got, want)
		}
	}
	for in, want := range map[float64]string{0: "$0", 0.0004: "$0.0004", 0.31: "$0.31", 9.999: "$10.00", 12.4: "$12.4", 20: "$20.0"} {
		if got := fmtUSD(in); got != want {
			t.Errorf("fmtUSD(%v) = %q, want %q", in, got, want)
		}
	}
	for _, c := range []struct{ a, b string }{{"be-2", "be-10"}, {"a", "b"}, {"w-9", "w-10"}, {"x1", "x01a"}, {"", "a"}, {"T2", "T10"}, {"a", "a1"}} {
		if !idLess(c.a, c.b) || idLess(c.b, c.a) {
			t.Errorf("idLess(%q, %q) should hold one way only", c.a, c.b)
		}
	}
	if idLess("a1", "a1") || idLess("", "") {
		t.Error("idLess is irreflexive")
	}
	// Two ids that differ only in leading zeros are still ordered.
	if idLess("a01", "a1") == idLess("a1", "a01") {
		t.Error("a total order")
	}
	if taskNum("T12") != 12 || taskNum("x") < 1<<30 || taskNum("T") < 1<<30 || taskNum("T1x") < 1<<30 {
		t.Error("taskNum")
	}
}

func TestRingKeepsTheNewestAndAddressesByAbsoluteIndex(t *testing.T) {
	r := newRing[int](3)
	for i := 0; i < 2; i++ {
		r.push(i)
	}
	if got := fmt.Sprint(r.slice()); got != "[0 1]" {
		t.Errorf("%s", got)
	}
	for i := 2; i < 8; i++ {
		r.push(i)
	}
	if got := fmt.Sprint(r.slice()); got != "[5 6 7]" || r.len() != 3 || r.total != 8 {
		t.Errorf("%s len %d total %d", got, r.len(), r.total)
	}
	if p, ok := r.byAbs(7); !ok || *p != 7 {
		t.Error("byAbs(7)")
	}
	if _, ok := r.byAbs(4); ok {
		t.Error("index 4 was pushed out")
	}
	if p, ok := r.byAbs(5); !ok || *p != 5 {
		t.Error("byAbs(5)")
	}
	if _, ok := r.byAbs(8); ok {
		t.Error("index 8 does not exist yet")
	}
	var zero ring[int]
	zero.push(1)
	if zero.len() != 0 || zero.slice() != nil {
		t.Error("a ring of capacity zero holds nothing")
	}
	r.reset()
	if r.len() != 0 || r.total != 0 {
		t.Error("reset")
	}
}
