package settings

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/anemos-labs/sleipnir/internal/config"
	"github.com/anemos-labs/sleipnir/internal/lore"
	"github.com/anemos-labs/sleipnir/internal/memory"
	"github.com/anemos-labs/sleipnir/internal/session"
	"github.com/anemos-labs/sleipnir/internal/tools/memtool"
	"github.com/anemos-labs/sleipnir/internal/web/wire"
)

const testLessons = `{"version":1,"lessons":[
{"id":"a1b2c3d4e5f6","kind":"strategy","text":"Write the CLI test first.","task":"a link checker","vec":[1,0],"uses":3,"wins":2,"losses":1,"created":"2026-10-01T10:00:00Z","last":"2026-10-02T10:00:00Z"},
{"id":"0f9e8d7c6b5a","kind":"pitfall","text":"Two dev servers on one port collide.","vec":[0,1],"uses":0,"wins":0,"losses":0,"created":"2026-10-01T10:00:00Z","last":"2026-10-01T10:00:00Z"}]}`

// memEnv is a server whose home has notes, an instruction file and lessons, and whose project has an AGENTS.md.
func memEnv(t *testing.T) *testEnv {
	return newEnv(t, func(home, repo string) {
		write(t, filepath.Join(home, ".sleipnir", "MEMORY.md"), "Notes the agent saved with its memory tool.\n- The user prefers pnpm.\n- CI runs Node 22.\n")
		write(t, filepath.Join(home, ".sleipnir", "SLEIPNIR.md"), "Answer in plain English.\n")
		write(t, filepath.Join(home, ".sleipnir", "lessons.json"), testLessons)
		write(t, filepath.Join(repo, "AGENTS.md"), "# Rules\n- Use Go.\n")
	})
}

// fileRow finds a place in a view.
func fileRow(t *testing.T, v wire.MemoryView, path string) wire.MemoryFile {
	t.Helper()
	for _, f := range v.Files {
		if f.Path == path {
			return f
		}
	}
	t.Fatalf("no %s among %+v", path, v.Files)
	return wire.MemoryFile{}
}

func TestMemoryViewListsNotesFilesAndLessons(t *testing.T) {
	e := memEnv(t)
	var v wire.MemoryView
	e.ok(http.MethodGet, "/api/sessions/t1/memory", nil, nil, &v)
	if strings.Join(v.Notes.Notes, "|") != "The user prefers pnpm.|CI runs Node 22." || v.Notes.Version == "" || !v.Notes.On || v.Notes.Path != "~/.sleipnir/MEMORY.md" {
		t.Errorf("notes = %+v", v.Notes)
	}
	if u := fileRow(t, v, "~/.sleipnir/SLEIPNIR.md"); !u.Exists || !u.Loaded || !u.Editable || u.Text != "Answer in plain English.\n" || u.Scope != "user" {
		t.Errorf("the user's file = %+v", u)
	}
	// the project is not trusted: its file is listed, editable, and not read
	if a := fileRow(t, v, "AGENTS.md"); !a.Exists || a.Loaded || !a.Editable || !strings.Contains(a.Why, "not trusted") {
		t.Errorf("AGENTS.md = %+v", a)
	}
	if c := fileRow(t, v, "CLAUDE.md"); c.Exists || c.Version != "" || !c.Editable || c.Scope != "project" {
		t.Errorf("a place with no file = %+v", c)
	}
	fileRow(t, v, "SLEIPNIR.local.md")
	for _, f := range v.Files {
		if strings.HasSuffix(f.Path, "MEMORY.md") {
			t.Errorf("the notes file is listed among the instruction files: %+v", f)
		}
	}
	if len(v.Lessons.Lessons) != 2 || v.Lessons.Lessons[0].ID != "a1b2c3d4e5f6" || v.Lessons.Lessons[0].Task != "a link checker" || v.Lessons.Lessons[0].Utility <= 0.5 {
		t.Errorf("lessons = %+v", v.Lessons)
	}
	if v.Trusted || v.Root == "" {
		t.Errorf("trusted %v, root %q", v.Trusted, v.Root)
	}
}

