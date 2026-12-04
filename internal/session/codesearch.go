package session

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/anemos-labs/sleipnir/internal/codeindex"
	"github.com/anemos-labs/sleipnir/internal/lore"
)

// codeSearch is the session's search of code (the memory tool's search with scope code): one codeindex.Index, made on the first
// search, with the embedder and reranker of the memory's search by meaning when memory.semantic gives it them, by keyword
// otherwise. Its vectors are kept per project and embeddings model under <state>/cache/codeindex, so the worktrees of the project
// and later sessions share them.
type codeSearch struct {
	once sync.Once
	x    *codeindex.Index
}

// CodeIndexPath is the vector file of the code search of the project at root for the embeddings model ref:
// <state>/cache/codeindex/<lore.Key(root)>/<model>-<hash>.vec. It is "" without a project or a model.
func CodeIndexPath(home, root, ref string) string {
	if root == "" || ref == "" {
		return ""
	}
	return codeIndexPath(home, lore.Key(root), ref)
}

// codeIndexPath is CodeIndexPath for the project key key.
func codeIndexPath(home, key, ref string) string {
	sum := sha256.Sum256([]byte(ref))
	name := strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '.' {
			return r
		}
		return '_'
	}, ref)
	if len(name) > 64 {
		name = name[:64]
	}
	return filepath.Join(StateRoot(home), "cache", "codeindex", key, name+"-"+hex.EncodeToString(sum[:])[:8]+".vec")
}

// adoptEarlierIndex moves the vector file earlier versions kept for the project at root under the key of its path as typed
// (lore.TypedKey) to file, its place under the resolved path's key, when file is not there yet: the vectors were paid for once.
func adoptEarlierIndex(home, root, ref, file string) {
	if lore.TypedKey(root) == lore.Key(root) {
		return
	}
	earlier := codeIndexPath(home, lore.TypedKey(root), ref)
	if _, err := os.Stat(file); !errors.Is(err, fs.ErrNotExist) {
		return
	}
	if _, err := os.Stat(earlier); err != nil || os.MkdirAll(filepath.Dir(file), 0o700) != nil {
		return
	}
	if os.Rename(earlier, file) == nil {
		_ = os.Remove(filepath.Dir(earlier)) // the folder of the earlier key, when nothing else is in it
	}
}

// searchCode answers a search of the code of the tree at root, building the index on the first call.
func (s *Session) searchCode(ctx context.Context, root, query string) (string, error) {
	s.code.once.Do(func() {
		o := codeindex.Options{}
		if m := s.semantic; m != nil && m.emb != nil {
			o.Emb, o.Model = m.emb, m.embRef
			o.File = CodeIndexPath(s.opts.Home, s.opts.Root, m.embRef)
			adoptEarlierIndex(s.opts.Home, s.opts.Root, m.embRef, o.File)
		}
		if m := s.semantic; m != nil {
			o.RR = m.reranker()
		}
		s.code.x = codeindex.New(o)
	})
	res, err := s.code.x.Search(ctx, root, query, 8)
	if err != nil {
		return "", err
	}
	return res.Text(), nil
}
