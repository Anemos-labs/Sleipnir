package acpserve

import "testing"

// A message id names one message: each response's reasoning is a thought of its own (not one merged across the turn's tool calls),
// and a session's next turn starts on ids its earlier turns did not use, so a client that groups chunks by id keeps the answers apart.
func TestMessageIDsAreOnePerMessage(t *testing.T) {
	sess := &Session{ID: "S"}
	turn1 := &Job{sess: sess, gen: map[string]int{}, turn: "a"}
	think1 := turn1.messageID("main", true)
	say1 := turn1.messageID("main", false)
	turn1.gen[agentName("main")]++ // the response ended
	think2 := turn1.messageID("main", true)
	if think1 == think2 {
		t.Errorf("two responses' reasoning share the id %s", think1)
	}
	if think1 == say1 {
		t.Errorf("a thought and an answer share the id %s", think1)
	}
	turn2 := &Job{sess: sess, gen: map[string]int{}, turn: "b"}
	if say := turn2.messageID("main", false); say == say1 {
		t.Errorf("the next turn's first answer reuses %s", say)
	}
}
