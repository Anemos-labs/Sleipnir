package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/anemos-labs/sleipnir/internal/events"
	"github.com/anemos-labs/sleipnir/internal/web/translate"
	"github.com/anemos-labs/sleipnir/internal/web/wire"
)

// A recorded session's pictures (attached by a person, returned by a tool) are served to its replayed or followed tab from the
// session's own blob store: a picture is served as itself, a blob that is not a picture, a missing one and a ref that is not a hash
// are 404, an id that is not a session's is 400, and a session without a blob store gets none (nothing is created for it).
func TestRecordedSessionsServeTheirPictures(t *testing.T) {
	rg := newRig(t, nil)
	dir := rg.session(sidOld, time.Hour, "look")
	rg.session(sidNew, time.Hour, "none")
	blobs, err := events.NewDirBlobs(filepath.Join(dir, "blobs"))
	if err != nil {
		t.Fatal(err)
	}
	png := append([]byte("\x89PNG\r\n\x1a\n"), make([]byte, 32)...)
	pic, err := blobs.Put(png)
	if err != nil {
		t.Fatal(err)
	}
	txt, err := blobs.Put([]byte("not a picture"))
	if err != nil {
		t.Fatal(err)
	}
	w := rg.do(req{method: "GET", path: "/api/recorded/" + sidOld + "/images/" + string(pic)})
	if w.Code != http.StatusOK || w.Header().Get("Content-Type") != "image/png" || w.Body.Len() != len(png) {
		t.Fatalf("the picture: %d %q %d bytes", w.Code, w.Header().Get("Content-Type"), w.Body.Len())
	}
	for path, want := range map[string]int{
		"/api/recorded/" + sidOld + "/images/" + string(txt):                                                        http.StatusNotFound,
		"/api/recorded/" + sidOld + "/images/" + "0000000000000000000000000000000000000000000000000000000000000000": http.StatusNotFound,
		"/api/recorded/" + sidOld + "/images/nothash":                                                               http.StatusNotFound,
		"/api/recorded/not-an-id/images/" + string(pic):                                                             http.StatusBadRequest,
		"/api/recorded/" + sidNew + "/images/" + string(pic):                                                        http.StatusNotFound,
	} {
		if w := rg.do(req{method: "GET", path: path}); w.Code != want {
			t.Errorf("GET %s: %d, want %d", path, w.Code, want)
		}
	}
	if _, err := os.Stat(filepath.Join(rg.state, "sessions", sidNew, "blobs")); err == nil {
		t.Error("asking a session without a blob store made one")
	}
}

