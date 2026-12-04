package session

import (
	"fmt"
	"path/filepath"

	"github.com/anemos-labs/sleipnir/internal/memory"
	"github.com/anemos-labs/sleipnir/internal/plugin"
	"github.com/anemos-labs/sleipnir/internal/tools/memtool"
)

// The project's notes file of an earlier version (.sleipnir/MEMORY.local.md, in the repository) is moved into the project's notes
// under the state directory once (memtool.MigrateLegacy):
//
//   - at the start of a session of a trusted project, without a question: its notes were shown to every session of the project
//     already, so moving them shows nothing new; the person is told what moved;
//   - in a project that is not trusted, only at the person's word (/memory migrate, or /memory migrate skip to leave them out):
//     the file is the repository's text, which an untrusted project's sessions never read, and moving it unasked would make a
//     cloned repository's text the agents' own notes. Each start says the file is there and how to deal with it.
//
// The old file stays, marked moved or skipped, and is no longer read.

// legacyNotesPath is the project's notes file of an earlier version, "" without a project.
func (s *Session) legacyNotesPath() string {
	if s.opts.Root == "" {
		return ""
	}
	return filepath.Join(s.opts.Root, filepath.FromSlash(memory.ProjectNotes))
}

// migrateLegacyAtStart points out the old notes file at the start of a session with the memory tool. Nothing is moved without the
// person's /memory migrate: moved notes are the person's own and stay whatever the project's trust is later, while notes in the
// repository are the repository's, read like its other local files only while the project is trusted.
func (s *Session) migrateLegacyAtStart() {
	legacy := s.legacyNotesPath()
	if legacy == "" || s.opts.NoMemory || !s.pluginOn(plugin.MemoryTool) {
		return
	}
	notes, state, err := memtool.LegacyNotes(legacy)
	if err != nil || state != "" || len(notes) == 0 {
		return // a file that is missing, empty, dealt with or refused (a link) is not worth a word at every start
	}
	if !s.opts.TrustProject {
		s.startNotice(fmt.Sprintf("%s holds %s an earlier version kept in the repository. The project is not trusted, so they are neither read nor moved: /memory migrate moves them into the project's notes under the data directory, /memory migrate skip leaves them out", memory.ProjectNotes, notesCount(len(notes))))
		return
	}
	s.startNotice(fmt.Sprintf("%s holds %s an earlier version kept in the repository: they are read from there while the project is trusted. /memory migrate moves them into the project's notes under the data directory, where they stay whatever the repository holds later; /memory migrate skip leaves them out", memory.ProjectNotes, notesCount(len(notes))))
}

// MigrateLegacyNotes moves the notes of the project's old notes file into the project's notes under the state directory, or with
// skip marks the file so its notes are left out, and says what it did. It is the person's own act (/memory migrate), so it does not
// ask about trust.
func (s *Session) MigrateLegacyNotes(skip bool) (string, error) {
	legacy, project := s.legacyNotesPath(), ProjectNotesPath(s.opts.Home, s.opts.Root)
	if legacy == "" {
		return "", fmt.Errorf("this session has no project")
	}
	// The marker changes a file the trust in the project covers: the person's yes is renewed for that edit, as for the session's
	// other writes of instruction files.
	renew := s.trustWrite()
	var m memtool.Migration
	var err error
	if skip {
		m, err = memtool.SkipLegacy(s.notesState(), legacy)
	} else {
		m, err = memtool.MigrateLegacy(s.notesState(), legacy, project)
	}
	renew([]string{memory.ProjectNotes}, "marking the old project notes")
	msg, err := migrationText(m, err, skip)
	if err != nil {
		return "", err
	}
	return withNotice(msg, m.Notice), nil
}

// migrationText says what MigrateLegacyNotes did: m and err are what the migration returned, skip that the notes were left out.
func migrationText(m memtool.Migration, err error, skip bool) (string, error) {
	switch {
	case err != nil:
		return "", fmt.Errorf("%s was not moved: %w", memory.ProjectNotes, err)
	case m.State == memory.LegacyMoved:
		return fmt.Sprintf("the notes of %s were moved already", memory.ProjectNotes), nil
	case m.State == memory.LegacySkipped:
		return fmt.Sprintf("the notes of %s were left out already", memory.ProjectNotes), nil
	case m.Notes == 0:
		return fmt.Sprintf("%s holds no notes", memory.ProjectNotes), nil
	case skip:
		return fmt.Sprintf("left out the %s of %s: the file stays, marked skipped, and is no longer read", notesCount(m.Notes), memory.ProjectNotes), nil
	}
	msg := fmt.Sprintf("moved %s from %s (where an earlier version kept them) into the project's notes under the data directory", notesCount(m.Moved), memory.ProjectNotes)
	if m.Already > 0 {
		msg += fmt.Sprintf(" (%d were there already)", m.Already)
	}
	return msg + "; the old file stays, marked moved, and is no longer read. /memory list shows them", nil
}

// notesCount is n project notes in words: "1 project note", "3 project notes".
func notesCount(n int) string {
	if n == 1 {
		return "1 project note"
	}
	return fmt.Sprintf("%d project notes", n)
}
