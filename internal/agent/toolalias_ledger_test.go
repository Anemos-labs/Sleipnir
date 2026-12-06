package agent

import (
	"testing"

	"github.com/anemos-labs/sleipnir/internal/kv"
)

// The ledger of reads lists a read made under another harness's name: the kv package resolves a call's name as dispatch does.
func TestTheReadsLedgerKnowsTheToolAliases(t *testing.T) {
	for name, want := range map[string]string{"read": "read", "Read": "read", "read_file": "read", "ReadFile": "read",
		"WebFetch": "web_fetch", "fetch_url": "web_fetch", "web_fetch": "web_fetch", "mystery": "mystery"} {
		if got := kv.ToolNameOf(name); got != want {
			t.Errorf("%s: %s, want %s", name, got, want)
		}
	}
}
