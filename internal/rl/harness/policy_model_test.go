package harness

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/anemos-labs/sleipnir/internal/rl/env"
)

// The policy's window and output limit are what its endpoint's model list says: with neither, a request asks for 16,000 tokens at most.
func TestThePolicyModelIsReadFromItsEndpoint(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"data":[{"id":"acme/thinker","context_length":1000000,"pricing":{"prompt":"0.0000001","completion":"0.0000004"},"top_provider":{"max_completion_tokens":64000}}]}`))
	}))
	defer srv.Close()
	t.Setenv("ACME_KEY", "k")
	spec := env.RunSpec{Policy: env.PolicySpec{Model: "acme/thinker", BaseURL: srv.URL + "/v1", APIKeyEnv: "ACME_KEY"}}
	_, m, err := (&Harness{CatalogDir: t.TempDir()}).policy(spec)
	if err != nil {
		t.Fatal(err)
	}
	if m.ContextTokens != 1_000_000 || m.MaxOutput != 64_000 || m.WindowGuessed {
		t.Errorf("the policy's model: %+v", m)
	}
}
