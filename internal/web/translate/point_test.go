package translate

import (
	"encoding/json"
	"testing"

	"github.com/anemos-labs/sleipnir/internal/events"
)

// A message read from the log has the point where it starts (its turn's checkpoint, else its turn), not its user.input's: a fork
// before it would keep the message otherwise. The results of tools before it are not part of it.
func TestAMessagesPointIsWhereItStarts(t *testing.T) {
	tr := &Translator{}
	var got []uint64
	for i, e := range []struct{ typ, agent, data string }{
		{"checkpoint", "", `{"id":"cp_0001"}`},
		{"turn.append", "main", `{"id":1,"role":"user","blocks":[{"kind":"text","text":"hi"}]}`},
		{"user.input", "main", `{"text":"hi"}`},
		{"model.request", "main", `{}`},
		{"turn.append", "main", `{"id":3,"role":"user","blocks":[{"kind":"tool_result","tool_id":"c"}]}`},
		{"user.input", "main", `{"text":"steered"}`},
		{"turn.append", "main", `{"id":5,"role":"user","blocks":[{"kind":"text","text":"again"}]}`},
		{"turn.append", "child-1", `{"id":1,"role":"user","blocks":[{"kind":"text","text":"x"}]}`},
		{"user.input", "main", `{"text":"again"}`},
	} {
		ev := events.Event{Seq: uint64(i + 1), Type: e.typ, Agent: e.agent, Data: json.RawMessage(e.data)}
		tr.d.mark.See(ev)
		if e.typ == "user.input" {
			got = append(got, tr.d.mark.Point(ev))
		}
	}
	if len(got) != 3 || got[0] != 1 || got[1] != 6 || got[2] != 7 {
		t.Errorf("points %v, want [1 6 7]", got)
	}
}
