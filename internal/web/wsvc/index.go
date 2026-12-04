package wsvc

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/anemos-labs/sleipnir/internal/checkpoint"
	"github.com/anemos-labs/sleipnir/internal/session"
	"github.com/anemos-labs/sleipnir/internal/web"
	"github.com/anemos-labs/sleipnir/internal/web/seam"
	"github.com/anemos-labs/sleipnir/internal/web/wire"
)

// handleIndex answers GET /api/sessions/{id}/ws/index: the checkpoints with their change
// sets, the tree at the live edge, the latest restore, the reverts and the reviewed marks.
// The ETag is the index's version; a request with the same If-None-Match gets 304.
func (s *service) handleIndex(w http.ResponseWriter, r *http.Request) {
	acc, sess, ok := s.tabOf(w, r)
	if !ok {
		return
	}
	release, err := s.acquire(r.Context())
	if err != nil {
		return
	}
	defer release()
	idx := s.buildIndex(r.Context(), acc, sess)
	etag := `"` + idx.Version + `"`
	w.Header().Set("ETag", etag)
	if m := r.Header.Get("If-None-Match"); m != "" && strings.Contains(m, etag) {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	_ = web.WriteJSON(w, http.StatusOK, idx)
}

// clock formats a checkpoint's time of day as the page shows it.
func clock(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.Local().Format("15:04:05")
}

// buildIndex assembles the index of a tab's session.
func (s *service) buildIndex(ctx context.Context, acc seam.SessionAccess, sess *session.Session) wire.WsIndex {
	store := sess.Ckpt
	root := sess.Root()
	list := store.List()

	idx := wire.WsIndex{Root: root, Base: wire.WsBase{ID: "base", Label: "before the session"}, Cps: []wire.WsCheckpoint{}, Tree: []wire.WsFile{}}
	if len(list) > 0 {
		idx.Base.Time = clock(list[0].Time)
	}

	touched := map[string]bool{}
	for _, info := range list {
		cp := wire.WsCheckpoint{ID: uiID(info.ID), Time: clock(info.Time), At: info.Time.UnixMilli(), Label: info.Label,
			Skipped: len(info.Files) == 0, Files: info.Files, Agents: info.Agents, Added: info.Added,
			Removed: info.Removed, NFiles: len(info.Files), Unsaved: info.Unsaved, Changes: []wire.WsChange{}}
		for _, f := range info.Files {
			touched[f] = true
		}
		if len(info.Files) > 0 {
			changes, _ := store.Changes(info.ID)
			for _, c := range changes {
				cp.Changes = append(cp.Changes, wire.WsChange{Path: c.Path, Status: c.Status, Added: c.Added, Removed: c.Removed, Agents: nonNil(c.Agents), Binary: c.Binary})
			}
		}
		idx.Cps = append(idx.Cps, cp)
	}
	if rec := s.latestRestore(sess); rec != nil {
		idx.Restore = &wire.WsRestore{To: rec.to, Files: rec.files, At: rec.at, Safety: rec.safety}
		idx.Cps = append(idx.Cps, wire.WsCheckpoint{ID: rec.safety, Time: clock(rec.when), At: rec.when.UnixMilli(),
			Label: "before restoring " + rec.to, Safety: true, Files: rec.files, Agents: []string{},
			NFiles: len(rec.files), Changes: []wire.WsChange{}})
		sort.SliceStable(idx.Cps, func(i, j int) bool { return idx.Cps[i].At < idx.Cps[j].At })
	}
	idx.Reverted = s.revertsOf(sess)
	if m, err := session.LoadMeta(sess.Dir); err == nil && len(m.Reviewed) > 0 {
		idx.Reviewed = m.Reviewed
	}

	// the tree: what exists now and what existed at any checkpoint
	files, _ := listFiles(ctx, root)
	seen := map[string]bool{}
	var all []string
	for _, f := range files {
		if !seen[f] {
			seen[f] = true
			all = append(all, f)
		}
	}
	for f := range touched {
		if !seen[f] && !filepath.IsAbs(filepath.FromSlash(f)) && len(all) < maxTree {
			seen[f] = true
			all = append(all, f)
		}
	}
	sort.Strings(all)
	vsBase := map[string]checkpoint.FileDiff{}
	if len(list) > 0 {
		if diffs, err := store.Diff(list[0].ID); err == nil {
			for _, d := range diffs {
				vsBase[d.Path] = d
			}
		}
	}
	for _, f := range all {
		if hiddenPath(sess, f) {
			continue
		}
		kind, size, exists := s.fileKind(root, f)
		row := wire.WsFile{Path: f, Dir: dirOf(f), Name: path.Base(f), Kind: kind, Status: "-", Size: size, Exists: exists}
		if d, ok := vsBase[f]; ok {
			switch d.Status {
			case checkpoint.DiffAdded:
				row.Status = "A"
			case checkpoint.DiffDeleted:
				row.Status = "D"
			default:
				row.Status = "M"
			}
			row.Add, row.Del = d.Added, d.Removed
			if d.Binary {
				row.Kind = "other"
			}
		}
		if !exists && row.Status == "-" {
			continue // touched once, back to nothing: not part of the project at any point shown
		}
		if a, cp, ok := store.LastWriter(f); ok {
			row.Owner, row.Cp = a, uiID(cp) // a child's merged change is its own write (the tree writes through the checkpoint store)
		}
		c := s.classOf(sess, f)
		row.Protected, row.Ask = c.protected, c.ask
		idx.Tree = append(idx.Tree, row)
	}
	idx.Version = version(idx)
	return idx
}

// version is a short digest of the index's content.
func version(idx wire.WsIndex) string {
	b, _ := json.Marshal(idx)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])[:16]
}

// dirOf is the directory part of a slash path ("" at the top).
func dirOf(p string) string {
	if i := strings.LastIndexByte(p, '/'); i >= 0 {
		return p[:i]
	}
	return ""
}

// nonNil gives an empty slice for nil, so the JSON is [] and not null.
func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}
