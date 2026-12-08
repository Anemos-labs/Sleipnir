package main

import (
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/anemos-labs/sleipnir/internal/session"
)

// writeUserConfig is a user configuration file with the given JSON at home.
func writeUserConfig(t *testing.T, home, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(home, ".sleipnir"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".sleipnir", "config.json"), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

// A resume judges the recorded model against the configuration loaded for the folder the session resumes in, not against the
// built-in providers alone: a session that names its provider's key variable under a name of its own (providers.openai.
// api_key_env) keeps that reference when the variable is populated and the built-in one is not, exactly as the session's own
// CheckModel keeps it.
func TestResumeModelUsableChecksTheFoldersOwnConfiguration(t *testing.T) {
	home := t.TempDir()
	writeUserConfig(t, home, `{"providers":{"openai":{"api_key_env":"RESUME_TEST_KEY"}}}`)
	t.Setenv("OPENAI_API_KEY", "") // the built-in variable stays unset
	t.Setenv("RESUME_TEST_KEY", "sk-resume-test")
	dir := t.TempDir()
	h := &webHostImpl{base: session.Options{Home: home}} // a production host: base.Config is nil
	if !h.resumeModelUsable("openai/gpt-4o", dir) {
		t.Error("the recorded model was dropped: the folder's configuration names a populated api_key_env")
	}
	// The same reference with the named variable unset is not usable: the start would fail on a missing key.
	t.Setenv("RESUME_TEST_KEY", "")
	if h.resumeModelUsable("openai/gpt-4o", dir) {
		t.Error("the recorded model was kept although the folder's api_key_env names an unset variable")
	}
}

// A provider that needs no key (a local server such as ollama) serves whatever model it is named: the resume keeps a recorded
// ollama reference that differs from the server default, instead of silently falling back to the default.
func TestResumeModelUsableKeepsAKeylessProvider(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "") // the built-in variable stays unset, whatever the machine carries
	dir := t.TempDir()
	// No configuration at all: the built-ins, ollama included. The temporary home keeps the developer's own configuration
	// (and any key it names) out of the decision.
	h := &webHostImpl{base: session.Options{Home: t.TempDir()}}
	if !h.resumeModelUsable("ollama/qwen3:8b", dir) {
		t.Error("the recorded ollama model was dropped: the provider needs no key")
	}
	// A hosted provider with no key set is still refused: its start would fail.
	if h.resumeModelUsable("openai/gpt-4o", dir) {
		t.Error("the recorded openai model was kept although OPENAI_API_KEY is unset")
	}
}

// A recorded ChatGPT-plan model is usable only when there is a sign-in on the machine: a start on a plan provider without one
// fails (ErrNotConnected), so the resume falls to the server default instead of handing the start a model it cannot build.
func TestResumeModelUsableChecksThePlanSignin(t *testing.T) {
	dir := t.TempDir()
	home := t.TempDir()
	t.Setenv("HOME", home) // chatgptPath reads os.UserHomeDir, so the machine's own sign-in stays out of it
	h := &webHostImpl{base: session.Options{Home: home}}
	if h.resumeModelUsable("chatgpt/gpt-5", dir) {
		t.Error("the recorded chatgpt model was kept although no sign-in is on the machine")
	}
	if err := os.MkdirAll(filepath.Join(home, ".sleipnir"), 0o700); err != nil {
		t.Fatal(err)
	}
	conn := `{"version":1,"host_id":"urn:uuid:x","client_id":"c","access_token":"at","expires_at_ms":` + strconv.FormatInt(time.Now().Add(time.Hour).UnixMilli(), 10) + `,"refresh_token":"rt"}`
	if err := os.WriteFile(filepath.Join(home, ".sleipnir", "chatgpt.json"), []byte(conn), 0o600); err != nil {
		t.Fatal(err)
	}
	if !h.resumeModelUsable("chatgpt/gpt-5", dir) {
		t.Error("the recorded chatgpt model was dropped although a sign-in is on the machine")
	}
}