func TestMemoryViewOfATrustedProjectReadsItsFiles(t *testing.T) {
	e := memEnv(t)
	e.startSession(session.Options{TrustProject: true})
	var v wire.MemoryView
	e.ok(http.MethodGet, "/api/sessions/t1/memory", nil, nil, &v)
	if a := fileRow(t, v, "AGENTS.md"); !a.Loaded || a.Why != "" {
		t.Errorf("AGENTS.md of a trusted project = %+v", a)
	}
}

func TestMemoryNotesAreReplacedFromTheirVersion(t *testing.T) {
	e := memEnv(t)
	var v wire.MemoryView
	e.ok(http.MethodGet, "/api/sessions/t1/memory", nil, nil, &v)
	old := v.Notes.Version
	e.ok(http.MethodPut, "/api/sessions/t1/memory/notes", wire.MemoryNotesWrite{Notes: []string{"  The user   prefers pnpm\tand Bun. ", "", "CI runs Node 22.", "ci runs node 22."}, Version: old}, nil, &v)
	if strings.Join(v.Notes.Notes, "|") != "The user prefers pnpm and Bun.|CI runs Node 22." || v.Notes.Version == old {
		t.Fatalf("notes after the write = %+v", v.Notes)
	}
	b, _ := os.ReadFile(filepath.Join(e.home, ".sleipnir", "MEMORY.md"))
	if !strings.HasPrefix(string(b), "Notes the agent saved") || !strings.Contains(string(b), "\n- The user prefers pnpm and Bun.\n- CI runs Node 22.\n") {
		t.Errorf("MEMORY.md = %q", b)
	}
	if rec := e.do(http.MethodPut, "/api/sessions/t1/memory/notes", wire.MemoryNotesWrite{Notes: []string{"x"}, Version: old}, nil); rec.Code != http.StatusConflict || errCode(rec) != "changed" {
		t.Errorf("a write from a stale version: %d %s", rec.Code, rec.Body.String())
	}
	if rec := e.do(http.MethodPut, "/api/sessions/t1/memory/notes", wire.MemoryNotesWrite{Notes: []string{strings.Repeat("a", memtool.MaxNoteRunes+1)}, Version: v.Notes.Version}, nil); rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), fmt.Sprintf("limit is %d", memtool.MaxNoteRunes)) {
		t.Errorf("a note over the limit: %d %s", rec.Code, rec.Body.String())
	}
}

