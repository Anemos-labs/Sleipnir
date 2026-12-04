package checkpoint

// What a shell command does to the project's files. A tool announces each write (Before, After); a command does not, so the store
// looks at the project around it: the files that are new when it ends are recorded as created by the agent that ran it, and the
// recorded files it changed get a new fingerprint. A rewind then removes the first and does not take the second for someone
// else's edit. Only what appears while one of the session's own commands runs is recorded: a file the person or another session
// makes at another time never becomes the rewind's to remove. (One made during the command cannot be told apart from the command's.)
//
// A file the command moved is recorded under both names, with its content, so a rewind puts it back where it was. The contents a
// command overwrites or deletes are not saved: a rewind cannot bring them back. A new file that may hold such content (a copy, an
// archive, a file from elsewhere) is recorded to be kept: a rewind leaves it and names it.

import (
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"time"
)

const (
	// maxListing bounds the entries of a project that is looked at around a command; in a larger one nothing is recorded.
	maxListing = 20_000
	// maxCommandFiles bounds the new files recorded for one command: one that makes more unpacks or generates a tree.
	maxCommandFiles = 2_000
	// clockSlack is how far a file's time may be before the start of the command that wrote it: file systems keep a coarser clock.
	clockSlack = 50 * time.Millisecond
)

// maxMovedBytes bounds the content saved for the files one command moved; those past it are kept where they are. Tests shrink it.
var maxMovedBytes int64 = 256 << 20

// listed is what a listing knows of a file: enough to tell that it was moved, and whether it changed.
type listed struct {
	id          fileID
	size, mtime int64
	mode        uint32
}

// listing is a project at one moment: its regular files and links, and its folders, by key.
type listing struct {
	files map[string]listed
	dirs  map[string]bool
}

// unlisted are the folder names that are not looked into: version control, the harness's own state, dependencies, build output and
// caches. What a command makes there is never removed by a rewind.
var unlisted = map[string]bool{
	".git": true, ".hg": true, ".svn": true, ".jj": true, ".sleipnir": true,
	"node_modules": true, "vendor": true, ".venv": true, "venv": true, "__pycache__": true,
	".cache": true, ".mypy_cache": true, ".pytest_cache": true, ".ruff_cache": true, ".tox": true, ".gradle": true,
	".next": true, ".nuxt": true, ".svelte-kit": true, ".turbo": true, ".parcel-cache": true,
	"target": true, "dist": true, "build": true, "out": true, "obj": true, "coverage": true,
}

// listProject lists the project. ok is false when any folder could not be read (its files would look new once it can be) or there
// are more than maxListing entries.
func (s *Store) listProject() (l listing, ok bool) {
	l = listing{files: map[string]listed{}, dirs: map[string]bool{}}
	state := resolveDir(s.dir)
	err := filepath.WalkDir(s.realRoot, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if p == s.realRoot {
			return nil
		}
		if len(l.files)+len(l.dirs) >= maxListing {
			return fs.ErrInvalid
		}
		rel, err := filepath.Rel(s.realRoot, p)
		if err != nil {
			return err
		}
		key := filepath.ToSlash(rel)
		switch t := d.Type(); {
		case t.IsDir():
			// the folder that holds the sessions' own state, when it lies in the project, is not the project's
			if _, holds := underRoot(p, state); holds || unlisted[d.Name()] {
				return filepath.SkipDir
			}
			l.dirs[key] = true
		case t.IsRegular(), t&fs.ModeSymlink != 0:
			fi, err := d.Info()
			if isMissing(err) {
				return nil // gone since the folder was read
			}
			if err != nil {
				return err
			}
			l.files[key] = listed{id: idOf(fi), size: fi.Size(), mtime: fi.ModTime().UnixNano(), mode: posixMode(fi.Mode())}
		}
		return nil
	})
	return l, err == nil
}

// WatchCommand is called just before agent runs a shell command; the function it returns is called once, when the command has
// ended, and records what the command did in the checkpoint it started in: a command may outlive the turn, and what was made before
// the next message must not look made after it.
func (s *Store) WatchCommand(agent string) (done func()) {
	s.gate.RLock()
	s.mu.Lock()
	var cp *checkpoint
	if n := len(s.cps); n > 0 {
		cp = s.cps[n-1]
	}
	s.mu.Unlock()
	began := time.Now().Add(-clockSlack).UnixNano()
	was, ok := s.listProject()
	intact := s.intact()
	s.gate.RUnlock()
	return func() {
		s.gate.RLock()
		for _, key := range intact {
			if abs, err := s.resolveKey(key); err == nil && s.stale(key, abs) {
				s.after(agent, abs)
			}
		}
		id, made := "", ""
		if ok {
			id, made = s.recordCommand(agent, cp, was, began)
		}
		s.gate.RUnlock()
		s.notifyPath(made, id)
	}
}

// intact lists the recorded files that are still as the agents left them.
func (s *Store) intact() []string {
	s.mu.Lock()
	seen, keys := map[string]bool{}, []string(nil)
	for i := len(s.cps) - 1; i >= 0; i-- {
		for _, r := range s.cps[i].files {
			if !seen[r.Path] {
				seen[r.Path] = true
				if r.Post != nil {
					keys = append(keys, r.Path)
				}
			}
		}
	}
	s.mu.Unlock()
	return slices.DeleteFunc(keys, func(key string) bool {
		abs, err := s.resolveKey(key)
		return err != nil || s.stale(key, abs)
	})
}

