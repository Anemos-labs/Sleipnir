package session

import (
	"context"
	"fmt"
	"path/filepath"
	"sort"
	"strings"

	"github.com/anemos-labs/sleipnir/internal/config"
	"github.com/anemos-labs/sleipnir/internal/cost"
	"github.com/anemos-labs/sleipnir/internal/kv"
	"github.com/anemos-labs/sleipnir/internal/lessons"
	"github.com/anemos-labs/sleipnir/internal/lore"
	"github.com/anemos-labs/sleipnir/internal/plugin"
	"github.com/anemos-labs/sleipnir/internal/provider/gateway"
	"github.com/anemos-labs/sleipnir/internal/tools/memtool"
)

// NotesFile is the name of a notes file of the memory tool: the user's (~/.sleipnir/MEMORY.md), a project's under the state
// directory, and a session's in its directory.
const NotesFile = "MEMORY.md"

// ProjectNotesPath is where the memory tool keeps the notes of the project at root, for the state directory of home:
// <state>/projects/<lore.Key(root)>/MEMORY.md, outside the repository, so a note needs no trust in the project and nothing is
// written into it. The key is of the project's resolved path, so the project opened through a link has the same notes. It is ""
// without a project.
func ProjectNotesPath(home, root string) string {
	if root == "" {
		return ""
	}
	return filepath.Join(StateRoot(home), "projects", lore.Key(root), NotesFile)
}

// EarlierProjectNotesPath is where earlier versions kept the notes of the project at root when a link is on its path: under the
// key of the path as typed (lore.TypedKey). It is "" when that is ProjectNotesPath, and without a project.
func EarlierProjectNotesPath(home, root string) string {
	if root == "" || lore.TypedKey(root) == lore.Key(root) {
		return ""
	}
	return filepath.Join(StateRoot(home), "projects", lore.TypedKey(root), NotesFile)
}

// adoptEarlierProjectNotes moves the project's notes that earlier versions kept under the key of its path as typed into its notes
// under the resolved path's key (memtool.AdoptNotes), at the start of a session that reads them, before they are read: a project
// opened through a link keeps the notes it had. Notes that cannot be moved stay where they are, and the start says so.
func (s *Session) adoptEarlierProjectNotes() {
	from := EarlierProjectNotesPath(s.opts.Home, s.opts.Root)
	if from == "" || s.opts.NoMemory || !s.pluginOn(plugin.MemoryTool) {
		return
	}
	moved, notice, err := memtool.AdoptNotes(s.notesState(), from, ProjectNotesPath(s.opts.Home, s.opts.Root))
	switch {
	case err != nil:
		s.startNotice(fmt.Sprintf("project notes: the notes kept for this project under the path as typed (%s) were not moved, and are not shown: %v", from, err))
	case moved > 0:
		s.startNotice(fmt.Sprintf("project notes: %s saved when the project was opened through a link moved into its notes, which are now kept under its resolved path", notesCount(moved)))
	}
	if notice != "" {
		s.startNotice("project notes: " + notice)
	}
}

// notesState is the state directory that holds the locks of the session's notes files (memtool.LockNotes): "" for a session
// without a home, whose changes are then ordered within this process alone.
func (s *Session) notesState() string {
	if s.opts.Home == "" {
		return ""
	}
	return StateRoot(s.opts.Home)
}

// SessionNotesPath is where the memory tool keeps the notes of the session whose directory is dir ("" for none).
func SessionNotesPath(dir string) string {
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, NotesFile)
}

// semanticMemory is what ranks a session's memory searches by meaning: the embeddings and rerank endpoints the service roles (or,
// with memory.semantic provider, the provider's catalogue) name, and the vectors of the notes embedded so far. Both endpoints
// are nil when memory is searched by keyword.
type semanticMemory struct {
	mode          string
	emb           *lessons.HTTPEmbedder
	rr            *lessons.HTTPReranker
	embRef, rrRef string
	cache         lessons.VecCache
}

// embedder is m's embedder as an interface: nil, not a nil pointer, without one.
func (m *semanticMemory) embedder() lessons.Embedder {
	if m == nil || m.emb == nil {
		return nil
	}
	return m.emb
}

// reranker is m's reranker as an interface: nil without one.
func (m *semanticMemory) reranker() lessons.Reranker {
	if m == nil || m.rr == nil {
		return nil
	}
	return m.rr
}

