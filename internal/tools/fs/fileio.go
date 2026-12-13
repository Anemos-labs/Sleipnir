package fs

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	iofs "io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"

	"github.com/anemos-labs/sleipnir/internal/perm"
	"github.com/anemos-labs/sleipnir/internal/tools"
)

var utf8BOM = []byte{0xEF, 0xBB, 0xBF}

// splitBOM separates a UTF-8 byte order mark from the content. Tools edit the
// body and put the mark back, so a BOM never shows up as a stray character in
// old_string matching and is never lost on write.
func splitBOM(b []byte) (bom, body []byte) {
	if bytes.HasPrefix(b, utf8BOM) {
		return b[:3], b[3:]
	}
	return nil, b
}

// eolCounts counts CRLF and bare-LF line endings.
func eolCounts(s string) (crlf, lf int) {
	for i := 0; ; {
		j := strings.IndexByte(s[i:], '\n')
		if j < 0 {
			return
		}
		j += i
		if j > 0 && s[j-1] == '\r' {
			crlf++
		} else {
			lf++
		}
		i = j + 1
	}
}

// dominantEOL is the line ending new text should use to blend into s.
func dominantEOL(s string) string {
	crlf, lf := eolCounts(s)
	if crlf > lf {
		return "\r\n"
	}
	return "\n"
}

// readFile reads a regular file of at most max bytes. On failure it returns a
// ready-to-send error result.
func (k *call) readFile(path, disp string, max int64) ([]byte, iofs.FileInfo, *tools.Result) {
	fi, err := os.Stat(path)
	if err != nil {
		return nil, nil, k.statFailure(path, disp, err)
	}
	if fi.IsDir() {
		return nil, nil, k.fail("%s is a directory, not a file; use ls to list it", disp)
	}
	if !fi.Mode().IsRegular() {
		return nil, nil, k.fail("%s is not a regular file (%s)", disp, fileKind(fi.Mode()))
	}
	if fi.Size() > max {
		return nil, nil, k.fail("%s is %s, larger than the %s limit for this tool; use grep or the shell for a file this size", disp, humanBytes(fi.Size()), humanBytes(max))
	}
	f, ofi, err := openRegularFlags(path, noFollow) // resolved and authorized: a link here now was swapped in since
	if err != nil {
		if errors.Is(err, errNotRegular) { // replaced by something else since the Stat above
			return nil, nil, k.fail("%s is not a regular file (%s)", disp, fileKind(ofi.Mode()))
		}
		return nil, nil, k.statFailure(path, disp, err)
	}
	defer f.Close()
	// The size can grow between stat and read; never buffer more than max.
	data, err := io.ReadAll(io.LimitReader(f, max+1))
	if err != nil {
		return nil, nil, k.fail("cannot read %s: %s", disp, osReason(err))
	}
	if int64(len(data)) > max {
		return nil, nil, k.fail("%s is larger than the %s limit for this tool", disp, humanBytes(max))
	}
	return data, fi, nil
}

var errNotRegular = errors.New("not a regular file")

// openRegular opens path for reading and checks on the descriptor, not on the
// name, that it is a regular file. The tools stat a path before they open it, but
// the model has a shell: between the two, a path can become a FIFO, and os.Open
// on a FIFO with no writer waits until one shows up, for ever, with nothing able
// to cancel it. Opening with noWait fails at once instead, and a file that is
// not regular is closed unread (the FileInfo says what it was).
func openRegular(path string) (*os.File, iofs.FileInfo, error) { return openRegularFlags(path, 0) }

// openRegularFlags is openRegular with further open flags (noFollow).
func openRegularFlags(path string, flags int) (*os.File, iofs.FileInfo, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|noWait|flags, 0)
	if err != nil {
		return nil, nil, err
	}
	fi, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, nil, err
	}
	if !fi.Mode().IsRegular() {
		f.Close()
		return nil, fi, errNotRegular
	}
	return f, fi, nil
}

func fileKind(m iofs.FileMode) string {
	switch {
	case m&iofs.ModeNamedPipe != 0:
		return "named pipe"
	case m&iofs.ModeSocket != 0:
		return "socket"
	case m&iofs.ModeDevice != 0:
		return "device"
	}
	return m.String()
}

