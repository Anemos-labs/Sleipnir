package session_test

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/anemos-labs/sleipnir/internal/perm"
)

// webPartsHost is a host with a page (session.WebParts) that records what the tool asks of it.
type webPartsHost struct {
	fakeHost
	loaded, unloaded []string
}

func (h *webPartsHost) WebPartLoad(_ context.Context, dir string) (string, error) {
	h.loaded = append(h.loaded, dir)
	return "loaded from " + dir, nil
}

func (h *webPartsHost) WebPartInspect(_ context.Context, id string) (string, error) {
	return "web part " + id + "\nframe: mounted", nil
}

func (h *webPartsHost) WebPartUnload(id string) (string, error) {
	h.unloaded = append(h.unloaded, id)
	return "took " + id + " off", nil
}

func (h *webPartsHost) WebPartList() string { return "face: in the avatar slot" }

// The ui action shows a plugin's web part on the page from a directory of the project, looks at it and takes it back; it checks its
// input, and showing or taking back a part is a change the permission mode judges. A host without a page says where web parts run.
func TestHarnessToolShowsWebParts(t *testing.T) {
	s, call := harnessSession(t)
	s.SetHost(&fakeHost{})
	if res := call(map[string]any{"action": "ui", "op": "list"}); !res.IsError || !strings.Contains(res.Text, "sleipnir web") {
		t.Errorf("a host without a page: %+v", res)
	}
	h := &webPartsHost{}
	s.SetHost(h)
	if res := call(map[string]any{"action": "help"}); !strings.Contains(res.Text, "Web parts: a plugin of plugin API 2") {
		t.Errorf("help does not name web parts:\n%s", res.Text)
	}
	if res := call(map[string]any{"action": "ui"}); res.Text != "face: in the avatar slot" {
		t.Errorf("list: %+v", res)
	}
	if res := call(map[string]any{"action": "ui", "op": "load", "source": "plugins/face"}); res.IsError || len(h.loaded) != 1 || h.loaded[0] != filepath.Join(s.Cwd(), "plugins/face") {
		t.Errorf("load: %+v %v", res, h.loaded)
	}
	if res := call(map[string]any{"action": "ui", "op": "inspect", "id": "face"}); res.Text != "web part face\nframe: mounted" {
		t.Errorf("inspect: %+v", res)
	}
	for _, bad := range []map[string]any{
		{"action": "ui", "op": "load"},
		{"action": "ui", "op": "inspect"},
		{"action": "ui", "op": "unload"},
		{"action": "ui", "op": "paint"},
	} {
		if res := call(bad); !res.IsError {
			t.Errorf("%v is accepted: %+v", bad, res)
		}
	}
	s.Perm.SetMode(perm.ModePlan)
	if res := call(map[string]any{"action": "ui", "op": "load", "source": "/abs/face"}); !strings.Contains(res.Text, "permission denied") {
		t.Errorf("plan mode: %+v", res)
	}
	if res := call(map[string]any{"action": "ui", "op": "inspect", "id": "face"}); res.IsError {
		t.Errorf("inspect only looks: %+v", res)
	}
	if len(h.loaded) != 1 {
		t.Errorf("loaded %v", h.loaded)
	}
}