func TestMemoryFilesAreWrittenOnlyInTheirPlaces(t *testing.T) {
	e := memEnv(t)
	var v wire.MemoryView
	e.ok(http.MethodGet, "/api/sessions/t1/memory", nil, nil, &v)
	agents := fileRow(t, v, "AGENTS.md")
	e.ok(http.MethodPut, "/api/sessions/t1/memory/file", wire.MemoryFileWrite{Path: "AGENTS.md", Text: "# Rules\n- Use Go 1.25.\n", Version: agents.Version}, nil, &v)
	if b, _ := os.ReadFile(filepath.Join(e.repo, "AGENTS.md")); string(b) != "# Rules\n- Use Go 1.25.\n" {
		t.Errorf("AGENTS.md = %q", b)
	}
	if rec := e.do(http.MethodPut, "/api/sessions/t1/memory/file", wire.MemoryFileWrite{Path: "AGENTS.md", Text: "lost", Version: agents.Version}, nil); rec.Code != http.StatusConflict || errCode(rec) != "changed" {
		t.Errorf("a write from a stale version: %d %s", rec.Code, rec.Body.String())
	}
	// a place with no file yet is created with its folder
	e.ok(http.MethodPut, "/api/sessions/t1/memory/file", wire.MemoryFileWrite{Path: ".sleipnir/SLEIPNIR.md", Text: "Use conventional commits.\n"}, nil, &v)
	if b, _ := os.ReadFile(filepath.Join(e.repo, ".sleipnir", "SLEIPNIR.md")); string(b) != "Use conventional commits.\n" {
		t.Errorf(".sleipnir/SLEIPNIR.md = %q", b)
	}
	e.ok(http.MethodPut, "/api/memory/file", wire.MemoryFileWrite{Path: "~/.sleipnir/SLEIPNIR.md", Text: "Be brief.\n", Version: fileRow(t, v, "~/.sleipnir/SLEIPNIR.md").Version}, nil, &v)
	if b, _ := os.ReadFile(filepath.Join(e.home, ".sleipnir", "SLEIPNIR.md")); string(b) != "Be brief.\n" {
		t.Errorf("the user's file = %q", b)
	}
	for _, p := range []string{"README.md", "../AGENTS.md", "/etc/passwd", "~/.sleipnir/MEMORY.md", "~/.sleipnir/config.json", ""} {
		if rec := e.do(http.MethodPut, "/api/sessions/t1/memory/file", wire.MemoryFileWrite{Path: p, Text: "x"}, nil); rec.Code != http.StatusBadRequest || errCode(rec) != "bad_path" {
			t.Errorf("%q: %d %s", p, rec.Code, rec.Body.String())
		}
	}
	if rec := e.do(http.MethodPut, "/api/sessions/t1/memory/file", wire.MemoryFileWrite{Path: "CLAUDE.md", Text: "a\x00b"}, nil); rec.Code != http.StatusBadRequest {
		t.Errorf("text with a NUL: %d %s", rec.Code, rec.Body.String())
	}
	// the project's AGENTS.md that is a link is shown, not written: the write would land wherever the link leads
	outside := filepath.Join(t.TempDir(), "elsewhere.md")
	write(t, outside, "elsewhere\n")
	if err := os.Remove(filepath.Join(e.repo, "AGENTS.md")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(e.repo, "AGENTS.md")); err != nil {
		t.Skip(err)
	}
	e.ok(http.MethodGet, "/api/sessions/t1/memory", nil, nil, &v)
	if a := fileRow(t, v, "AGENTS.md"); a.Editable || !a.Exists || a.Text != "" {
		t.Errorf("a linked AGENTS.md = %+v", a)
	}
	if rec := e.do(http.MethodPut, "/api/sessions/t1/memory/file", wire.MemoryFileWrite{Path: "AGENTS.md", Text: "x"}, nil); rec.Code != http.StatusBadRequest || errCode(rec) != "bad_path" {
		t.Errorf("a linked AGENTS.md written: %d %s", rec.Code, rec.Body.String())
	}
	if b, _ := os.ReadFile(outside); string(b) != "elsewhere\n" {
		t.Errorf("the link's target changed: %q", b)
	}
}

func TestMemoryLessonsCanBeRemoved(t *testing.T) {
	e := memEnv(t)
	var v wire.MemoryView
	e.ok(http.MethodDelete, "/api/sessions/t1/memory/lessons/0f9e8d7c6b5a", nil, nil, &v)
	if len(v.Lessons.Lessons) != 1 || v.Lessons.Lessons[0].ID != "a1b2c3d4e5f6" {
		t.Fatalf("lessons after the removal = %+v", v.Lessons.Lessons)
	}
	if rec := e.do(http.MethodDelete, "/api/sessions/t1/memory/lessons/0f9e8d7c6b5a", nil, nil); rec.Code != http.StatusNotFound {
		t.Errorf("removing it again: %d %s", rec.Code, rec.Body.String())
	}
	if rec := e.do(http.MethodDelete, "/api/sessions/t1/memory/lessons/NOT-AN-ID", nil, nil); rec.Code != http.StatusBadRequest {
		t.Errorf("a malformed id: %d %s", rec.Code, rec.Body.String())
	}
}

func TestMemoryWithoutATabShowsOnlyTheUsersFiles(t *testing.T) {
	e := memEnv(t)
	var v wire.MemoryView
	e.ok(http.MethodGet, "/api/memory", nil, nil, &v)
	if len(v.Files) != 1 || v.Files[0].Path != "~/.sleipnir/SLEIPNIR.md" || v.Root != "" || len(v.Notes.Notes) != 2 || v.Project != nil || v.Lore != nil {
		t.Errorf("the view without a tab = %+v", v)
	}
	if rec := e.do(http.MethodPut, "/api/memory/file", wire.MemoryFileWrite{Path: "AGENTS.md", Text: "x"}, nil); rec.Code != http.StatusBadRequest {
		t.Errorf("a project file without a tab: %d %s", rec.Code, rec.Body.String())
	}
	if rec := e.do(http.MethodGet, "/api/sessions/nope/memory", nil, nil); rec.Code != http.StatusNotFound {
		t.Errorf("an unknown tab: %d", rec.Code)
	}
}

