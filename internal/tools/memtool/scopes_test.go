package memtool

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/anemos-labs/sleipnir/internal/core"
	"github.com/anemos-labs/sleipnir/internal/kv"
	"github.com/anemos-labs/sleipnir/internal/lessons"
	"github.com/anemos-labs/sleipnir/internal/perm"
	"github.com/anemos-labs/sleipnir/internal/tools"
)

// scopedFiles are the notes files of a session in dir: the user's, the project's under the state directory, and the session's.
func scopedFiles(dir string) Files {
	return Files{
		User:    filepath.Join(dir, "home", ".sleipnir", "MEMORY.md"),
		Project: filepath.Join(dir, "state", "projects", "repo-0123456789ab", "MEMORY.md"),
		Session: filepath.Join(dir, "state", "sessions", "s1", "MEMORY.md"),
	}
}

// runAs is run with an agent id in the call's environment, which search needs for the archive.
func runAs(t *testing.T, tool *Tool, agent string, in map[string]any) *tools.Result {
	t.Helper()
	b, _ := json.Marshal(in)
	res, err := tool.Run(context.Background(), &tools.Call{Name: "memory", Input: b, Env: &tools.Env{Perm: &recording{allow: true}, Agent: agent}})
	if err != nil {
		t.Fatal(err)
	}
	return res
}

// Each scope writes its own file: a project note lands under the state directory, with no .gitignore and nothing in a repository,
// a session note in the session's directory; list labels every scope.
func TestScopesWriteTheirOwnFiles(t *testing.T) {
	dir := t.TempDir()
	f := scopedFiles(dir)
	tool := NewFiles(f)
	allow := &recording{allow: true}
	for scope, note := range map[string]string{"user": "Prefers short answers.", "project": "make gen regenerates the client.", "session": "The race is in the token cache."} {
		r := run(t, tool, allow, map[string]any{"action": "add", "scope": scope, "text": note})
		if r.IsError || r.Meta[MetaChange] != "added" {
			t.Fatalf("add %s: %+v", scope, r)
		}
		if scope == "session" && !strings.Contains(r.Text, "resumed") {
			t.Errorf("a session note does not say when it is shown again: %s", r.Text)
		}
	}
	for path, want := range map[string]string{f.User: "Prefers short answers.", f.Project: "make gen regenerates the client.", f.Session: "The race is in the token cache."} {
		notes, err := ReadNotes(path)
		if err != nil || len(notes) != 1 || notes[0] != want {
			t.Errorf("%s: %v %v", path, notes, err)
		}
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(f.Project), ".gitignore")); err == nil {
		t.Error("a project note kept by the harness wrote a .gitignore")
	}
	all := run(t, tool, allow, map[string]any{"action": "list"}).Text
	for _, want := range []string{"user notes (every project):\n1. Prefers short answers.", "project notes (this project):\n1. make gen", "session notes (this session):\n1. The race"} {
		if !strings.Contains(all, want) {
			t.Errorf("list lacks %q:\n%s", want, all)
		}
	}
	if r := run(t, tool, allow, map[string]any{"action": "list", "scope": "session"}); r.Text != "1. The race is in the token cache." {
		t.Errorf("list of one scope: %+v", r)
	}
	if r := run(t, tool, allow, map[string]any{"action": "remove", "scope": "session", "text": "token cache"}); r.IsError || r.Meta[MetaChange] != "removed" {
		t.Errorf("remove: %+v", r)
	}
	if r := run(t, tool, allow, map[string]any{"action": "add", "scope": "team", "text": "x"}); !r.IsError {
		t.Errorf("an unknown scope: %+v", r)
	}
	if r := run(t, NewFiles(Files{User: f.User}), allow, map[string]any{"action": "add", "scope": "session", "text": "x"}); !r.IsError || !strings.Contains(r.Text, "no session notes") {
		t.Errorf("a session without its directory: %+v", r)
	}
}