func (k *call) statFailure(path, disp string, err error) *tools.Result {
	switch {
	case errors.Is(err, iofs.ErrNotExist):
		msg := notFoundMessage(path, disp)
		if hasMeta(filepath.Base(disp)) || strings.Contains(disp, "**") {
			msg += " (a path is a literal file or directory, not a pattern; use glob to find files by pattern, or grep's glob parameter to filter what it searches)"
		}
		return k.fail("%s", msg)
	case errors.Is(err, iofs.ErrPermission):
		return k.fail("permission denied reading %s", disp)
	}
	return k.fail("cannot read %s: %s", disp, osReason(err))
}

// notFoundMessage explains a missing file and, when the directory holds
// something similarly named, points at it: a typo or wrong case is by far the
// most common reason a model asks for a file that is not there. When the
// directory is missing as well, it looks for a similarly named one where the
// path first goes wrong (a mangled middle of a path is the other common case).
func notFoundMessage(path, disp string) string {
	dir := filepath.Dir(path)
	entries, err := os.ReadDir(dir)
	if err != nil {
		msg := fmt.Sprintf("file not found: %s (its directory does not exist either)", disp)
		if alt := similarPath(path, disp); alt != "" {
			msg += "; did you mean " + alt + "?"
		}
		return msg
	}
	msg := "file not found: " + disp
	if len(entries) > 5000 {
		return msg
	}
	names := similarNames(entries, filepath.Base(path))
	if len(names) == 0 {
		return msg
	}
	parent := filepath.Dir(disp)
	for i, n := range names {
		names[i] = safeName(filepath.ToSlash(filepath.Join(parent, n)))
	}
	return msg + "; did you mean " + strings.Join(names, ", ") + "?"
}

// similarNames are up to three of the entries whose names are close to base (the same but for case, one slip away, or alike enough), the
// closest first.
func similarNames(entries []os.DirEntry, base string) []string {
	type cand struct {
		name  string
		score float64
	}
	var cands []cand
	for _, e := range entries {
		name := e.Name()
		s := 0.0
		ln, lb := strings.ToLower(name), strings.ToLower(base)
		switch {
		case ln == lb:
			s = 1
		case len(ln) <= 64 && len(lb) <= 64 && osaDistance(ln, lb) <= 1+len(lb)/12:
			s = 0.9
		default:
			s = diceStrings(ln, lb)
		}
		if s >= 0.6 {
			cands = append(cands, cand{name, s})
		}
	}
	sort.Slice(cands, func(i, j int) bool {
		if cands[i].score != cands[j].score {
			return cands[i].score > cands[j].score
		}
		return cands[i].name < cands[j].name
	})
	if len(cands) > 3 {
		cands = cands[:3]
	}
	out := make([]string, len(cands))
	for i, c := range cands {
		out[i] = c.name
	}
	return out
}

// similarPath looks, for a path whose directory is missing, at the nearest directory that exists and at the entry of it that the path's next
// part was most likely meant to be (openaichar for openaichat), and answers with the path spelled as disp is when that file is there, else
// with the directory. "" when nothing is close.
func similarPath(path, disp string) string {
	parts := strings.Split(filepath.ToSlash(filepath.Clean(path)), "/")
	dparts := strings.Split(filepath.ToSlash(filepath.Clean(disp)), "/")
	for i := len(parts) - 1; i >= 1; i-- {
		prefix := filepath.FromSlash(strings.Join(parts[:i], "/"))
		if prefix == "" {
			prefix = string(filepath.Separator)
		}
		entries, err := os.ReadDir(prefix)
		if err != nil {
			continue
		}
		if len(entries) > 5000 {
			return ""
		}
		back := len(parts) - 1 - i // how many parts follow the one that is wrong
		if back >= len(dparts) {
			return ""
		}
		var out []string
		for _, n := range similarNames(entries, parts[i]) {
			full := filepath.Join(append([]string{prefix, n}, parts[i+1:]...)...)
			shown := append([]string(nil), dparts...)
			shown[len(dparts)-1-back] = n
			if _, err := os.Stat(full); err == nil {
				out = append(out, safeName(strings.Join(shown, "/")))
			} else if back > 0 { // the wrong part is a directory: the directory is what to look in
				out = append(out, safeName(strings.Join(shown[:len(dparts)-back], "/"))+"/")
			}
		}
		return strings.Join(out, ", ")
	}
	return ""
}

