package translate

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/anemos-labs/sleipnir/internal/core"
	"github.com/anemos-labs/sleipnir/internal/tools"
)

// A picture a tool returned (a read image, a screenshot) travels with its row as its blob reference, in a live session and in a
// replayed or followed log alike, so that the page shows it whatever the model is later given in its place. A reference that is not
// a blob hash is left out.
func TestToolRowsCarryThePicturesTheirCallReturned(t *testing.T) {
	pic := core.Hash(strings.Repeat("ab", 32))
	images := func(rows []map[string]any) []string {
		for _, r := range rows {
			if l, ok := r["images"].([]any); ok {
				var out []string
				for _, x := range l {
					out = append(out, x.(string))
				}
				return out
			}
		}
		return nil
	}
	// live: the sink's tool end
	h := newHarness(t, Config{Root: "/work", StartedAt: t0})
	s := h.tr.Sink()
	cl := call("c1", "read", map[string]any{"path": "/work/shots/look.png"})
	s.ToolStart("main", cl)
	s.ToolEnd("main", cl, &tools.Result{Text: "Image shots/look.png (image/png, 312.5 KB)", Blocks: []core.Block{
		{Kind: core.BlockImage, MediaType: "image/png", MediaRef: string(pic)},
		{Kind: core.BlockImage, MediaType: "image/png", MediaRef: "not-a-hash"},
	}}, time.Millisecond)
	h.drain()
	if got := images(ofKind(h.decoded(), "tool")); !slices.Equal(got, []string{string(pic)}) {
		t.Errorf("live row's images %q, want %q", got, pic)
	}
	// a log: tool.result names the images
	b := newLog(t0)
	b.add(0, "", "session.start", map[string]any{"root": "/work"})
	b.add(time.Millisecond, "main", "tool.call", map[string]any{"id": "c1", "name": "read", "input": map[string]any{"path": "shots/look.png"}})
	b.add(time.Millisecond, "main", "tool.result", map[string]any{"id": "c1", "name": "read", "error": false, "ms": 1, "images": []string{string(pic)}})
	b.add(time.Millisecond, "main", "turn.append", map[string]any{"role": "user", "blocks": []map[string]any{
		{"kind": "tool_result", "tool_id": "c1", "result": []map[string]any{{"kind": "text", "text": "Image shots/look.png"}}}}})
	b.add(time.Second, "", "session.end", map[string]any{"reason": "other"})
	raws, err := Replay(context.Background(), recordedDir(t, encodeLog(b.evs)), Config{})
	if err != nil {
		t.Fatal(err)
	}
	if got := images(ofKind(decodeAll(t, toRaws(raws)), "tool")); !slices.Equal(got, []string{string(pic)}) {
		t.Errorf("replayed row's images %q, want %q", got, pic)
	}
	if got := images(ofKind(translateLog(t, b.evs, "/work", true).decoded(), "tool")); !slices.Equal(got, []string{string(pic)}) {
		t.Errorf("followed row's images %q, want %q", got, pic)
	}
}