// stale reports whether the file at abs is no longer what the newest record of key says the agents left.
func (s *Store) stale(key, abs string) bool {
	fi, err := os.Lstat(abs)
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := len(s.cps) - 1; i >= 0; i-- {
		if r := s.cps[i].index[key]; r != nil {
			return r.Post != nil && changedSince(*r.Post, fi, err)
		}
	}
	return false
}

// recordCommand records in cp, the checkpoint a command of agent started in at began (Unix nanoseconds; nil is the current one), the
// files that are new since the listing was, and those the command moved. It returns the checkpoint and the last path recorded, both ""
// for none. The caller holds the gate.
func (s *Store) recordCommand(agent string, cp *checkpoint, was listing, began int64) (id, last string) {
	now, ok := s.listProject()
	if !ok {
		return "", ""
	}
	var made []string
	for k := range now.files {
		if _, had := was.files[k]; !had {
			made = append(made, k)
		}
	}
	if len(made) == 0 || len(made) > maxCommandFiles {
		return "", ""
	}
	slices.Sort(made)

	s.mu.Lock()
	if cp == nil {
		cp = s.currentLocked()
	}
	since := slices.Clone(s.cps[max(0, slices.Index(s.cps, cp)):])
	known := func(key string) bool { // a tool announced it, so its content is saved
		return slices.ContainsFunc(since, func(c *checkpoint) bool {
			return c.index[key] != nil || s.inflight[c.ID+"\x00"+key] != nil
		})
	}
	var lost []string // what the command moved, changed or removed, and no record holds
	for k, f := range was.files {
		if now.files[k] != f && !known(k) {
			lost = append(lost, k)
		}
	}
	s.mu.Unlock()
	if len(since) == 0 || since[0] != cp {
		return "", "" // a rewind dropped the checkpoint while the command ran
	}
	slices.Sort(lost)
	at := map[fileID]string{}
	for _, k := range lost {
		if f := was.files[k]; f.id != (fileID{}) && now.files[k].id != f.id {
			at[f.id] = k
		}
	}
	from := map[string]string{} // where a new file was before it was moved, unchanged
	for _, k := range made {
		f := now.files[k]
		if old, ok := at[f.id]; ok && was.files[old] == f {
			from[k] = old
			delete(at, f.id)
			lost = slices.DeleteFunc(lost, func(l string) bool { return l == old })
		}
	}

	var recs []*fileRec
	budget := maxMovedBytes
	for _, key := range made {
		abs, err := s.resolveKey(key)
		if err != nil {
			continue
		}
		post, data := s.capture(abs)
		if post.Kind != kFile && post.Kind != kLink {
			continue // gone again, or too large to save before a rewind removes it: a rewind leaves it
		}
		r := &fileRec{Path: key, Pre: state{Kind: kAbsent}, Post: &post}
		if old, moved := from[key]; moved {
			budget -= int64(len(data))
			if o := s.movedRecord(old, post, data); o != nil && budget >= 0 {
				recs = append(recs, o)
			} else {
				r.Keep = "a command moved it here from " + old
			}
		} else {
			r.Keep = whyKeep(now.files[key], was, now, lost, began)
		}
		for i := range key {
			if d := key[:i]; key[i] == '/' && now.dirs[d] && !was.dirs[d] {
				r.NewDirs = append(r.NewDirs, d)
			}
		}
		recs = append(recs, r)
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	for _, r := range recs {
		if known(r.Path) {
			continue
		}
		if agent != "" {
			r.Agents = []string{agent}
		}
		r.At = s.now()
		r.Last = r.At
		cp.add(r)
		last = r.Path
	}
	if last == "" {
		return "", ""
	}
	if s.persistLocked(cp) != nil { // not durable, so not recorded
		for _, r := range recs {
			if cp.index[r.Path] == r {
				cp.remove(r.Path)
			}
		}
		return "", ""
	}
	return cp.ID, last
}

// movedRecord is the record of the old name of a file that a command moved, whose state now is st and content data: a rewind puts it
// back there. Nil when the content cannot be saved.
func (s *Store) movedRecord(old string, st state, data []byte) *fileRec {
	abs, err := s.resolveKey(old)
	if err != nil {
		return nil
	}
	if st.Kind == kFile {
		if st.Blob, err = s.blobs.Put(data); err != nil {
			return nil
		}
	}
	left, _ := s.capture(abs) // nothing, or what took its place
	return &fileRec{Path: old, Pre: st, Post: &left}
}

// whyKeep says why a rewind must not remove the new file f of a command, "" when it may: it may hold content that was there before the
// command (moved in from elsewhere, or what became of one of the lost files) and that nothing else holds.
func whyKeep(f listed, was, now listing, lost []string, began int64) string {
	if f.mtime < began {
		return "it is older than the command that put it there"
	}
	for _, k := range lost {
		if _, still := now.files[k]; !still {
			return "the command that made it also removed " + k + ", whose content it may hold"
		}
		if n := was.files[k].size; n > 0 && n == f.size {
			return "it may be a copy of " + k + " from before the command changed that"
		}
	}
	return ""
}
