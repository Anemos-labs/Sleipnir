package main

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/anemos-labs/sleipnir/internal/config"
	"github.com/anemos-labs/sleipnir/internal/session"
	"github.com/anemos-labs/sleipnir/internal/web/wire"
)

// A New session that names no model, where nothing configures one, is refused before a tab opens: the session could only fail.
func TestWebNewSessionWithoutAnyModelIsRefused(t *testing.T) {
	project := webWorld(t)
	t.Setenv("SLEIPNIR_MODEL", "")
	base := session.Options{Config: config.Defaults(), NoWeb: true, Offline: true, NoMCP: true, TrustProject: true}
	r := newWebRig(t, soloDefaults(project), base)
	deadline := time.Now().Add(webGuard)
	for len(r.h.Tabs()) > 0 && time.Now().Before(deadline) { // the server's own first tab fails the same way, and is removed
		time.Sleep(20 * time.Millisecond)
	}
	code, body := r.do("POST", "/api/sessions", map[string]any{"cwd": project})
	if code != 422 || !strings.Contains(string(body), `"code":"model"`) || !strings.Contains(string(body), "choose a model") {
		t.Fatalf("a session without a model = %d %s, want 422 model", code, body)
	}
	if n := len(r.h.Tabs()); n != 0 {
		t.Errorf("the refusal left %d tabs", n)
	}
	// the configuration the sessions are handed is the one that decides: a default there is a model
	r.h.base.Config = config.Defaults()
	r.h.base.Config.Models.Default = "mock/mock-1"
	if code, body := r.do("POST", "/api/sessions", map[string]any{"cwd": project}); code < 200 || code >= 300 {
		t.Errorf("a session whose configuration names a default model = %d %s", code, body)
	}
	if n := len(r.h.Tabs()); n != 1 {
		t.Errorf("a session whose configuration names a default model opened %d tabs, want 1", n)
	}
}

// A tab whose start failed (here: a provider with no key) refuses a message with the reason instead of queueing it for good, and a
// model chosen for it starts it again on that model instead of being refused as "starting".
func TestWebFailedStartTakesAModel(t *testing.T) {
	project := webWorld(t)
	t.Setenv("GROQ_API_KEY", "")
	_, base := newWebModel(t, sayScript("ok"))
	d := soloDefaults(project)
	d.Model = "groq/no-key" // the first tab fails as well, and is removed: no session runs to check the model of the next
	r := newWebRig(t, d, base)
	deadline := time.Now().Add(webGuard)
	for len(r.h.Tabs()) > 0 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	r.json("POST", "/api/sessions", map[string]any{"cwd": project, "name": "dead", "model": "groq/no-key"}, 201, nil)
	tab := r.h.tab("dead")
	if tab == nil {
		t.Fatal("no tab dead")
	}
	for !tab.startFailed() && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if !tab.startFailed() {
		t.Fatal("the start of a provider with no key did not fail")
	}
	code, body := r.do("POST", "/api/sessions/dead/messages", wire.MessageRequest{Text: "hello"})
	if code != 409 || !strings.Contains(string(body), `"code":"no_session"`) || !strings.Contains(string(body), "GROQ_API_KEY") {
		t.Errorf("a message to a tab that did not start = %d %s, want 409 no_session with the reason", code, body)
	}
	var model struct{ Restarted bool }
	r.json("POST", "/api/sessions/dead/model", wire.ModelRequest{Ref: "mock/mock-1"}, 200, &model)
	if !model.Restarted {
		t.Error("a model for a tab that did not start did not start it again")
	}
	r.waitForSID("dead", 2)
	tab.mu.Lock()
	args := strings.Join(tab.args, " ")
	tab.mu.Unlock()
	if strings.Count(args, "--model") != 1 || !strings.Contains(args, "--model mock/mock-1") {
		t.Errorf("the start again has the arguments %q, want the new model alone", args)
	}
	r.json("POST", "/api/sessions/dead/messages", wire.MessageRequest{Text: "hello"}, 200, nil)
	r.waitEv("dead", "final", nil)
}

// A model the catalogue stages under the role "default" starts a tab whose start failed again on that model, whether it arrives in
// the Roles map (the page's Apply) or as a single change naming the role; it is the main agent's model (--model), not a role's.
func TestWebFailedStartTakesTheSessionsModel(t *testing.T) {
	project := webWorld(t)
	t.Setenv("GROQ_API_KEY", "")
	_, base := newWebModel(t, sayScript("ok"))
	d := soloDefaults(project)
	d.Model = "groq/no-key" // the first tab fails as well, and is removed
	r := newWebRig(t, d, base)
	deadline := time.Now().Add(webGuard)
	for len(r.h.Tabs()) > 0 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	r.json("POST", "/api/sessions", map[string]any{"cwd": project, "name": "dead", "model": "groq/no-key"}, 201, nil)
	tab := r.h.tab("dead")
	for !tab.startFailed() && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if !tab.startFailed() {
		t.Fatal("the start of a provider with no key did not fail")
	}
	var res struct{ Restarted bool }
	r.json("POST", "/api/sessions/dead/model", wire.ModelRequest{Roles: map[string]string{"default": "mock/mock-1"}}, 200, &res)
	if !res.Restarted {
		t.Error("a session model in the Roles map did not start the tab again")
	}
	r.waitForSID("dead", 2)
	tab.mu.Lock()
	args := strings.Join(tab.args, " ")
	tab.mu.Unlock()
	if strings.Count(args, "--model") != 1 || !strings.Contains(args, "--model mock/mock-1") || strings.Contains(args, "--role-model") {
		t.Errorf("the start again has the arguments %q, want the session's model as --model and no role", args)
	}
	r.json("POST", "/api/sessions/dead/messages", wire.MessageRequest{Text: "hello"}, 200, nil)
	r.waitEv("dead", "final", nil)
}

// An error that a key would fix links to the providers' settings, whichever way the session words the missing key.
func TestSettingsForAMissingKey(t *testing.T) {
	for _, msg := range []string{
		"provider \"heimdallm\" needs HEIMDALLM_API_KEY to be set (`sleipnir login heimdallm` keeps a key; in the chat, /login heimdallm)",
		"provider \"groq\" has no key: /login groq, or set GROQ_API_KEY",
	} {
		if got := settingsFor(errors.New(msg)); got != "providers" {
			t.Errorf("settingsFor(%q) = %q, want providers", msg, got)
		}
	}
}