// A session resumed with the same session directory finds its session notes again; another session does not.
func TestSessionNotesComeBackOnResume(t *testing.T) {
	dir := t.TempDir()
	f := scopedFiles(dir)
	run(t, NewFiles(f), &recording{allow: true}, map[string]any{"action": "add", "scope": "session", "text": "Decided: keep the v1 API."})
	resumed := NewFiles(f)
	if r := run(t, resumed, &recording{allow: true}, map[string]any{"action": "list", "scope": "session"}); !strings.Contains(r.Text, "keep the v1 API") {
		t.Errorf("the resumed session lost its note: %+v", r)
	}
	other := f
	other.Session = filepath.Join(dir, "state", "sessions", "s2", "MEMORY.md")
	if r := run(t, NewFiles(other), &recording{allow: true}, map[string]any{"action": "list", "scope": "session"}); strings.Contains(r.Text, "v1 API") {
		t.Errorf("another session sees the note: %+v", r)
	}
}

// The project's notes file of an earlier version is listed and searched, labelled, and not written: a remove that only it matches
// says where the note is.
func TestLegacyProjectNotesAreReadOnly(t *testing.T) {
	dir := t.TempDir()
	f := scopedFiles(dir)
	f.Legacy = filepath.Join(dir, "repo", ".sleipnir", "MEMORY.local.md")
	if err := WriteProjectNotes(f.Legacy, []string{"the old note about migrations"}); err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(f.Legacy)
	tool := NewFiles(f)
	allow := &recording{allow: true}
	if all := run(t, tool, allow, map[string]any{"action": "list"}).Text; !strings.Contains(all, legacyName) || !strings.Contains(all, "the old note") {
		t.Errorf("list: %s", all)
	}
	if r := run(t, tool, allow, map[string]any{"action": "list", "scope": "project"}); !strings.Contains(r.Text, "the old note") {
		t.Errorf("list of the project scope: %+v", r)
	}
	if r := run(t, tool, allow, map[string]any{"action": "remove", "scope": "project", "text": "old note"}); !r.IsError || !strings.Contains(r.Text, legacyName) {
		t.Errorf("remove of an earlier note: %+v", r)
	}
	if r := run(t, tool, allow, map[string]any{"action": "search", "query": "migrations"}); !strings.Contains(r.Text, "[note, project] the old note") {
		t.Errorf("search: %+v", r)
	}
	if after, _ := os.ReadFile(f.Legacy); string(after) != string(before) {
		t.Error("the earlier file was written")
	}
}

// meaningEmbedder puts "ship" and "release" on one axis and every other word on its first letter's.
type meaningEmbedder struct{ fail error }

func (m meaningEmbedder) Embed(_ context.Context, texts []string) ([][]float32, error) {
	if m.fail != nil {
		return nil, m.fail
	}
	out := make([][]float32, len(texts))
	for i, t := range texts {
		v := make([]float32, 32)
		v[31] = 0.05
		for _, w := range strings.FieldsFunc(strings.ToLower(t), func(r rune) bool { return r < 'a' || r > 'z' }) {
			if w == "ship" || w == "release" || w == "releases" {
				v[0] += 2
			} else {
				v[1+int(w[0]-'a')]++
			}
		}
		out[i] = v
	}
	return out, nil
}

// pickReranker scores a document 1 when it holds want, else 0.
type pickReranker struct {
	want  string
	calls int
}

func (p *pickReranker) Rerank(_ context.Context, _ string, docs []string) ([]float64, error) {
	p.calls++
	out := make([]float64, len(docs))
	for i, d := range docs {
		if strings.Contains(d, p.want) {
			out[i] = 1
		}
	}
	return out, nil
}

// searchTool is a tool with notes in every scope, two lessons and an archive with one turn of agent main.
func searchTool(t *testing.T, s *Searcher) *Tool {
	t.Helper()
	f := scopedFiles(t.TempDir())
	for path, notes := range map[string][]string{
		f.User:    {"The person prefers tabs in Go files"},
		f.Project: {"Releases are cut with make dist and a signed tag", "The api package is generated: edit schema.yaml"},
		f.Session: {"Decided to keep the v1 endpoints"},
	} {
		if err := WriteNotes(path, notes); err != nil {
			t.Fatal(err)
		}
	}
	s.Archive = func(agent, query string, k int) []kv.Hit {
		if agent != "main" || !strings.Contains(query, "integration") {
			return nil
		}
		return []kv.Hit{{Turn: core.TurnID(12), Score: 1, Snippet: "ran the flaky integration suite three times; it fails on the token cache"}}
	}
	s.Lessons = func() ([]lessons.Lesson, error) {
		return []lessons.Lesson{{ID: "aaaaaaaaaaaa", Kind: lessons.Pitfall, Text: "Run the postgres migration before the integration tests"}}, nil
	}
	return NewFiles(f).WithSearch(s)
}

