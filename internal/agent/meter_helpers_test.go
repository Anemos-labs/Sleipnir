package agent_test

import (
	"strings"

	"github.com/anemos-labs/sleipnir/internal/agent"
	"github.com/anemos-labs/sleipnir/internal/core"
)

// withoutMeter is a tool message's content without the [meter] footer the last result of a batch carries (meter.go).
func withoutMeter(content string) string {
	text, _, _ := strings.Cut(content, "\n\n[meter] ")
	return text
}

// resultText is a tool result's text without the meter footer.
func resultText(b core.Block) string {
	parts := make([]core.Block, 0, len(b.Result))
	for _, p := range b.Result {
		if !agent.IsMeter(p) {
			parts = append(parts, p)
		}
	}
	b.Result = parts
	return b.PlainText()
}
