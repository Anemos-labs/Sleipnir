package kv

import (
	"testing"

	"github.com/anemos-labs/sleipnir/internal/core"
)

// The images of a prompt are counted wherever they are, inside a tool's result too, so that a calibration of the prompt's bytes
// against the provider's tokens can take them out: they have tokens and no bytes.
func TestPromptImageTokensCountsEveryImage(t *testing.T) {
	img := core.Block{Kind: core.BlockImage, MediaType: "image/png", MediaRef: "abc"}
	p := &core.Prompt{
		System: []core.Block{core.Text("system")},
		Messages: []core.Message{
			{Role: core.RoleUser, Blocks: []core.Block{core.Text("look"), img}},
			{Role: core.RoleUser, Blocks: []core.Block{{Kind: core.BlockToolResult, ToolID: "t", Result: []core.Block{core.Text("shot"), img}}}},
		},
	}
	if got := PromptImageTokens(p); got != 2*ImageTokens {
		t.Fatalf("PromptImageTokens = %d, want %d", got, 2*ImageTokens)
	}
	if got := PromptImageTokens(&core.Prompt{Messages: []core.Message{{Role: core.RoleUser, Blocks: []core.Block{core.Text("x")}}}}); got != 0 {
		t.Fatalf("a prompt without images: %d", got)
	}
}