// The project's notes, kept under the state directory, are on the page whether or not the project is trusted, labelled with their
// scope, and edited like the user's (scope project) with nothing written into the repository. The file an earlier version kept in
// the repository is shown as such (scope legacy) and edited with the .gitignore that keeps it out of git. The project's lore by role is
// read from the state directory, each role in name order.
func TestMemoryViewShowsTheProjectsNotesAndLore(t *testing.T) {
	e := memEnv(t)
	write(t, filepath.Join(e.repo, ".sleipnir", "MEMORY.local.md"), "- make gen regenerates the client.\n")
	write(t, session.ProjectNotesPath(e.home, e.repo), "- Releases are cut with make dist.\n")
	dir := lore.ProjectDir(session.StateRoot(e.home), e.repo)
	write(t, filepath.Join(dir, "reviewer.md"), "# What the reviewer role learned in this project\n\n- [canon] Money is integer cents.\n- [insight ×2] Run make check before approving.\n")
	write(t, filepath.Join(dir, "backend.md"), "- [insight] The API client is generated.\n")
	var v wire.MemoryView
	e.ok(http.MethodGet, "/api/sessions/t1/memory", nil, nil, &v)
	if v.Project == nil || v.Project.Scope != "project" || strings.Join(v.Project.Notes, "|") != "Releases are cut with make dist." || !strings.HasPrefix(v.Project.Path, "~/.sleipnir/projects/") || !strings.Contains(v.Project.Label, "outside the repository") {
		t.Fatalf("project notes = %+v", v.Project)
	}
	if v.Legacy == nil || v.Legacy.Scope != "legacy" || strings.Join(v.Legacy.Notes, "|") != "make gen regenerates the client." || v.Legacy.Path != ".sleipnir/MEMORY.local.md" || v.Legacy.Version == "" {
		t.Fatalf("legacy notes = %+v", v.Legacy)
	}
	if v.Notes.Scope != "user" || v.Notes.Label == "" || v.Session != nil {
		t.Errorf("user notes %+v, session %+v", v.Notes, v.Session)
	}
	if v.Lore == nil || len(v.Lore.Roles) != 2 || v.Lore.Roles[0].Role != "backend" || v.Lore.Roles[1].Role != "reviewer" {
		t.Fatalf("lore = %+v", v.Lore)
	}
	if it := v.Lore.Roles[1].Items; len(it) != 2 || it[0].Stage != "canon" || it[1].Confirmed != 2 || it[1].Text != "Run make check before approving." {
		t.Errorf("reviewer lore = %+v", it)
	}
	e.ok(http.MethodPut, "/api/sessions/t1/memory/notes", wire.MemoryNotesWrite{Scope: "project", Notes: []string{"Releases are cut with make dist.", "Tests need Docker."}, Version: v.Project.Version}, nil, &v)
	if strings.Join(v.Project.Notes, "|") != "Releases are cut with make dist.|Tests need Docker." || len(v.Notes.Notes) != 2 {
		t.Errorf("after the edit: project %+v, user %+v", v.Project, v.Notes)
	}
	if _, err := os.Stat(filepath.Join(e.repo, ".sleipnir", ".gitignore")); err == nil {
		t.Error("an edit of the project's notes wrote into the repository")
	}
	e.ok(http.MethodPut, "/api/sessions/t1/memory/notes", wire.MemoryNotesWrite{Scope: "legacy", Notes: []string{"make gen regenerates the client.", "x y z"}, Version: v.Legacy.Version}, nil, &v)
	if strings.Join(v.Legacy.Notes, "|") != "make gen regenerates the client.|x y z" {
		t.Errorf("after the edit of the earlier file: %+v", v.Legacy)
	}
	if b, err := os.ReadFile(filepath.Join(e.repo, ".sleipnir", ".gitignore")); err != nil || !strings.Contains(string(b), "MEMORY.local.md") {
		t.Errorf(".gitignore: %q %v", b, err)
	}
	for _, scope := range []string{"team", "session"} {
		if rec := e.do(http.MethodPut, "/api/sessions/t1/memory/notes", wire.MemoryNotesWrite{Scope: scope, Notes: []string{"x"}}, nil); rec.Code != http.StatusBadRequest {
			t.Errorf("scope %s on a tab without a session: %d", scope, rec.Code)
		}
	}
	if rec := e.do(http.MethodPut, "/api/memory/notes", wire.MemoryNotesWrite{Scope: "project", Notes: []string{"x"}}, nil); rec.Code != http.StatusBadRequest {
		t.Errorf("project notes without a tab: %d", rec.Code)
	}
}