// Without an embedder, search ranks by keyword over the notes of every scope, the lessons and the agent's archived turns, and
// labels each hit with its kind and scope.
func TestSearchByKeywordOverEverything(t *testing.T) {
	after := 0
	tool := searchTool(t, &Searcher{After: func() { after++ }})
	r := runAs(t, tool, "main", map[string]any{"action": "search", "query": "integration tests"})
	if r.IsError || !strings.Contains(r.Text, "ranked by keyword") {
		t.Fatalf("%+v", r)
	}
	for _, want := range []string{"[lesson, pitfall] Run the postgres migration", "[turn, t12]", `recall(turns="t12")`} {
		if !strings.Contains(r.Text, want) {
			t.Errorf("search lacks %q:\n%s", want, r.Text)
		}
	}
	if after != 1 {
		t.Errorf("After was called %d times", after)
	}
	r = runAs(t, tool, "main", map[string]any{"action": "search", "query": "how do we ship"})
	if !strings.HasPrefix(r.Text, "nothing in memory matches") {
		t.Errorf("a keyword search found a note by meaning:\n%s", r.Text)
	}
	r = runAs(t, tool, "main", map[string]any{"action": "search", "query": "endpoints", "scope": "session"})
	if !strings.Contains(r.Text, "[note, session] Decided to keep the v1 endpoints") || strings.Contains(r.Text, "lesson") {
		t.Errorf("a search of one scope:\n%s", r.Text)
	}
	if r := runAs(t, tool, "main", map[string]any{"action": "search"}); !r.IsError {
		t.Errorf("a search without a query: %+v", r)
	}
}

// With an embedder, search finds by meaning what keywords miss; a reranker then orders the candidates; an embedder that fails
// falls back to keywords and says so.
func TestSearchByMeaningAndReranker(t *testing.T) {
	tool := searchTool(t, &Searcher{Emb: meaningEmbedder{}, Cache: &lessons.VecCache{}})
	r := runAs(t, tool, "main", map[string]any{"action": "search", "query": "how do we ship"})
	if !strings.Contains(r.Text, "ranked by meaning:") || !strings.Contains(r.Text, "1. [note, project] Releases are cut with make dist") {
		t.Fatalf("by meaning:\n%s", r.Text)
	}
	rr := &pickReranker{want: "schema.yaml"}
	tool = searchTool(t, &Searcher{Emb: meaningEmbedder{}, RR: rr})
	r = runAs(t, tool, "main", map[string]any{"action": "search", "query": "api package releases"})
	if rr.calls != 1 || !strings.Contains(r.Text, "ranked by meaning and a reranker") || !strings.Contains(r.Text, "1. [note, project] The api package is generated") {
		t.Fatalf("reranked:\n%s", r.Text)
	}
	tool = searchTool(t, &Searcher{Emb: meaningEmbedder{fail: errors.New("503 unavailable")}})
	r = runAs(t, tool, "main", map[string]any{"action": "search", "query": "integration tests"})
	if r.IsError || !strings.Contains(r.Text, "ranked by keyword") || !strings.Contains(r.Text, "503 unavailable") || !strings.Contains(r.Text, "postgres migration") {
		t.Fatalf("fallback:\n%s", r.Text)
	}
}

// A session without the global memory searches nothing either.
func TestSearchWhenMemoryIsOff(t *testing.T) {
	if r := runAs(t, Off(), "main", map[string]any{"action": "search", "query": "x"}); r.Text != offText {
		t.Errorf("%+v", r)
	}
}

// The spec names every action and scope, so a model sees what it can do.
func TestSpecNamesScopesAndSearch(t *testing.T) {
	s := (&Tool{}).Spec()
	for _, want := range []string{`"search"`, `"session"`, `"query"`} {
		if !strings.Contains(string(s.InputSchema), want) {
			t.Errorf("schema lacks %s", want)
		}
	}
	if s.Name != perm.ToolMemory || !strings.Contains(s.Description, "search it when a task starts") {
		t.Errorf("spec: %+v", s)
	}
}
