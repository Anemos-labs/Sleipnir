// Package privtext finds private text in what is about to be published: verbatim spans of the person's own messages, their home
// path and user name, the person's other email addresses, session ids and the harness's commit trailers.
//
// A Set is built from what the session knows is private, then asked about each piece of outgoing text (a commit message, the
// added lines of a file, a pull request body). A Hit says what kind of private text it found and quotes it briefly: enough for
// the author to find it, never more of the private text than the few words that identify it.
package privtext

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Matching thresholds. A span of the person's words is private when it is SpanWords consecutive words long, or ShortWords or
// more words with at least SpanChars characters (words joined by single spaces). Words are runs of letters and digits, compared
// case-insensitively, so whitespace, punctuation and case do not hide a copy.
const (
	SpanWords  = 8
	ShortWords = 5
	SpanChars  = 40
	// quoteWords is how many words of a matched span a Hit quotes.
	quoteWords = 4
)

// Kinds of private text a Hit reports.
const (
	KindWords   = "the person's words"
	KindHome    = "the home directory path"
	KindUser    = "the person's user name"
	KindEmail   = "an email address"
	KindSession = "a session id"
	KindAgent   = "an agent id"
	KindTrailer = "a Sleipnir trailer"
)

// Hit is one piece of private text found.
type Hit struct {
	// Kind is one of the Kind constants.
	Kind string
	// Quote identifies the match briefly: the first words of a span, a masked address, or nothing where naming it would repeat
	// the private text (the home path, the user name).
	Quote string
	// At and End are the byte offsets of the match in the text.
	At, End int
}

// Describe is the hit in words, for a refusal: its kind, and the quote when there is one.
func (h Hit) Describe() string {
	if h.Quote == "" {
		return h.Kind
	}
	return h.Kind + " (" + h.Quote + ")"
}

// Config is what a Set treats as private.
type Config struct {
	// Messages are the person's own messages of the session (their prompts, steering and goals). Fenced and inline code in them
	// is left out: it is usually text the person copied from the project (an error, a line of code), which may rightly appear.
	Messages []string
	// Home is the person's home directory; User their login name. A home of fewer than two path elements (/, /root) and a user
	// name on CommonUsers or shorter than three characters are not matched: they occur in ordinary text.
	Home, User string
	// PublicNames are names the person publishes deliberately (the configured git author name): the user name is not private
	// when it is one of their words.
	PublicNames []string
	// PrivateEmails are the person's own addresses other than the one they publish as git author. Any other address may appear.
	PrivateEmails []string
	// SessionIDs and AgentIDs are ids of the session and its agents. Agent ids shorter than 12 characters are not matched.
	SessionIDs, AgentIDs []string
}

// CommonUsers are login names too common in ordinary text to treat as private.
var CommonUsers = map[string]bool{"root": true, "user": true, "admin": true, "ubuntu": true, "runner": true, "debian": true,
	"vagrant": true, "node": true, "app": true, "dev": true, "test": true, "build": true, "guest": true, "docker": true, "git": true,
	"ec2-user": true, "max": true, "min": true, "mark": true, "will": true, "grant": true, "chase": true, "bill": true, "main": true, "centos": true, "fedora": true, "pi": true, "ci": true, "jenkins": true, "nobody": true, "www-data": true}

// Set finds private text. It is safe for concurrent use once built.
type Set struct {
	grams [SpanWords + 1]map[string]bool // grams[n]: every n consecutive words of the person's messages, joined by spaces
	home  string
	user  *regexp.Regexp
	login string
	mails map[string]bool
	ids   []idMatch
}

type idMatch struct {
	kind string
	re   *regexp.Regexp
}

var (
	fenceRE   = regexp.MustCompile("(?s)```.*?(```|$)")
	inlineRE  = regexp.MustCompile("`[^`\n]*`")
	emailRE   = regexp.MustCompile(`[A-Za-z0-9][A-Za-z0-9._%+-]*@[A-Za-z0-9-]+(\.[A-Za-z0-9-]+)*\.[A-Za-z]{2,}`)
	sessionRE = regexp.MustCompile(`\b\d{8}-\d{6}-[0-9a-f]{6}\b`)
	trailerRE = regexp.MustCompile(`(?mi)^[ \t]*Sleipnir-[A-Za-z-]+:`)
)

