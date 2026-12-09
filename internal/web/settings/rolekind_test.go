package settings

import (
	"testing"

	"github.com/anemos-labs/sleipnir/internal/catalog"
	"github.com/anemos-labs/sleipnir/internal/cost"
	"github.com/anemos-labs/sleipnir/internal/provider/gateway"
	"github.com/anemos-labs/sleipnir/internal/session"
)

// The embedder, reranker and vision roles refuse a model the catalogue shows to be another kind; the other roles, a model the
// catalogue does not list, and one it lists without saying what it is, are not refused.
func TestRoleRefusesAModelOfAnotherKind(t *testing.T) {
	entry := func(ref, id, modality string) catalog.Entry {
		return catalog.Entry{Ref: ref, Entry: gateway.Entry{Model: cost.Model{ID: id}, Modality: modality}}
	}
	entries := []catalog.Entry{
		entry("p/chat", "chat", "text->text"),
		entry("p/eyes", "eyes", "text+image->text"),
		entry("p/embed", "embed", "text->embeddings"),
		entry("p/bge-reranker", "bge-reranker", ""),
		entry("p/retrieval-v1", "retrieval-v1", ""), // an embedding endpoint whose catalogue says nothing of what it is
		entry("p/text-only", "text-only", "text->text"),
	}
	for _, tc := range []struct {
		role, ref string
		refused   bool
	}{
		{session.EmbedderRole, "p/embed", false},
		{session.EmbedderRole, "p/chat", true},
		{session.RerankerRole, "p/bge-reranker", false},
		{session.RerankerRole, "p/embed", true},
		{session.VisionRole, "p/eyes", false},
		{session.VisionRole, "p/chat", true},
		{session.VisionRole, "p/embed", true},
		{session.EmbedderRole, "q/unlisted", false},
		{session.EmbedderRole, "p/retrieval-v1", false}, // no modality and no telling id: nothing says it cannot embed
		{session.RerankerRole, "p/retrieval-v1", false},
		{session.EmbedderRole, "p/text-only", true},    // an explicit text->text model still cannot embed
		{session.EmbedderRole, "p/bge-reranker", true}, // its id names another kind
		{session.VisionRole, "p/bge-reranker", true},
		{session.JudgeRole, "p/embed", false},
		{session.CompactorRole, "p/chat", false},
	} {
		if got := RoleRefuses(tc.role, entries, tc.ref); (got != "") != tc.refused {
			t.Errorf("%s on %s: refused %q, want refused %v", tc.role, tc.ref, got, tc.refused)
		}
		if KindedRole(tc.role) != (tc.role == session.EmbedderRole || tc.role == session.RerankerRole || tc.role == session.VisionRole) {
			t.Errorf("KindedRole(%s) = %v", tc.role, KindedRole(tc.role))
		}
	}
	// the resolved spelling counts as well as the given one
	if got := RoleRefuses(session.EmbedderRole, entries, "embed-alias", "p/embed"); got != "" {
		t.Errorf("a resolved embedder was refused: %q", got)
	}
}
