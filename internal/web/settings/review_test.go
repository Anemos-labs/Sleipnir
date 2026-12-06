package settings

import (
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/anemos-labs/sleipnir/internal/config"
	"github.com/anemos-labs/sleipnir/internal/web/wire"
)

// The command review card: off until saved on, a save that writes permissions.review to the user's file (a default removed) and
// refuses what it does not know.
func TestCommandReviewIsShownAndSaved(t *testing.T) {
	e := memEnv(t)
	var v wire.ReviewView
	e.ok(http.MethodGet, "/api/review", nil, nil, &v)
	if v.Saved.Level != "off" || v.File == "" {
		t.Fatalf("view = %+v", v)
	}
	var r wire.ReviewSaved
	e.ok(http.MethodPost, "/api/review", wire.CommandReview{Level: "Risky", Model: "heimdallm/openai/gpt-oss-20b", Threshold: 0.7}, nil, &r)
	if !r.OK || r.View.Saved.Level != "risky" || r.View.Saved.Model != "heimdallm/openai/gpt-oss-20b" || r.View.Saved.Threshold != 0.7 || r.View.Saved.Reasoning {
		t.Fatalf("saved = %+v", r)
	}
	cfg, _, _ := config.Load(config.LoadOpts{Home: e.home, Cwd: e.home, UntrustedProject: true})
	if rv := cfg.Permissions.Review; rv.Level != "risky" || rv.Threshold != 0.7 {
		t.Errorf("the configuration holds %+v", rv)
	}
	e.ok(http.MethodPost, "/api/review", wire.CommandReview{Level: "off", Threshold: 0.5}, nil, &r)
	if cfg, _, _ = config.Load(config.LoadOpts{Home: e.home, Cwd: e.home, UntrustedProject: true}); cfg.Permissions.Review != (config.CommandReview{}) {
		t.Errorf("off and the default threshold remove the keys: %+v", cfg.Permissions.Review)
	}
	e.ok(http.MethodPost, "/api/review", wire.CommandReview{Level: "risky", Model: "heimdallm/openai/gpt-oss-20b"}, nil, &r)
	file := filepath.Join(e.home, ".sleipnir", "config.json")
	before, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []wire.CommandReview{{Level: "some"}, {Threshold: 1.5}, {Model: "no-slash"},
		{Level: "risky", Model: "/"}, {Level: "risky", Model: "heimdallm/"}, {Level: "risky", Model: "/gpt-oss-20b"},
		{Level: "risky", Model: "heimdallm/m\u200b"}, {Level: "risky", Model: "heimdallm/m\x1b[2J"}, {Level: "risky", Model: "heimdallm/a b"}} {
		if rec := e.do(http.MethodPost, "/api/review", bad, nil); rec.Code != http.StatusBadRequest {
			t.Errorf("%+v: %d", bad, rec.Code)
		}
	}
	if after, _ := os.ReadFile(file); string(after) != string(before) {
		t.Errorf("a refused save changed the file:\n%s\nthen\n%s", before, after)
	}
}