// unread refuses a change to a file of the project that exists and that this agent has not read, before the person is asked about it: the
// answer is a certain "read it first", and it came after an approval that was given for nothing. Only the project's own files are looked at
// here (a path outside it, which the policy may refuse, is not touched before the policy has been asked).
func (k *call) unread(canon, disp string) *tools.Result {
	if k.env.Files.HasRead(k.env.Agent, canon) {
		return nil
	}
	if _, in := relWithin(k.env.Root, canon); !in {
		return nil
	}
	if fi, err := os.Lstat(canon); err != nil || !fi.Mode().IsRegular() || fi.Size() > maxFileBytes {
		return nil // not there, not a file, or too big to read: the tool says which, as it always did
	}
	if !k.mayPreview(canon, disp) {
		return k.fail("%s. If reading is not possible, save the replacement to a new file instead", tools.NotReadMessage(disp))
	}
	current, err := os.ReadFile(canon)
	if err != nil {
		return k.fail("%s", tools.NotReadMessage(disp))
	}
	return k.refuseWithContent(canon, disp, tools.NotReadMessage(disp), current)
}

// classifier is a permission requester that can say what it would decide without asking anyone.
type classifier interface {
	Classify(perm.Request) perm.Classification
}

// mayPreview reports whether a read of canon would be allowed outright, so that showing the file in a refusal
// discloses nothing a read would not. A requester that cannot answer without asking gets no preview.
func (k *call) mayPreview(canon, disp string) bool {
	switch p := k.env.Perm.(type) {
	case perm.AllowAll:
		return true
	case classifier:
		in, _ := json.Marshal(map[string]string{"path": disp})
		return p.Classify(perm.Request{
			Agent: k.env.Agent, Role: k.env.Role, Tool: "read", Input: in,
			Summary: "read " + disp, Paths: []string{canon}, Risk: perm.RiskLow,
		}).Verdict == perm.Allow
	}
	return false
}

// freshness runs FileState's staleness check for a file whose current bytes are
// current, and rewrites the path in its message to the display spelling.
func (k *call) freshness(path, disp string, current []byte, requireRead bool) *tools.Result {
	if err := k.env.Files.CheckFresh(k.env.Agent, path, current, requireRead); err != nil {
		msg := strings.Replace(err.Error(), path, disp, 1)
		if !k.mayPreview(path, disp) {
			return k.fail("%s. If reading is not possible, save the replacement to a new file instead", msg)
		}
		return k.refuseWithContent(path, disp, msg, current)
	}
	return nil
}

// refuseWithContent refuses a change to a file the agent has not seen as it is now, and shows it the file instead of sending it
// back for a read: the result carries the current content, line-numbered as read shows it, and the file counts as read, so the
// change can be made again at once against what is really there. That saves the request a read would cost and keeps the rule
// (nothing is changed unseen). For binary data that read cannot show, suggest a separate file.
func (k *call) refuseWithContent(canon, disp, msg string, current []byte) *tools.Result {
	if bytes.IndexByte(current, 0) >= 0 {
		if imageTypes[strings.ToLower(filepath.Ext(canon))] && sniffImage(current) != "" {
			return k.fail("%s", msg)
		}
		return k.fail("%s is binary or contains NUL bytes; read cannot show it as text. Save the replacement to a new file instead", disp)
	}
	_, body := splitBOM(current)
	if len(body) == 0 || len(current) > maxShownOnRefusal {
		return k.fail("%s", msg)
	}
	total := countLines(body)
	out := renderLines(body, 1, total, k.outputBudget())
	if out.last < total {
		return k.fail("%s", msg)
	}
	k.env.Files.RecordRead(k.env.Agent, canon, current)
	return k.fail("%s.\nIt now counts as read; its current content follows. Make the change again against it, without reading it first.\n%s", msg, out.text)
}

// maxShownOnRefusal is the largest file whose content a refused change shows (see refuseWithContent).
const maxShownOnRefusal = 48 << 10

// commit runs the guarded write sequence for one file:
// Guard.BeforeWrite -> Snapshotter.Before -> atomic write -> FileState.RecordWrite
// -> Guard.AfterWrite. The caller holds the path lock and has already passed the
// permission and freshness checks; existing is nil when the file is created.
func (k *call) commit(path, disp string, data []byte, existing iofs.FileInfo) *tools.Result {
	if res := k.beforeWrite(path, disp); res != nil {
		return res
	}
	if existing == nil {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return k.fail("cannot create the directory for %s: %s", disp, osReason(err))
		}
	}
	if err := atomicWrite(path, data, existing); err != nil {
		return k.fail("cannot write %s: %s", disp, osReason(err))
	}
	k.afterWrite(path, data)
	return nil
}

