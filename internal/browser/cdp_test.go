package browser

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/png"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"golang.org/x/net/websocket"
)

// An endpoint that answers Echo with its params, Fail with a protocol error, sends an event before each answer, and never
// answers Hang.
func fakeEndpoint(t *testing.T) string {
	t.Helper()
	srv := httptest.NewServer(websocket.Handler(func(ws *websocket.Conn) {
		for {
			var m struct {
				ID     int64           `json:"id"`
				Method string          `json:"method"`
				Params json.RawMessage `json:"params"`
			}
			if websocket.JSON.Receive(ws, &m) != nil {
				return
			}
			_ = websocket.JSON.Send(ws, map[string]any{"method": "Some.event", "params": map[string]any{"n": m.ID}, "sessionId": "S"})
			switch m.Method {
			case "Echo":
				_ = websocket.JSON.Send(ws, map[string]any{"id": m.ID, "result": m.Params})
			case "Fail":
				_ = websocket.JSON.Send(ws, map[string]any{"id": m.ID, "error": map[string]any{"code": -32000, "message": "No node", "data": "e9"}})
			}
		}
	}))
	t.Cleanup(srv.Close)
	return "ws" + strings.TrimPrefix(srv.URL, "http")
}

// Calls are matched to their answers, a protocol error is an error with the browser's words, events arrive in order, and a
// call that is never answered returns when its deadline passes.
func TestConnCalls(t *testing.T) {
	events := make(chan Event, 8)
	c, err := Dial(context.Background(), fakeEndpoint(t), "http://test.invalid", func(e Event) { events <- e })
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	var out struct{ A int }
	if err := c.Call(context.Background(), "", "Echo", map[string]int{"A": 7}, &out); err != nil || out.A != 7 {
		t.Fatalf("Echo = %+v, %v", out, err)
	}
	err = c.Call(context.Background(), "", "Fail", nil, nil)
	var pe *ProtocolError
	if err == nil || !strings.Contains(err.Error(), "Fail: No node: e9") || !errors.As(err, &pe) {
		t.Fatalf("Fail = %v", err)
	}
	if e := <-events; e.Method != "Some.event" || e.Session != "S" {
		t.Fatalf("event = %+v", e)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	start := time.Now()
	if err := c.Call(ctx, "", "Hang", nil, nil); err == nil || !strings.Contains(err.Error(), "did not answer in time") || time.Since(start) > 2*time.Second {
		t.Fatalf("Hang = %v after %s", err, time.Since(start))
	}
	c.Close()
	if err := c.Call(context.Background(), "", "Echo", nil, nil); err == nil {
		t.Fatal("a call on a closed connection succeeded")
	}
}

// Keys are read as the protocol sends them, and a word that is no key is refused with the list.
func TestParseKeys(t *testing.T) {
	k, mods, err := parseKeys("Control+Shift+k")
	if err != nil || k.key != "k" || k.code != "KeyK" || k.vk != 'K' || mods != 2|8 {
		t.Fatalf("Control+Shift+k = %+v %d %v", k, mods, err)
	}
	if k, _, _ := parseKeys("enter"); k.key != "Enter" || k.text != "\r" {
		t.Fatalf("enter = %+v", k)
	}
	if _, _, err := parseKeys("Hyper+x"); err == nil {
		t.Fatal("an unknown modifier was taken")
	}
	if _, _, err := parseKeys("Banana"); err == nil || !strings.Contains(err.Error(), "ArrowDown") {
		t.Fatalf("Banana: %v", err)
	}
}

// The crop of a pointing is cut around the box with a margin, kept inside the picture, and marked.
func TestCropMark(t *testing.T) {
	var b bytes.Buffer
	_ = png.Encode(&b, image.NewRGBA(image.Rect(0, 0, 400, 300)))
	out, err := cropMark(b.Bytes(), Area{X: 10, Y: 20, W: 100, H: 50})
	if err != nil {
		t.Fatal(err)
	}
	img, _ := png.Decode(bytes.NewReader(out))
	if got := img.Bounds(); got.Dx() != 142 || got.Dy() != 102 { // 10-32 is cut at 0: 0..142, 0..102
		t.Fatalf("crop is %v", got)
	}
	if r, _, _, _ := img.At(10, 20).RGBA(); r>>8 != 230 {
		t.Fatalf("the box's corner is not marked: %v", img.At(10, 20))
	}
	if out, err = cropMark(b.Bytes(), Area{X: 200, Y: 150}); err != nil {
		t.Fatal(err)
	}
	if img, _ = png.Decode(bytes.NewReader(out)); img.Bounds().Dx() != 400 || img.Bounds().Dy() != 300 {
		t.Fatalf("a point's crop is %v", img.Bounds())
	}
}

// A pointing is the person's message: a tab the person drove last is theirs ("me"), not the agent's ("you").
func TestPointingNamesWhoDroveTheTab(t *testing.T) {
	p := Pointing{Tab: "t1", Agent: Person, URL: "http://127.0.0.1:5173/", Viewport: Desktop}
	if msg := p.Message(""); !strings.Contains(msg, "last driven by me") {
		t.Fatalf("a tab the person drove: %q", msg)
	}
	p.Agent = "main"
	if msg := p.Message(""); !strings.Contains(msg, "last driven by main") {
		t.Fatalf("a tab the main agent drove: %q", msg)
	}
}

// A navigation reads its own document's commit number after the load it waits for, while more pages may commit meanwhile: however
// many commits the tab has seen, the latest commitsKept loader ids keep their numbers, and the record stays bounded.
func TestTheLatestCommitsKeepTheirNumbers(t *testing.T) {
	tab := &Tab{}
	for i := 1; i <= 1000; i++ {
		tab.noteCommitLocked(fmt.Sprintf("loader-%d", i))
		for j := max(1, i-commitsKept+1); j <= i; j++ {
			if got := tab.commitOf[fmt.Sprintf("loader-%d", j)]; got != uint64(j) {
				t.Fatalf("after %d commits, loader-%d has number %d", i, j, got)
			}
		}
		if len(tab.commitOf) > 2*commitsKept {
			t.Fatalf("after %d commits the record holds %d", i, len(tab.commitOf))
		}
	}
}

// No page of the browser reaches a cloud's metadata service, whichever cloud the machine runs in.
func TestTheBrowserKnowsEveryCloudsMetadataService(t *testing.T) {
	for _, h := range []string{"169.254.169.254", "metadata.google.internal", "fd00:ec2::254", "100.100.100.200", "168.63.129.16"} {
		if !metadataHosts[h] {
			t.Errorf("%s is not refused", h)
		}
	}
}