// imageSession writes the recorded session id: a log whose read call returned a picture (tool.result names its blob) and the blob
// store holding it; it returns the picture's bytes and its ref.
func imageSession(t *testing.T, rg *rig, id string) ([]byte, string) {
	t.Helper()
	dir := filepath.Join(rg.state, "sessions", id)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	blobs, err := events.NewDirBlobs(filepath.Join(dir, "blobs"))
	if err != nil {
		t.Fatal(err)
	}
	png := append([]byte("\x89PNG\r\n\x1a\n"), make([]byte, 40)...)
	pic, err := blobs.Put(png)
	if err != nil {
		t.Fatal(err)
	}
	when := time.Now().Add(-time.Hour)
	var b strings.Builder
	for i, e := range []map[string]any{
		{"type": "session.start", "data": map[string]any{"model": "m-1", "cwd": rg.project, "root": rg.project}},
		{"type": "user.input", "agent": "main", "data": map[string]any{"text": "look at it"}},
		{"type": "tool.call", "agent": "main", "data": map[string]any{"id": "c1", "name": "read", "input": map[string]any{"path": "shots/look.png"}}},
		{"type": "tool.result", "agent": "main", "data": map[string]any{"id": "c1", "name": "read", "error": false, "ms": 1, "images": []string{string(pic)}}},
		{"type": "turn.append", "agent": "main", "data": map[string]any{"role": "user", "blocks": []map[string]any{
			{"kind": "tool_result", "tool_id": "c1", "result": []map[string]any{{"kind": "text", "text": "Image shots/look.png"}}}}}},
		{"type": "session.end", "data": map[string]any{"reason": "exit"}},
	} {
		e["seq"], e["ts"] = i+1, when.Add(time.Duration(i)*time.Second)
		line, _ := json.Marshal(e)
		b.Write(line)
		b.WriteByte('\n')
	}
	if err := os.WriteFile(filepath.Join(dir, "events.jsonl"), []byte(b.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	return png, string(pic)
}

// toolImage is the single picture ref of a tool row among evs (UI events as JSON objects), or "".
func toolImage(evs []map[string]any) string {
	for _, e := range evs {
		if l, ok := e["images"].([]any); ok && e["k"] == "tool" && len(l) == 1 {
			s, _ := l[0].(string)
			return s
		}
	}
	return ""
}

// fetchPicture fetches ref through the recorded route and checks it is png.
func fetchPicture(t *testing.T, rg *rig, id, ref string, png []byte) {
	t.Helper()
	w := rg.do(req{method: "GET", path: "/api/recorded/" + id + "/images/" + ref})
	if w.Code != http.StatusOK || w.Header().Get("Content-Type") != "image/png" || !bytes.Equal(w.Body.Bytes(), png) {
		t.Fatalf("the picture through the recorded route: %d %q %d bytes", w.Code, w.Header().Get("Content-Type"), w.Body.Len())
	}
}

// The whole way of a picture a tool returned, in a replay: the session's log names its blob in tool.result, the replay of the log
// (the real translator) carries it on the tool row, and the recorded route serves that blob as the PNG it is.
func TestAToolsPictureIsServedThroughTheReplayOfItsLog(t *testing.T) {
	rg := newRig(t, func(o *Options) {
		o.Replay = func(ctx context.Context, dir string) ([]json.RawMessage, error) {
			return translate.Replay(ctx, dir, translate.Config{Tab: "recorded"})
		}
	})
	png, pic := imageSession(t, rg, sidOld)
	page := decode[struct {
		Events []map[string]any `json:"events"`
	}](t, rg.do(req{method: "GET", path: "/api/recorded/" + sidOld + "/events"}))
	if ref := toolImage(page.Events); ref != pic {
		t.Fatalf("the replayed tool row names %q, want %s: %v", ref, pic, page.Events)
	}
	fetchPicture(t, rg, sidOld, pic, png)
}

// The same in a followed session: watching the log (the real follower) publishes the tool row with the picture's ref, which the
// recorded route serves as the PNG it is.
func TestAToolsPictureIsServedThroughTheFollowOfItsLog(t *testing.T) {
	rg := newRig(t, func(o *Options) {
		o.Follow = func(ctx context.Context, tab, dir string, publish func(wire.Frame)) error {
			return translate.FollowDir(ctx, translate.Config{Tab: tab, Publish: publish}, dir)
		}
	})
	png, pic := imageSession(t, rg, sidOld)
	if w := rg.do(req{method: "POST", path: "/api/recorded/" + sidOld + "/watch"}); w.Code != http.StatusCreated {
		t.Fatalf("watch: %d %s", w.Code, w.Body.String())
	}
	var ref string
	for deadline := time.Now().Add(10 * time.Second); ref == "" && time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		var evs []map[string]any
		for _, f := range rg.host.framesOf("ev") {
			if d, ok := f.Data.(wire.EvFrame); ok {
				var e map[string]any
				if json.Unmarshal(d.Ev, &e) == nil {
					evs = append(evs, e)
				}
			}
		}
		ref = toolImage(evs)
	}
	if ref != pic {
		t.Fatalf("the followed tool row names %q, want %s", ref, pic)
	}
	fetchPicture(t, rg, sidOld, ref, png)
	_ = rg.do(req{method: "DELETE", path: "/api/recorded/" + sidOld + "/watch"})
}