// beforeWrite is the veto half of a write: Guard first (a refusal should
// stop the write before anything is recorded), then the checkpoint.
func (k *call) beforeWrite(path, disp string) *tools.Result {
	if err := k.env.Guard.BeforeWrite(k.env.Agent, path); err != nil {
		msg := strings.TrimSpace(err.Error())
		if msg == "" {
			msg = "write to " + disp + " was refused"
		}
		return k.fail("%s", msg)
	}
	if k.env.Snap != nil {
		if err := k.env.Snap.Before(k.env.Agent, path); err != nil {
			return k.fail("cannot checkpoint %s before writing (%s); nothing was written", disp, err)
		}
	}
	return nil
}

// afterWrite updates file-write tracking with the current time and then notifies the write guard.
func (k *call) afterWrite(path string, data []byte) {
	k.env.Files.RecordWrite(k.env.Agent, path, data, k.env.Now())
	k.env.Guard.AfterWrite(k.env.Agent, path)
}

// atomicWrite replaces path with data: write a sibling temp file, fsync it, then
// rename over the target, so a crash or a concurrent reader never sees a
// half-written file. The existing mode and owner are preserved; a new file gets
// 0644 (subject to the umask, because it is created with that mode).
//
// When the atomic route is impossible for permission reasons (read-only
// directory but writable file, single-file bind mount) it falls back to writing
// in place. It never falls back after a write error such as ENOSPC: truncating
// the original then would destroy it.
func atomicWrite(path string, data []byte, existing iofs.FileInfo) (err error) {
	dir := filepath.Dir(path)
	createPerm := iofs.FileMode(0o644)
	if existing != nil {
		createPerm = 0o600
	}
	f, err := createTemp(dir, createPerm)
	if err != nil {
		if existing != nil && errors.Is(err, iofs.ErrPermission) {
			return writeInPlace(path, data)
		}
		return err
	}
	tmp := f.Name()
	closed := false
	renamed := false
	defer func() {
		if !closed {
			f.Close()
		}
		if !renamed {
			os.Remove(tmp)
		}
	}()
	if _, err = f.Write(data); err != nil {
		return err
	}
	if existing != nil {
		copyOwner(f, existing)
		mode := existing.Mode() & (iofs.ModePerm | iofs.ModeSetuid | iofs.ModeSetgid | iofs.ModeSticky)
		if err = f.Chmod(mode); err != nil {
			return err
		}
	}
	if err = f.Sync(); err != nil && !errors.Is(err, syscall.EINVAL) && !errors.Is(err, syscall.ENOTSUP) && !errors.Is(err, syscall.ENOSYS) {
		// A filesystem that cannot fsync (some FUSE and network mounts) is not a
		// reason to refuse the write; any real I/O error still is.
		return err
	}
	err = nil
	closed = true
	if err = f.Close(); err != nil {
		return err
	}
	if err = os.Rename(tmp, path); err != nil {
		if existing != nil && (errors.Is(err, syscall.EBUSY) || errors.Is(err, syscall.EXDEV) || errors.Is(err, iofs.ErrPermission)) {
			return writeInPlace(path, data)
		}
		return err
	}
	renamed = true
	return nil
}

func writeInPlace(path string, data []byte) error {
	// No O_TRUNC in the open: it would already have cut the file before we could
	// check what it is, and on a FIFO or device the open must have no effect at all.
	f, err := os.OpenFile(path, os.O_WRONLY|noWait, 0)
	if err != nil {
		return err
	}
	if fi, err := f.Stat(); err != nil || !fi.Mode().IsRegular() {
		f.Close()
		if err == nil {
			err = errNotRegular
		}
		return err
	}
	if err := f.Truncate(0); err != nil {
		f.Close()
		return err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

func createTemp(dir string, perm iofs.FileMode) (*os.File, error) {
	for i := 0; i < 64; i++ {
		var b [8]byte
		if _, err := rand.Read(b[:]); err != nil {
			return nil, err
		}
		name := filepath.Join(dir, ".sleipnir-"+hex.EncodeToString(b[:])+".tmp")
		f, err := os.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm)
		if err == nil {
			return f, nil
		}
		if !errors.Is(err, iofs.ErrExist) {
			return nil, err
		}
	}
	return nil, errors.New("cannot create a temporary file")
}

// removeFile deletes path (used by apply_patch and its rollback).
func removeFile(path string) error {
	err := os.Remove(path)
	if err != nil && errors.Is(err, iofs.ErrNotExist) {
		return nil
	}
	return err
}
