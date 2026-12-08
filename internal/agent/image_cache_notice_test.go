package agent

import (
	"strings"
	"testing"

	"github.com/anemos-labs/sleipnir/internal/core"
	"github.com/anemos-labs/sleipnir/internal/kv"
)

// The cache miss notice for a stable prefix is honest about what it cannot know: when the prompt carries images the estimate is
// unreliable (a fixed token guess against a provider that bills by dimensions), so it says the cache availability and the estimate
// are unverified instead of blaming the endpoint. A text-only prompt says its prefix is stable. A drifted prefix has its own cause.
func TestCacheMissNoticeIsHonestAboutImages(t *testing.T) {
	withImage := &core.Prompt{Messages: []core.Message{{Role: core.RoleUser, Blocks: []core.Block{
		{Kind: core.BlockImage, MediaType: "image/png", MediaRef: "abc123"},
		core.Text("look at this"),
	}}}}
	textOnly := &core.Prompt{Messages: []core.Message{{Role: core.RoleUser, Blocks: []core.Block{core.Text("hello")}}}}

	if img := kv.PromptImageTokens(withImage); img == 0 {
		t.Fatalf("a prompt with an image carries no image tokens")
	}
	if img := kv.PromptImageTokens(textOnly); img != 0 {
		t.Fatalf("a text-only prompt carries %d image tokens", img)
	}

	why, level := cacheMissWhy(false, kv.PromptImageTokens(withImage))
	if !strings.Contains(why, "prompt contains images") || !strings.Contains(why, "unverified") {
		t.Errorf("the image notice: %q", why)
	}
	if level != "info" {
		t.Errorf("the image notice level: %q, want info (it is not the endpoint's fault)", level)
	}

	why, level = cacheMissWhy(false, kv.PromptImageTokens(textOnly))
	if !strings.Contains(why, "internal prefix is stable") {
		t.Errorf("the text notice: %q", why)
	}
	if strings.Contains(why, "images") {
		t.Errorf("a text-only prompt's notice mentions images: %q", why)
	}
	if level != "info" {
		t.Errorf("the text notice level: %q, want info", level)
	}

	if why, level = cacheMissWhy(true, 0); why != "" || level != "warn" {
		t.Errorf("a drifted prefix gets its own cause, not an ending: %q %q", why, level)
	}
}