// The semantic memory mode is shown on the Memory page and the Models page, and saved in the user's configuration; a mode it does
// not know is refused, and a layer above the user's file that sets another is named.
func TestMemorySemanticModeIsSaved(t *testing.T) {
	e := memEnv(t)
	var v wire.MemoryView
	e.ok(http.MethodGet, "/api/sessions/t1/memory", nil, nil, &v)
	if v.Semantic.Mode != config.SemanticRoles || len(v.Semantic.Modes) != 3 || v.Semantic.Embedder != "" || v.Semantic.File == "" {
		t.Fatalf("semantic = %+v", v.Semantic)
	}
	var r wire.MemorySemanticSaved
	e.ok(http.MethodPost, "/api/memory/semantic", wire.MemorySemanticSave{Mode: "Provider"}, nil, &r)
	if !r.OK || r.Saved != config.SemanticProvider || r.Over != "" {
		t.Fatalf("saved = %+v", r)
	}
	cfg, _, _ := config.Load(config.LoadOpts{Home: e.home, Cwd: e.home, UntrustedProject: true})
	if cfg.Memory.Semantic != config.SemanticProvider {
		t.Errorf("the configuration holds %q", cfg.Memory.Semantic)
	}
	e.ok(http.MethodGet, "/api/sessions/t1/memory", nil, nil, &v)
	var mv wire.ModelsView
	e.ok(http.MethodGet, "/api/models", nil, nil, &mv)
	if v.Semantic.Mode != config.SemanticProvider || mv.MemorySemantic != config.SemanticProvider {
		t.Errorf("after the save: memory page %q, models page %q", v.Semantic.Mode, mv.MemorySemantic)
	}
	if rec := e.do(http.MethodPost, "/api/memory/semantic", wire.MemorySemanticSave{Mode: "always"}, nil); rec.Code != http.StatusBadRequest {
		t.Errorf("an unknown mode: %d", rec.Code)
	}
	t.Setenv("SLEIPNIR_MEMORY_SEMANTIC", "off")
	e.ok(http.MethodPost, "/api/memory/semantic", wire.MemorySemanticSave{Mode: "roles"}, nil, &r)
	if r.Saved != config.SemanticOff || !strings.Contains(r.Over, "SLEIPNIR_MEMORY_SEMANTIC") {
		t.Errorf("a variable above the file: %+v", r)
	}
}

// The page can save as many notes as the memory tool keeps: the body of the PUT is not held under them.
func TestMemoryNotesCanBeSavedUpToTheToolsCeiling(t *testing.T) {
	e := memEnv(t)
	var v wire.MemoryView
	e.ok(http.MethodGet, "/api/sessions/t1/memory", nil, nil, &v)
	var notes []string
	for size := 0; size+memtool.MaxNoteRunes+8 < memtool.MaxBytes; size += memtool.MaxNoteRunes + 3 {
		notes = append(notes, fmt.Sprintf("N%04d ", len(notes))+strings.Repeat(`<`, memtool.MaxNoteRunes-6)) // "<" is six bytes in Go's JSON (\u003c)
	}
	e.ok(http.MethodPut, "/api/sessions/t1/memory/notes", wire.MemoryNotesWrite{Notes: notes, Version: v.Notes.Version}, nil, &v)
	if len(v.Notes.Notes) != len(notes) {
		t.Fatalf("saved %d of %d notes", len(v.Notes.Notes), len(notes))
	}
	// Removing one note still sends far more than the old 64 KB body limit.
	e.ok(http.MethodPut, "/api/sessions/t1/memory/notes", wire.MemoryNotesWrite{Notes: notes[1:], Version: v.Notes.Version}, nil, &v)
	if len(v.Notes.Notes) != len(notes)-1 {
		t.Fatalf("after removing one: %d notes", len(v.Notes.Notes))
	}
}

