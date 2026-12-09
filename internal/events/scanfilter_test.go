package events

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// TestScanFilterDecodesOnlyWhatItKeeps checks that ScanFilter gives fn exactly the events Scan gives that keep accepts, in order,
// whatever the shape of a line: the envelope a Log writes, data before the type, a type with an escape, a nested "type" key in the
// data, and a damaged line.
func TestScanFilterDecodesOnlyWhatItKeeps(t *testing.T) {
	lines := []string{
		`{"seq":1,"ts":"2026-01-02T03:04:05Z","session":"s","type":"session.start","data":{"type":"perm.state"}}`,
		`{"seq":2,"ts":"2026-01-02T03:04:06Z","session":"s","agent":"main","type":"turn.append","data":{"id":1}}`,
		`{"seq":3,"ts":"2026-01-02T03:04:07Z","session":"s","agent":"main","type":"perm.state","data":{"mode":"plan"}}`,
		`{"data":{"mode":"default"},"type":"perm.state","seq":4,"ts":"2026-01-02T03:04:08Z","session":"s","agent":"web-1"}`,
		`{"seq":5,"ts":"2026-01-02T03:04:09Z","session":"s","agent":"main","type":"perm.state","data":{"mode":"accept-edits"}}`,
		`{"seq":6,"ts":"2026-01-02T03:04:10Z","session":"s","agent":"main","type":"perm.state","data":{"mode":`,
		`{"seq":7,"ts":"2026-01-02T03:04:11Z","session":"s","agent":"web-1","type":"tool.call","data":{"name":"read","input":{"type":"perm.state"}}}`,
	}
	path := filepath.Join(t.TempDir(), "events.jsonl")
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	keep := Types(TypePermState)
	var want []uint64
	errScan := Scan(path, func(e Event) error {
		if keep(Head{Type: e.Type, Agent: e.Agent}) {
			want = append(want, e.Seq)
		}
		return nil
	})
	var got []uint64
	var heads []string
	errFilter := ScanFilter(path, func(h Head) bool { heads = append(heads, h.Type+"/"+h.Agent); return keep(h) }, func(e Event) error {
		if e.Type != TypePermState {
			t.Errorf("fn got a %s", e.Type)
		}
		got = append(got, e.Seq)
		return nil
	})
	if strings.Join(u64s(got), ",") != "3,4,5" || strings.Join(u64s(want), ",") != "3,4,5" {
		t.Fatalf("ScanFilter gave %v, Scan %v; want 3,4,5", got, want)
	}
	if !errors.Is(errScan, ErrCorruptLog) {
		t.Fatalf("Scan: %v, want the damaged line counted", errScan)
	}
	if !errors.Is(errFilter, ErrCorruptLog) {
		t.Fatalf("ScanFilter: %v, want a damaged line it kept by its envelope counted", errFilter)
	}
	if heads[0] != "session.start/" || heads[1] != "turn.append/main" || heads[6] != "tool.call/web-1" {
		t.Fatalf("keep saw %v", heads)
	}
	// AgentTypes keeps one agent's events
	got = nil
	_ = ScanFilter(path, AgentTypes("web-1", TypePermState, TypeToolCall), func(e Event) error { got = append(got, e.Seq); return nil })
	if strings.Join(u64s(got), ",") != "4,7" {
		t.Fatalf("AgentTypes(web-1) gave %v, want 4,7", got)
	}
}

func u64s(v []uint64) []string {
	out := make([]string, len(v))
	for i, n := range v {
		out[i] = strconv.FormatUint(n, 10)
	}
	return out
}

// TestScanFilterSkipsDamageItDoesNotKeep checks that a damaged line keep turns away by its envelope is not counted, while Scan counts
// it, and that a torn last line is decoded before keep sees it, so keep never reads half a line.
func TestScanFilterSkipsDamageItDoesNotKeep(t *testing.T) {
	path := filepath.Join(t.TempDir(), "events.jsonl")
	body := `{"seq":1,"ts":"2026-01-02T03:04:05Z","session":"s","agent":"main","type":"perm.state","data":{"mode":"plan"}}` + "\n" +
		`{"seq":2,"ts":"2026-01-02T03:04:06Z","session":"s","agent":"main","type":"tool.call","data":{"name":` + "\n" +
		`{"seq":3,"ts":"2026-01-02T03:04:07Z","session":"s","agent":"web-9","type":"tool.call","data":{"na`
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := Scan(path, func(Event) error { return nil }); !errors.Is(err, ErrCorruptLog) {
		t.Fatalf("Scan: %v, want the damaged line counted", err)
	}
	var agents []string
	err := ScanFilter(path, func(h Head) bool { agents = append(agents, h.Agent); return h.Type == TypePermState }, func(Event) error { return nil })
	if err != nil {
		t.Fatalf("ScanFilter: %v, want nil: the only damaged complete line is one it does not keep", err)
	}
	if strings.Join(agents, ",") != "main,main" {
		t.Fatalf("keep saw agents %v; the torn last line must not reach it", agents)
	}
}
