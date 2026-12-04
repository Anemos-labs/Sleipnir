package memtool

import (
	"cmp"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/anemos-labs/sleipnir/internal/memory"
)

// The project's notes file of an earlier version (memory.ProjectNotes, inside the repository) is dealt with once: its notes are
// moved into the project's notes the harness keeps under its state directory, or left out at the person's word. The old file stays
// where it is, with a marker as its first line (memory.LegacyMovedMarker or memory.LegacySkippedMarker) and a line saying what
// happened, and is no longer read. Moving twice changes nothing: a marked file is left alone, and a note the project's notes already
// have (ignoring case) is not added again.

// Migration is what MigrateLegacy or SkipLegacy did.
type Migration struct {
	// Notes is how many notes the old file holds; Moved how many were added to the project's notes, and Already how many of them
	// the project's notes had.
	Notes, Moved, Already int
	// State is the old file's state before the call: "" (not dealt with), memory.LegacyMoved or memory.LegacySkipped. A marked file
	// is not changed.
	State string
	// Notice says that a notes file was changed without the lock that excludes other processes (LockNotes); "" when it was had.
	Notice string
}

// LegacyNotes reads the old project notes file at legacy: its notes and its state (memory.LegacyState). A missing file holds no
// notes; a file a link would send elsewhere is an error (CheckProjectPath).
func LegacyNotes(legacy string) (notes []string, state string, err error) {
	if err := CheckProjectPath(legacy); err != nil {
		return nil, "", err
	}
	raw, notes, err := LoadNotes(legacy)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, "", nil
	}
	if err != nil {
		return nil, "", err
	}
	return notes, memory.LegacyState(raw), nil
}

// MigrateLegacy moves the notes of the old project notes file at legacy into the project's notes file at project, then marks the
// old file moved; both are changed under their locks (LockNotes, kept under the state directory state). A file already marked, or
// one with no notes, is left as it is. When the project's notes cannot take the notes (MaxNotes, MaxBytes), nothing is written and
// the error says why.
func MigrateLegacy(state, legacy, project string) (Migration, error) {
	notes, state, err := LegacyNotes(legacy)
	m := Migration{Notes: len(notes), State: state}
	if err != nil || state != "" || len(notes) == 0 {
		return m, err
	}
	unlock, notice := LockNotes(state, project)
	m.Notice = notice
	prev, err := ReadNotes(project)
	if err != nil {
		unlock()
		return m, err
	}
	merged := slices.Clone(prev)
	for _, n := range notes {
		if slices.ContainsFunc(merged, func(p string) bool { return strings.EqualFold(clean(p), clean(n)) }) {
			m.Already++
			continue
		}
		merged = append(merged, n)
		m.Moved++
	}
	if m.Moved > 0 {
		checked, err := CheckEdit(prev, merged)
		if err == nil {
			err = WriteNotes(project, checked)
		}
		if err != nil {
			unlock()
			m.Moved, m.Already = 0, 0
			return m, fmt.Errorf("the project's notes cannot take them: %w", err)
		}
	}
	unlock()
	rel := filepath.ToSlash(filepath.Join(filepath.Base(filepath.Dir(filepath.Dir(project))), filepath.Base(filepath.Dir(project)), filepath.Base(project)))
	return m, markLegacy(state, legacy, &m, memory.LegacyMovedMarker, "Sleipnir moved these notes into its own project notes ("+rel+" under its data directory) and no longer reads this file; delete it when you like.")
}

// SkipLegacy marks the old project notes file at legacy skipped, at the person's word: its notes are neither moved nor read any
// more. A file already marked, or one with no notes, is left as it is. state is the state directory of the lock (LockNotes).
func SkipLegacy(state, legacy string) (Migration, error) {
	notes, state, err := LegacyNotes(legacy)
	m := Migration{Notes: len(notes), State: state}
	if err != nil || state != "" || len(notes) == 0 {
		return m, err
	}
	return m, markLegacy(state, legacy, &m, memory.LegacySkippedMarker, "You chose to leave these notes out: Sleipnir no longer reads this file; delete it when you like.")
}

// markLegacy puts marker and the line why at the head of the old project notes file at legacy, keeping the rest of it, atomically
// and under the notes lock (LockNotes, whose lock file is under state, not in the repository); a notice of the lock goes to m. The
// file is refused through a link, as every write of it is.
func markLegacy(state, legacy string, m *Migration, marker, why string) error {
	unlock, notice := LockNotes(state, legacy)
	defer unlock()
	if notice != "" {
		m.Notice = notice
	}
	if err := CheckProjectPath(legacy); err != nil {
		return err
	}
	raw, err := readRegular(legacy)
	if err != nil {
		return err
	}
	if memory.LegacyState(raw) != "" {
		return nil
	}
	fi, err := os.Stat(legacy)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(legacy), ".memory-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.WriteString(marker + "\n" + why + "\n\n" + string(raw)); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmp.Name(), fi.Mode().Perm()); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), legacy)
}

// AdoptNotes moves the notes of the notes file from into the notes file to, both under their locks (LockNotes, kept under the
// state directory state): the notes to does not have yet (ignoring case) are added, and from is removed once to holds every one of
// its notes and from holds nothing else (its header aside). A file from that is not there moves nothing. When to cannot take the
// notes (MaxNotes, MaxBytes), nothing is written or removed and the error says why. moved counts the notes added; notice is
// LockNotes's.
func AdoptNotes(state, from, to string) (moved int, notice string, err error) {
	unlockTo, n1 := LockNotes(state, to)
	defer unlockTo()
	unlockFrom, n2 := LockNotes(state, from)
	defer unlockFrom()
	notice = cmp.Or(n1, n2)
	raw, notes, err := LoadNotes(from)
	if errors.Is(err, fs.ErrNotExist) {
		return 0, notice, nil
	}
	if err != nil {
		return 0, notice, err
	}
	prev, err := ReadNotes(to)
	if err != nil {
		return 0, notice, err
	}
	merged := slices.Clone(prev)
	for _, n := range notes {
		if !slices.ContainsFunc(merged, func(p string) bool { return strings.EqualFold(clean(p), clean(n)) }) {
			merged = append(merged, n)
			moved++
		}
	}
	if moved > 0 {
		checked, err := CheckEdit(prev, merged)
		if err == nil {
			err = WriteNotes(to, checked)
		}
		if err != nil {
			return 0, notice, fmt.Errorf("the notes cannot take them: %w", err)
		}
	}
	if onlyNotes(raw) {
		if err := os.Remove(from); err != nil {
			return moved, notice, err
		}
		_ = os.Remove(filepath.Dir(from)) // the folder of the earlier key, when nothing else is in it
	}
	return moved, notice, nil
}

// onlyNotes reports whether the bytes of a notes file hold nothing but notes, blank lines and the header the tool writes: a file
// with text of its own (a line written by hand) is kept when its notes are moved.
func onlyNotes(raw []byte) bool {
	for _, l := range strings.Split(string(raw), "\n") {
		if l = strings.TrimSpace(l); l != "" && l != header && !strings.HasPrefix(l, "- ") {
			return false
		}
	}
	return true
}
