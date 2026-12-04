package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/anemos-labs/sleipnir/internal/web/wire"
)

// A default mode kept in the configuration (Settings › Defaults, permissions.mode) is what New session starts from, and a session
// started in it asks no second confirmation: the default was confirmed when it was kept. Another mode that asks nothing still does.
func TestTheSavedDefaultModeStartsWithoutAskingAgain(t *testing.T) {
	project := webWorld(t)
	dir := filepath.Join(os.Getenv("HOME"), ".sleipnir")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "config.json"), []byte(`{"permissions":{"mode":"bypass"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	_, base := newWebModel(t, sayScript("ok"))
	d := soloDefaults(project)
	d.Mode = ""
	r := newWebRig(t, d, base)
	r.ready("")
	var hello helloBody
	r.json("GET", "/api/hello", nil, 200, &hello)
	if hello.Defaults == nil || hello.Defaults.Mode != "bypass" {
		t.Fatalf("New session does not start from the saved mode: %+v", hello.Defaults)
	}
	var created struct{ Tab wire.TabSummary }
	r.json("POST", "/api/sessions", wire.NewSessionRequest{Cwd: project, Mode: "bypass"}, 201, &created)
	r.ready(created.Tab.ID)
	if got := r.mode(created.Tab.ID); got != "bypass" {
		t.Errorf("the session runs in %s", got)
	}
	if code, _ := r.do("POST", "/api/sessions", wire.NewSessionRequest{Cwd: project, Mode: "yolo"}); code != 428 {
		t.Errorf("yolo, which was not kept, = %d", code)
	}
}
