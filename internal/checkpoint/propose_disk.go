package checkpoint

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

// ProposeOnDisk is ProposeFrom drawn against what the files a file tool's request names hold on disk now. paths are the files the
// tool resolved and asks about (perm.Request.Paths); cwd resolves a relative path that the request does not name. The change's
// Path is the one resolved file when there is one (absolute), else the path the call names.
func ProposeOnDisk(tool string, input []byte, paths []string, cwd string) (ProposedChange, bool) {
	pc, ok := ProposeFrom(tool, input, func(p string) Current { return currentOf(p, paths, cwd) })
	if !ok {
		return ProposedChange{}, false
	}
	if len(paths) == 1 {
		pc.Path = paths[0]
	}
	return pc, true
}

// currentOf is what the file p of a call holds now. paths are the files the tool resolved and asks about: the only one when there is
// one, else the one that p names (a patch names several, relative to the agent's directory); cwd resolves p when the request names
// none. A file that cannot be told apart among them is said to be unshown.
func currentOf(p string, paths []string, cwd string) Current {
	switch {
	case len(paths) == 1:
		return currentContent(paths[0])
	case len(paths) == 0 && filepath.IsAbs(p):
		return currentContent(filepath.Clean(p))
	case len(paths) == 0:
		return currentContent(filepath.Join(cwd, p))
	}
	clean := filepath.Clean(p)
	var match []string
	for _, abs := range paths {
		if abs == clean || (!filepath.IsAbs(clean) && strings.HasSuffix(abs, string(filepath.Separator)+clean)) {
			match = append(match, abs)
		}
	}
	if len(match) != 1 {
		return Current{Exists: true, Unshown: "it cannot be told apart among the files the request names"}
	}
	return currentContent(match[0])
}

// maxCurrentContent is the largest current file a pending change is drawn against.
const maxCurrentContent = 1 << 20

// readCurrent reads target once, from the descriptor it checks, and no further than one byte past maxCurrentContent: the name may lead
// to another file (a device that never ends) than the one checked.
func readCurrent(target string) ([]byte, error) {
	f, err := os.Open(target)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if fi, err := f.Stat(); err != nil || !fi.Mode().IsRegular() {
		return nil, errors.New("not a regular file")
	}
	return io.ReadAll(io.LimitReader(f, maxCurrentContent+1))
}

// currentContent is what the file at abs holds now, following a link as a write through it does: its text, or why it cannot be
// shown (not a regular file, larger than 1 MiB, not text).
func currentContent(abs string) Current {
	target, err := filepath.EvalSymlinks(abs)
	if err != nil {
		if _, lerr := os.Lstat(abs); lerr == nil {
			return Current{Exists: true, Unshown: "a link whose target cannot be read"}
		}
		return Current{}
	}
	fi, err := os.Stat(target)
	switch {
	case err != nil:
		return Current{Exists: true, Unshown: "it cannot be read"}
	case !fi.Mode().IsRegular():
		return Current{Exists: true, Unshown: "it is not a regular file"}
	case fi.Size() > maxCurrentContent:
		return Current{Exists: true, Unshown: fmt.Sprintf("it is %d bytes, larger than a change is drawn against (%d)", fi.Size(), maxCurrentContent)}
	}
	b, err := readCurrent(target)
	switch {
	case err != nil:
		return Current{Exists: true, Unshown: "it cannot be read"}
	case len(b) > maxCurrentContent:
		return Current{Exists: true, Unshown: "it grew past the size a change is drawn against"}
	case !utf8.Valid(b) || bytes.IndexByte(b, 0) >= 0:
		return Current{Exists: true, Unshown: "it is not text"}
	}
	return Current{Text: string(b), Exists: true}
}
