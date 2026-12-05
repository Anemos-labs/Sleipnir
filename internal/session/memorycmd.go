package session

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/anemos-labs/sleipnir/internal/memory"
	"github.com/anemos-labs/sleipnir/internal/perm"
	"github.com/anemos-labs/sleipnir/internal/tools"
	"github.com/anemos-labs/sleipnir/internal/tools/memtool"
)

// MemoryUsage is what /memory answers when it is not understood.
const MemoryUsage = "usage: /memory [list] [user|project|session] | add [scope] TEXT | remove [scope] N|WORDS | search [scope|code] QUERY | migrate [skip]"

// memoryScopes are the scopes /memory names, in the order it lists them.
var memoryScopes = []string{memtool.ScopeUser, memtool.ScopeProject, memtool.ScopeSession}

// MemoryFiles are the notes files of this session's memory, by scope, as the memory tool keeps them: the user's, the project's
// under the state directory, the session's, and the project's file of an earlier version when it is there and not dealt with yet.
func (s *Session) MemoryFiles() memtool.Files {
	f := memtool.Files{User: filepath.Join(s.opts.Home, ".sleipnir", NotesFile), Project: ProjectNotesPath(s.opts.Home, s.opts.Root), Session: SessionNotesPath(s.Dir), State: s.notesState()}
	if legacy := s.legacyNotesPath(); legacy != "" {
		if notes, state, err := memtool.LegacyNotes(legacy); err == nil && state == "" && len(notes) > 0 {
			f.Legacy = legacy
		}
	}
	if s.opts.Home == "" {
		f.User = ""
	}
	return f
}

// MemoryCommand carries out the person's /memory: list the notes of every scope or one, add a note to a scope, remove one by its
// number in list or by words only it contains, search the notes, lessons and (with scope code) the code, or move the project's
// notes of an earlier version (migrate, migrate skip). It is the person's own act: no permission is asked, as on the Memory page of
// the web interface, which edits the same files. It answers what it did, for the terminal and the web composer alike.
func (s *Session) MemoryCommand(ctx context.Context, args string) string {
	f := strings.Fields(args)
	action := "list"
	if len(f) > 0 && !slices.Contains(memoryScopes, strings.ToLower(f[0])) { // a scope alone lists it
		action, f = strings.ToLower(f[0]), f[1:]
	}
	scope := ""
	if len(f) > 0 && (slices.Contains(memoryScopes, strings.ToLower(f[0])) || strings.EqualFold(f[0], memtool.ScopeCode)) {
		scope, f = strings.ToLower(f[0]), f[1:]
	}
	text := strings.Join(f, " ")
	files := s.MemoryFiles()
	path := func(scope string) (string, error) {
		switch scope {
		case "", memtool.ScopeUser:
			return files.User, nil
		case memtool.ScopeProject:
			if files.Project == "" {
				return "", fmt.Errorf("this session has no project: save it with scope user")
			}
			return files.Project, nil
		case memtool.ScopeSession:
			if files.Session == "" {
				return "", fmt.Errorf("this session keeps no directory, so no session notes")
			}
			return files.Session, nil
		}
		return "", fmt.Errorf("scope %s is for search only", scope)
	}
	switch action {
	case "list", "ls":
		return s.listMemory(files, scope)
	case "add":
		p, err := path(scope)
		if err != nil {
			return "memory: " + err.Error()
		}
		return addNote(files.State, p, firstNonEmptyScope(scope), text)
	case "remove", "rm", "forget":
		p, err := path(scope)
		if err != nil {
			return "memory: " + err.Error()
		}
		return removeNote(files.State, p, firstNonEmptyScope(scope), text)
	case "search", "find":
		if strings.TrimSpace(text) == "" {
			return "memory: give what to search for: /memory search [scope|code] QUERY"
		}
		return s.searchMemory(ctx, files, scope, text)
	case "migrate":
		msg, err := s.MigrateLegacyNotes(strings.EqualFold(text, "skip"))
		if err != nil {
			return "memory: " + err.Error()
		}
		return msg
	}
	return MemoryUsage
}

// firstNonEmptyScope is scope, or user for none.
func firstNonEmptyScope(scope string) string {
	if scope == "" {
		return memtool.ScopeUser
	}
	return scope
}

// listMemory lists the notes of one scope, or of every scope the session has with each file's path, numbered as remove takes them.
func (s *Session) listMemory(files memtool.Files, only string) string {
	if only == memtool.ScopeCode {
		return "memory: scope code is for search only"
	}
	var b strings.Builder
	show := func(label, p string, readOnly bool) {
		notes, err := memtool.ReadNotes(p)
		shown := displayPath(s.opts.Home, p)
		if readOnly {
			shown = memory.ProjectNotes // in the project's root
		}
		fmt.Fprintf(&b, "%s (%s)\n", label, shown)
		switch {
		case err != nil:
			fmt.Fprintf(&b, "  cannot be read: %v\n", err)
		case len(notes) == 0:
			b.WriteString("  (none)\n")
		}
		for i, n := range notes {
			fmt.Fprintf(&b, "  %d. %s\n", i+1, tools.SanitizeForTerminal(n))
		}
		if readOnly && len(notes) > 0 {
			b.WriteString("  read only here: /memory migrate moves them into the project's notes, /memory migrate skip leaves them out\n")
		}
	}
	for _, sc := range memoryScopes {
		if only != "" && only != sc {
			continue
		}
		switch sc {
		case memtool.ScopeUser:
			if files.User != "" {
				show("user notes, every project", files.User, false)
			}
		case memtool.ScopeProject:
			if files.Project != "" {
				show("project notes, this project", files.Project, false)
			}
			if files.Legacy != "" {
				show("project notes an earlier version kept in the repository", files.Legacy, true)
			}
		case memtool.ScopeSession:
			if files.Session != "" {
				show("session notes, this session", files.Session, false)
			}
		}
	}
	if b.Len() == 0 {
		return "memory: this session keeps no notes in that scope"
	}
	return strings.TrimRight(b.String(), "\n")
}