// buildSemantic chooses the models of the memory's search by meaning (memory.semantic): the embedder and reranker roles, and with
// mode provider, for a role left unset, the embeddings or rerank model the session's provider lists in its catalogue. What the
// provider mode chose, or that it found nothing, is said at the start.
func (s *Session) buildSemantic(ctx context.Context) (*semanticMemory, error) {
	m := &semanticMemory{mode: s.cfg.Memory.SemanticMode()}
	if m.mode == config.SemanticOff {
		return m, nil
	}
	m.embRef, m.rrRef = s.roleRef(EmbedderRole), s.roleRef(RerankerRole)
	if m.mode == config.SemanticProvider && (m.embRef == "" || m.rrRef == "") && s.Provider != nil {
		var picked []string
		if !s.opts.Offline {
			prof := s.Provider.Profile()
			e, r := pickRetrievers(s.catalogue(ctx, prof.BaseURL, s.Model.ID))
			if m.embRef == "" && e != "" {
				m.embRef = prof.Name + "/" + e
				picked = append(picked, "the embedder "+m.embRef)
			}
			if m.rrRef == "" && r != "" {
				m.rrRef = prof.Name + "/" + r
				picked = append(picked, "the reranker "+m.rrRef)
			}
		}
		if len(picked) > 0 {
			s.startNotice("semantic memory (memory.semantic = provider): memory searches use " + strings.Join(picked, " and ") + " from the provider's catalogue; each new note is embedded once, at the provider's price")
		} else if m.embRef == "" {
			s.startNotice("semantic memory (memory.semantic = provider): the provider's catalogue lists no embeddings model; memory is searched by keyword")
		}
	}
	if m.embRef != "" {
		base, key, headers, model, err := s.rawEndpoint(m.embRef)
		if err != nil {
			return nil, fmt.Errorf("embedder model %s: %w", m.embRef, err)
		}
		m.emb = lessons.NewHTTPEmbedder(base, key, model, headers, nil).SetPrice(s.retrieverPrice(ctx, m.embRef, base, model))
	}
	if m.rrRef != "" {
		base, key, headers, model, err := s.rawEndpoint(m.rrRef)
		if err != nil {
			return nil, fmt.Errorf("reranker model %s: %w", m.rrRef, err)
		}
		m.rr = lessons.NewHTTPReranker(base, key, model, headers, nil).SetPrice(s.retrieverPrice(ctx, m.rrRef, base, model))
	}
	return m, nil
}

// retrieverPrice is the known price, in US dollars per million input tokens, of the embeddings or rerank model (ref, served at base
// as model): what its endpoint's catalogue publishes (offline: the copy kept of it), else the public price list's figure. It is 0
// when neither knows it: a guessed price would overcharge, so the tokens of an answer that reports no cost then count nothing.
func (s *Session) retrieverPrice(ctx context.Context, ref, base, model string) float64 {
	var es []gateway.Entry
	switch {
	case !s.opts.Offline:
		es = s.catalogue(ctx, base, model)
	case s.opts.CatalogDir != "":
		es = keptCatalog(s.opts.CatalogDir, base)
	}
	if e, ok := findEntry(es, model); ok && !e.Unpriced && e.Model.Price.InputPerM > 0 {
		return e.Model.Price.InputPerM
	}
	mr, err := ResolveModel(s.cfg, ref)
	if err != nil || localBase(base) {
		return 0
	}
	if pm, ok := fromPriceList(s.priceList(ctx), mr.Provider, cost.Model{ID: model}); ok {
		return pm.Price.InputPerM
	}
	return 0
}

// pickRetrievers chooses, among the models of a provider's catalogue, an embeddings model and a reranker (each "" when it lists
// none): the reranker first in id order, and the embeddings model that shares the longest start of its id with it (one family:
// qwen/qwen3-vl-embedding-8b goes with qwen/qwen3-vl-reranker-8b), else the first in id order.
func pickRetrievers(es []gateway.Entry) (emb, rr string) {
	var embs, rrs []string
	for _, e := range es {
		switch {
		case e.IsReranker():
			rrs = append(rrs, e.Model.ID)
		case e.IsEmbedding():
			embs = append(embs, e.Model.ID)
		}
	}
	sort.Strings(embs)
	sort.Strings(rrs)
	if len(rrs) > 0 {
		rr = rrs[0]
	}
	best := -1
	for _, id := range embs {
		if n := commonPrefix(id, rr); n > best {
			emb, best = id, n
		}
	}
	return emb, rr
}

// commonPrefix is the length in bytes of the start a and b share.
func commonPrefix(a, b string) int {
	n := 0
	for n < len(a) && n < len(b) && a[n] == b[n] {
		n++
	}
	return n
}

// memorySearcher is what the memory tool's search reads besides the notes: the lessons (when the session keeps them), the agents'
// archived turns, and the semantic models; each search's spend is charged to the session.
func (s *Session) memorySearcher(archive *kv.Archive) *memtool.Searcher {
	ms := &memtool.Searcher{After: s.chargeLessons, Code: s.searchCode}
	if archive != nil {
		ms.Archive = archive.Search
	}
	if s.lessons != nil {
		ms.Lessons = s.lessons.store.Load
	}
	if m := s.semantic; m != nil {
		ms.Emb, ms.RR, ms.Cache = m.embedder(), m.reranker(), &m.cache
	}
	return ms
}

// SemanticMemory says how this session searches its memory: the mode of memory.semantic and the embedder and reranker models it
// uses ("" for none: by keyword, or without a second stage).
func (s *Session) SemanticMemory() (mode, embedder, reranker string) {
	if s.semantic == nil {
		return s.cfg.Memory.SemanticMode(), "", ""
	}
	m := s.semantic
	mode = m.mode
	if m.emb != nil {
		embedder = m.embRef
	}
	if m.rr != nil {
		reranker = m.rrRef
	}
	return mode, embedder, reranker
}