// New builds a Set from c.
func New(c Config) *Set {
	s := &Set{mails: map[string]bool{}}
	for n := ShortWords; n <= SpanWords; n++ {
		s.grams[n] = map[string]bool{}
	}
	for _, m := range c.Messages {
		m = inlineRE.ReplaceAllString(fenceRE.ReplaceAllString(m, " "), " ")
		w := Words(m)
		for n := ShortWords; n <= SpanWords; n++ {
			for i := 0; i+n <= len(w); i++ {
				s.grams[n][strings.Join(w[i:i+n], " ")] = true
			}
		}
	}
	if h := strings.TrimRight(c.Home, `/\`); strings.Count(strings.ReplaceAll(h, `\`, "/"), "/") >= 2 {
		s.home = h
	}
	if u := strings.ToLower(strings.TrimSpace(c.User)); utf8.RuneCountInString(u) >= 3 && !CommonUsers[u] && !public(u, c.PublicNames) {
		s.login = u
		s.user = regexp.MustCompile(`(?i)(^|[^\pL\pN_])` + regexp.QuoteMeta(u) + `($|[^\pL\pN_])`)
	}
	for _, e := range c.PrivateEmails {
		if e = strings.ToLower(strings.TrimSpace(e)); e != "" && !strings.Contains(e, "noreply") {
			s.mails[e] = true
		}
	}
	for _, id := range c.SessionIDs {
		if id != "" {
			s.ids = append(s.ids, idMatch{KindSession, regexp.MustCompile(`(^|[^A-Za-z0-9_-])` + regexp.QuoteMeta(id) + `($|[^A-Za-z0-9_-])`)})
		}
	}
	for _, id := range c.AgentIDs {
		if len(id) >= 12 {
			s.ids = append(s.ids, idMatch{KindAgent, regexp.MustCompile(`(^|[^A-Za-z0-9_-])` + regexp.QuoteMeta(id) + `($|[^A-Za-z0-9_-])`)})
		}
	}
	return s
}

// Login is the user name the set finds, "" when it finds none.
func (s *Set) Login() string { return s.login }

// AllowLogin stops the set from finding the user name: it turned out to be public.
func (s *Set) AllowLogin() { s.user, s.login = nil, "" }

// public reports whether user is one of the words of a name the person publishes.
func public(user string, names []string) bool {
	for _, n := range names {
		if strings.EqualFold(n, user) {
			return true
		}
		for _, w := range Words(n) {
			if w == user {
				return true
			}
		}
	}
	return false
}

// Words splits text into lower-case words: runs of letters and digits.
func Words(text string) []string {
	w, _ := wordsAt(text)
	return w
}

// wordsAt is Words with the byte offset where each word ends.
func wordsAt(text string) (words []string, ends []int) {
	start := -1
	for i, r := range text {
		in := unicode.IsLetter(r) || unicode.IsDigit(r)
		if in && start < 0 {
			start = i
		}
		if !in && start >= 0 {
			words, ends, start = append(words, strings.ToLower(text[start:i])), append(ends, i), -1
		}
	}
	if start >= 0 {
		words, ends = append(words, strings.ToLower(text[start:])), append(ends, len(text))
	}
	return words, ends
}

// Find returns the first private text in text, if any. trailers says whether a Sleipnir trailer line counts (commit messages
// and the bodies of pull requests and issues; a file may document the trailer).
func (s *Set) Find(text string, trailers bool) (Hit, bool) {
	if text == "" {
		return Hit{}, false
	}
	if h, ok := s.findWords(text); ok {
		return h, true
	}
	if s.home != "" {
		for i := 0; ; {
			j := strings.Index(text[i:], s.home)
			if j < 0 {
				break
			}
			end := i + j + len(s.home)
			if end == len(text) || !isNameByte(text[end]) {
				return Hit{Kind: KindHome, At: i + j, End: end}, true
			}
			i = end
		}
	}
	if s.user != nil {
		if at := s.user.FindStringIndex(text); at != nil {
			return Hit{Kind: KindUser, At: at[0], End: at[1]}, true
		}
	}
	if len(s.mails) > 0 {
		for _, at := range emailRE.FindAllStringIndex(text, -1) {
			if e := text[at[0]:at[1]]; s.mails[strings.ToLower(e)] {
				return Hit{Kind: KindEmail, Quote: maskEmail(e), At: at[0], End: at[1]}, true
			}
		}
	}
	for _, m := range s.ids {
		if at := m.re.FindStringIndex(text); at != nil {
			return Hit{Kind: m.kind, At: at[0], End: at[1]}, true
		}
	}
	if at := sessionRE.FindStringIndex(text); at != nil {
		return Hit{Kind: KindSession, Quote: text[at[0]:at[0]+8] + "-…", At: at[0], End: at[1]}, true
	}
	if trailers {
		if at := trailerRE.FindStringIndex(text); at != nil {
			return Hit{Kind: KindTrailer, Quote: strings.TrimSpace(text[at[0]:at[1]]), At: at[0], End: at[1]}, true
		}
	}
	return Hit{}, false
}

// isNameByte reports whether b continues a path element (so /home/al is not a prefix match of /home/alice).
func isNameByte(b byte) bool {
	return b == '_' || b == '-' || b == '.' || b >= '0' && b <= '9' || b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= 0x80
}

// findWords looks for a span of the person's words in text.
func (s *Set) findWords(text string) (Hit, bool) {
	if len(s.grams[ShortWords]) == 0 {
		return Hit{}, false
	}
	w, ends := wordsAt(text)
	for i := 0; i+ShortWords <= len(w); i++ {
		if !s.grams[ShortWords][strings.Join(w[i:i+ShortWords], " ")] {
			continue
		}
		for n := min(SpanWords, len(w)-i); n >= ShortWords; n-- {
			span := strings.Join(w[i:i+n], " ")
			if s.grams[n][span] && (n == SpanWords || len(span) >= SpanChars) {
				q := strings.Join(w[i:i+quoteWords], " ")
				return Hit{Kind: KindWords, Quote: "\"" + q + " …\"", At: max(ends[i]-len(w[i]), 0), End: ends[i+n-1]}, true
			}
		}
	}
	return Hit{}, false
}

// maskEmail shows an address with its local part reduced to its first character.
func maskEmail(e string) string {
	local, domain, _ := strings.Cut(e, "@")
	r, _ := utf8.DecodeRuneInString(local)
	return string(r) + "…@" + domain
}