// A notes file written by hand over the tool's MaxBytes (up to the file ceiling) can still be shortened from the page.
func TestMemoryNotesWrittenByHandOverTheCeilingCanBeShortened(t *testing.T) {
	e := memEnv(t)
	var b strings.Builder
	b.WriteString("Notes the agent saved with its memory tool.\n")
	var notes []string
	for b.Len()+memtool.MaxNoteRunes+8 < memtool.MaxFileBytes-1024 {
		n := fmt.Sprintf("N%04d ", len(notes)) + strings.Repeat("<", memtool.MaxNoteRunes-6)
		notes = append(notes, n)
		b.WriteString("- " + n + "\n")
	}
	write(t, filepath.Join(e.home, ".sleipnir", "MEMORY.md"), b.String())
	var v wire.MemoryView
	e.ok(http.MethodGet, "/api/sessions/t1/memory", nil, nil, &v)
	if len(v.Notes.Notes) != len(notes) {
		t.Fatalf("read %d of %d notes", len(v.Notes.Notes), len(notes))
	}
	e.ok(http.MethodPut, "/api/sessions/t1/memory/notes", wire.MemoryNotesWrite{Notes: notes[1:], Version: v.Notes.Version}, nil, &v)
	if len(v.Notes.Notes) != len(notes)-1 {
		t.Fatalf("after removing one: %d notes", len(v.Notes.Notes))
	}
}

