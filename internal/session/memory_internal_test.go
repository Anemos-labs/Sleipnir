package session

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/anemos-labs/sleipnir/internal/cost"
	"github.com/anemos-labs/sleipnir/internal/provider/gateway"
)

// The provider mode takes a catalogue's reranker and the embeddings model of its family; a catalogue without them gives none.
func TestPickRetrievers(t *testing.T) {
	e := func(id, modality string) gateway.Entry {
		return gateway.Entry{Model: cost.Model{ID: id}, Modality: modality}
	}
	es := []gateway.Entry{
		e("acme/chat", "text->text"),
		e("tencent/wemm-embedding-2b", "text+image->embeddings"),
		e("qwen/qwen3-vl-reranker-8b", "text+image+video->rerank"),
		e("qwen/qwen3-vl-embedding-8b", "text+image->embeddings"),
	}
	if emb, rr := pickRetrievers(es); emb != "qwen/qwen3-vl-embedding-8b" || rr != "qwen/qwen3-vl-reranker-8b" {
		t.Errorf("got %q %q", emb, rr)
	}
	if emb, rr := pickRetrievers(es[:2]); emb != "tencent/wemm-embedding-2b" || rr != "" {
		t.Errorf("no reranker: %q %q", emb, rr)
	}
	if emb, rr := pickRetrievers(es[:1]); emb != "" || rr != "" {
		t.Errorf("a chat catalogue: %q %q", emb, rr)
	}
}

// The notes of a project live under the state directory, keyed by its root; a session's in its directory.
func TestNotesPaths(t *testing.T) {
	state := t.TempDir()
	t.Setenv("SLEIPNIR_HOME", state)
	root := filepath.Join(t.TempDir(), "repo")
	if p := ProjectNotesPath(t.TempDir(), root); !strings.HasPrefix(p, filepath.Join(state, "projects", "repo-")) || filepath.Base(p) != NotesFile {
		t.Errorf("project notes: %q", p)
	}
	if ProjectNotesPath(t.TempDir(), "") != "" || SessionNotesPath("") != "" {
		t.Error("no project or no session directory is no file")
	}
	dir := filepath.Join(state, "sessions", "s1")
	if p := SessionNotesPath(dir); p != filepath.Join(dir, NotesFile) {
		t.Errorf("session notes: %q", p)
	}
}
