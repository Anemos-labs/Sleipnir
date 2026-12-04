package privtext

import (
	"strings"
	"testing"
)

func TestFind(t *testing.T) {
	s := New(Config{
		Messages: []string{
			"Please make the login page remember the chosen language between visits.\n" +
				"Here is the error:\n```\npanic: runtime error: index out of range [3] with length 3 in parser\n```\n" +
				"and `go test ./internal/parser/... -run TestLongInputHandling` fails too. Short note here.",
			"rename widgets internationalization configuration subsystem now",
		},
		Home: "/home/alice", User: "alice", PrivateEmails: []string{"Bob@Mail.example.org", "1+x@users.noreply.github.com"},
		SessionIDs: []string{"20261202-101112-a1b2c3"}, AgentIDs: []string{"frontend-1", "language-memory-1"},
	})
	cases := []struct {
		text, kind string
		trailers   bool
	}{
		{"feat: make the LOGIN page   remember the\nchosen language between", KindWords, false}, // 8 words, case and spacing differ
		{"make the login page remember", "", false},                                             // 5 short words: under 40 characters
		{"rename widgets internationalization configuration subsystem", KindWords, false},       // 5 words, over 40 characters
		{"panic: runtime error: index out of range [3] with length 3 in parser", "", false},     // pasted output in a fence
		{"go test ./internal/parser/... -run TestLongInputHandling", "", false},                 // inline code
		{"see /home/alice/proj/notes.md", KindHome, false},
		{"see /home/alicewonder/x", "", false},
		{"thanks Alice for the review", KindUser, false},
		{"malice and alice2 are not the name", "", false},
		{"mail bob@mail.example.org", KindEmail, false},
		{"mail dev@corp.example.com or 1+x@users.noreply.github.com", "", false},
		{"logo@2x.png, getty@tty1.service, pkg@1.0.0-alpha.beta, Jane <jane@acme.example>", "", false},
		{"remote git@github.com:o/r.git", "", false},
		{"branch sleipnir/20261202-101112-a1b2c3/x", KindSession, false},
		{"from 20250101-000000-ffffff", KindSession, false},
		{"merged language-memory-1 work", KindAgent, false},
		{"frontend-1 is short enough to be ordinary", "", false},
		{"fix: x\n\nSleipnir-Agent: w-1", KindTrailer, true},
		{"fix: x\n\nSleipnir-Agent: w-1", "", false},
	}
	for _, c := range cases {
		h, ok := s.Find(c.text, c.trailers)
		if c.kind == "" && ok {
			t.Errorf("%q: found %s, want nothing", c.text, h.Describe())
		}
		if c.kind != "" && (!ok || h.Kind != c.kind) {
			t.Errorf("%q: found %v %q, want %s", c.text, ok, h.Kind, c.kind)
		}
	}
}

// A hit quotes only a few words of a span, masks an address and never repeats the home path or the user name.
func TestHitQuotesBriefly(t *testing.T) {
	s := New(Config{Messages: []string{"one two three four five six seven eight nine ten"}, Home: "/Users/bob", User: "bob", PrivateEmails: []string{"carol.smith@mail.example.org"}})
	h, _ := s.Find("x one two three four five six seven eight nine", false)
	if h.Quote != "\"one two three four …\"" {
		t.Errorf("quote = %q", h.Quote)
	}
	if h, _ := s.Find("at /Users/bob/x", false); strings.Contains(h.Describe(), "/Users/bob") {
		t.Errorf("describe = %q", h.Describe())
	}
	if h, _ := s.Find("write to carol.smith@mail.example.org", false); h.Quote != "c…@mail.example.org" {
		t.Errorf("quote = %q", h.Quote)
	}
}

// Ordinary homes and logins are not matched: they occur in plain text.
func TestCommonHomesAndUsersAreNotPrivate(t *testing.T) {
	s := New(Config{Home: "/root", User: "root"})
	if h, ok := s.Find("COPY . /root/app\nthe project root", false); ok {
		t.Errorf("found %s", h.Describe())
	}
	s = New(Config{Home: "/home/casey", User: "casey", PublicNames: []string{"Casey Example"}})
	if _, ok := s.Find("Copyright 2026 Casey Example", false); ok {
		t.Error("the published author name was refused")
	}
}