// An instruction file near the size limit whose every character JSON escapes is still saved, not refused for its body size.
func TestAnInstructionFileOfEscapedTextUpToTheLimitIsSaved(t *testing.T) {
	e := memEnv(t)
	text := strings.Repeat(`<\`, (memory.MaxFileBytes-1024)/2) // "<" is six bytes in Go's JSON (<) and "\" two
	var v wire.MemoryView
	e.ok(http.MethodGet, "/api/memory", nil, nil, &v)
	e.ok(http.MethodPut, "/api/memory/file", wire.MemoryFileWrite{Path: "~/.sleipnir/SLEIPNIR.md", Text: text, Version: fileRow(t, v, "~/.sleipnir/SLEIPNIR.md").Version}, nil, &v)
	b, err := os.ReadFile(filepath.Join(e.home, ".sleipnir", "SLEIPNIR.md"))
	if err != nil || string(b) != text {
		t.Fatalf("SLEIPNIR.md was not saved whole: %d of %d bytes (%v)", len(b), len(text), err)
	}
}

// A note written by hand that the page shows cut or cleaned is saved again whole when the page sends it back unchanged: removing
// another note does not write the shown form over it.
func TestMemoryNotesTheyShowCutAreKeptWholeOnASave(t *testing.T) {
	e := memEnv(t)
	long := "N0 " + strings.Repeat("😀", memtool.MaxNoteRunes+2000)
	fmtd := "N1 a​note with a format character"
	write(t, filepath.Join(e.home, ".sleipnir", "MEMORY.md"), "Notes the agent saved with its memory tool.\n- "+long+"\n- "+fmtd+"\n- N2 a short note\n")
	var v wire.MemoryView
	e.ok(http.MethodGet, "/api/sessions/t1/memory", nil, nil, &v)
	if len(v.Notes.Notes) != 3 || v.Notes.Notes[0] == long || v.Notes.Notes[1] == fmtd {
		t.Fatalf("the view does not show the long and the formatted notes cleaned: %d notes", len(v.Notes.Notes))
	}
	e.ok(http.MethodPut, "/api/sessions/t1/memory/notes", wire.MemoryNotesWrite{Notes: v.Notes.Notes[:2], Version: v.Notes.Version}, nil, &v)
	b, err := os.ReadFile(filepath.Join(e.home, ".sleipnir", "MEMORY.md"))
	if err != nil || !strings.Contains(string(b), long) || !strings.Contains(string(b), fmtd) || strings.Contains(string(b), "N2") {
		t.Fatalf("the save did not keep the notes it left whole (%v):\n%.300s", err, b)
	}
}

// Notes left as shown keep their exact bytes (an escape sequence, repeated spaces), notes that look the same keep their own
// text, and a list of many copies of one shown form puts the note behind it back once.
func TestMemoryNotesLeftAsShownKeepTheirBytes(t *testing.T) {
	e := memEnv(t)
	esc := "deploy \x1b[31mproduction  now"
	zw, plain := "a​b", "ab"
	write(t, filepath.Join(e.home, ".sleipnir", "MEMORY.md"), "Notes the agent saved with its memory tool.\n- "+esc+"\n- "+zw+"\n- "+plain+"\n- N3 to remove\n")
	var v wire.MemoryView
	e.ok(http.MethodGet, "/api/sessions/t1/memory", nil, nil, &v)
	if len(v.Notes.Notes) != 4 {
		t.Fatalf("read %d notes", len(v.Notes.Notes))
	}
	sent := append([]string{}, v.Notes.Notes[:3]...)
	for range 1000 {
		sent = append(sent, v.Notes.Notes[1]) // copies of the shown "ab"
	}
	e.ok(http.MethodPut, "/api/sessions/t1/memory/notes", wire.MemoryNotesWrite{Notes: sent, Version: v.Notes.Version}, nil, &v)
	b, err := os.ReadFile(filepath.Join(e.home, ".sleipnir", "MEMORY.md"))
	got := string(b)
	if err != nil || !strings.Contains(got, "- "+esc+"\n") || !strings.Contains(got, "- "+zw+"\n") || !strings.Contains(got, "- "+plain+"\n") || strings.Contains(got, "N3") {
		t.Fatalf("the save did not keep each note's own text (%v):\n%q", err, got)
	}
	if n := strings.Count(got, "\n- "); n != 3 {
		t.Fatalf("%d notes saved, want 3:\n%q", n, got)
	}
}

// Stored notes that differ only in case or spacing are all kept by a save that leaves them as they are, and a new note that
// repeats one of them is not added.
func TestMemoryNotesThatDifferOnlyInCaseAreAllKept(t *testing.T) {
	e := memEnv(t)
	write(t, filepath.Join(e.home, ".sleipnir", "MEMORY.md"), "Notes the agent saved with its memory tool.\n- Deploy now\n- deploy now\n- N2 to remove\n")
	var v wire.MemoryView
	e.ok(http.MethodGet, "/api/sessions/t1/memory", nil, nil, &v)
	if len(v.Notes.Notes) != 3 {
		t.Fatalf("read %d notes", len(v.Notes.Notes))
	}
	sent := append(append([]string{}, v.Notes.Notes[:2]...), "DEPLOY NOW")
	e.ok(http.MethodPut, "/api/sessions/t1/memory/notes", wire.MemoryNotesWrite{Notes: sent, Version: v.Notes.Version}, nil, &v)
	b, err := os.ReadFile(filepath.Join(e.home, ".sleipnir", "MEMORY.md"))
	got := string(b)
	if err != nil || !strings.Contains(got, "- Deploy now\n") || !strings.Contains(got, "- deploy now\n") || strings.Contains(got, "DEPLOY") || strings.Contains(got, "N2") {
		t.Fatalf("the save did not keep both stored notes and only them (%v):\n%q", err, got)
	}
}

// Many copies of a large note's shown form restore the note behind it once: the other copies stay the short shown text, so a
// small request cannot make the save clean and check the large note again for each copy.
func TestALargeNoteIsRestoredOnceForManyCopiesOfItsShownForm(t *testing.T) {
	big := "a" + strings.Repeat("​", 80000)
	shown := shownNote(big)
	if shown == big || len(shown) > 64 {
		t.Fatalf("the large note is not shown short: %d bytes", len(shown))
	}
	sent := make([]string, 30000)
	for i := range sent {
		sent[i] = shown
	}
	out, kept := exactNotes([]string{big}, sent)
	restored, keptN := 0, 0
	for i := range out {
		if out[i] == big {
			restored++
		}
		if kept[i] {
			keptN++
		}
	}
	if restored != 1 || keptN != 1 || !kept[0] {
		t.Fatalf("the large note was restored %d times (%d kept), want once, for the first copy", restored, keptN)
	}
}