// addNote adds text to the notes file at p, under the memory tool's limits and the notes lock (memtool.LockNotes, kept under the
// state directory state).
func addNote(state, p, scope, text string) string {
	note := strings.Join(strings.Fields(text), " ")
	switch {
	case note == "":
		return "memory: give the note: /memory add [scope] TEXT"
	case utf8.RuneCountInString(note) > memtool.MaxNoteRunes:
		return fmt.Sprintf("memory: that note is %d characters; the limit is %d", utf8.RuneCountInString(note), memtool.MaxNoteRunes)
	}
	unlock, notice := memtool.LockNotes(state, p)
	defer unlock()
	prev, err := memtool.ReadNotes(p)
	if err != nil {
		return "memory: " + err.Error()
	}
	if slices.ContainsFunc(prev, func(n string) bool { return strings.EqualFold(n, note) }) {
		return "memory: already saved"
	}
	next, err := memtool.CheckEdit(prev, append(slices.Clone(prev), note))
	if err == nil {
		err = memtool.WriteNotes(p, next)
	}
	if err != nil {
		return "memory: " + err.Error()
	}
	return withNotice(fmt.Sprintf("saved to the %s notes (%d now); agents see it from their next session on, and list and search find it now", scope, len(next)), notice)
}

// removeNote removes from the notes file at p the note numbered key in list, or the one note that contains the words key, under
// the notes lock (memtool.LockNotes, kept under the state directory state).
func removeNote(state, p, scope, key string) string {
	key = strings.TrimSpace(key)
	if key == "" {
		return "memory: give the note's number in /memory list, or words only it contains: /memory remove [scope] N|WORDS"
	}
	unlock, notice := memtool.LockNotes(state, p)
	defer unlock()
	notes, err := memtool.ReadNotes(p)
	if err != nil {
		return "memory: " + err.Error()
	}
	at := -1
	if n, err := strconv.Atoi(key); err == nil {
		if n < 1 || n > len(notes) {
			return fmt.Sprintf("memory: the %s notes have no note %d (they have %d)", scope, n, len(notes))
		}
		at = n - 1
	} else {
		var hits []int
		for i, n := range notes {
			if strings.Contains(strings.ToLower(n), strings.ToLower(key)) {
				hits = append(hits, i)
			}
		}
		switch len(hits) {
		case 0:
			return fmt.Sprintf("memory: no %s note contains %q", scope, key)
		case 1:
			at = hits[0]
		default:
			var b strings.Builder
			fmt.Fprintf(&b, "memory: %d %s notes contain %q; remove one by its number:", len(hits), scope, key)
			for _, i := range hits {
				fmt.Fprintf(&b, "\n  %d. %s", i+1, tools.SanitizeForTerminal(notes[i]))
			}
			return b.String()
		}
	}
	gone := notes[at]
	if err := memtool.WriteNotes(p, slices.Delete(slices.Clone(notes), at, at+1)); err != nil {
		return "memory: " + err.Error()
	}
	return withNotice(fmt.Sprintf("removed from the %s notes: %s", scope, tools.SanitizeForTerminal(gone)), notice)
}

// withNotice is msg followed by notice on a line of its own, or msg alone when notice is "".
func withNotice(msg, notice string) string {
	if notice == "" {
		return msg
	}
	return msg + "\n" + notice
}

// searchMemory runs the memory tool's search for the person: the notes of every scope (or one), the lessons, and with scope code
// the session's project, ranked as the agents' searches are.
func (s *Session) searchMemory(ctx context.Context, files memtool.Files, scope, query string) string {
	tool := memtool.NewFiles(files).WithSearch(s.memorySearcher(nil))
	in, _ := json.Marshal(map[string]string{"action": "search", "scope": scope, "query": query})
	res, err := tool.Run(ctx, &tools.Call{Name: perm.ToolMemory, Input: in, Env: &tools.Env{Perm: perm.AllowAll{}, Root: s.opts.Root, Cwd: s.opts.Cwd}})
	if err != nil {
		return "memory: " + err.Error()
	}
	return tools.SanitizeForTerminal(res.Text)
}

// displayPath is p with the home directory shown as ~.
func displayPath(home, p string) string {
	if home != "" {
		if rel, err := filepath.Rel(home, p); err == nil && rel != "." && !strings.HasPrefix(rel, "..") {
			return "~/" + filepath.ToSlash(rel)
		}
	}
	return p
}
