package settings

import (
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/anemos-labs/sleipnir/internal/config"
	"github.com/anemos-labs/sleipnir/internal/web/wire"
)

func boolPtr(b bool) *bool { return &b }
func intPtr(i int) *int    { return &i }

// The image-retention route keeps the knobs in the user's configuration: what the next start reads, and whether the running
// session carries them already. A field left out is not changed; a count outside -1..20, an empty request and a session that is
// not there are refused.
func TestTheImageKnobsAreKeptAndShown(t *testing.T) {
	e := newEnv(t, nil)
	// GET /api/models carries the current values.
	var mv struct {
		Images wire.ImagesView `json:"images"`
	}
	e.ok(http.MethodGet, "/api/models", nil, nil, &mv)
	if mv.Images.Attached != 0 || !mv.Images.Describe {
		t.Errorf("the view starts at the defaults: %+v", mv.Images)
	}
	// Saving both knobs writes the file and answers with what the next start reads.
	var r wire.ImagesReply
	e.ok(http.MethodPost, "/api/sessions/t1/image-settings", wire.ImagesRequest{Attached: intPtr(4), Describe: boolPtr(false)}, nil, &r)
	if !r.OK || r.Attached != 4 || r.Describe {
		t.Fatalf("the reply is %+v", r)
	}
	cfgPath := filepath.Join(e.home, ".sleipnir", "config.json")
	cfg, _, err := config.Load(config.LoadOpts{Home: e.home, UntrustedProject: true})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Cache.AttachedImages != 4 || cfg.Cache.DescribeImages == nil || *cfg.Cache.DescribeImages {
		t.Errorf("the file holds %+v, want attached 4 and describe false", cfg.Cache)
	}
	if _, err := os.Stat(cfgPath); err != nil {
		t.Errorf("the configuration file is not where the reply says it is: %v", err)
	}
	// A field left out is not changed: saving the count alone keeps describe false.
	e.ok(http.MethodPost, "/api/sessions/t1/image-settings", wire.ImagesRequest{Attached: intPtr(2)}, nil, &r)
	if r.Attached != 2 || r.Describe {
		t.Errorf("saving the count alone changed describe: %+v", r)
	}
	cfg, _, _ = config.Load(config.LoadOpts{Home: e.home, UntrustedProject: true})
	if cfg.Cache.AttachedImages != 2 || cfg.Cache.DescribeImages == nil || *cfg.Cache.DescribeImages {
		t.Errorf("the file holds %+v, want attached 2 and describe false", cfg.Cache)
	}
	// A count outside -1..20 is refused, and so is an empty request.
	if rec := e.do(http.MethodPost, "/api/sessions/t1/image-settings", wire.ImagesRequest{Attached: intPtr(21)}, nil); rec.Code != http.StatusBadRequest {
		t.Errorf("attached 21: %d %s", rec.Code, rec.Body)
	}
	if rec := e.do(http.MethodPost, "/api/sessions/t1/image-settings", wire.ImagesRequest{}, nil); rec.Code != http.StatusBadRequest {
		t.Errorf("an empty request: %d %s", rec.Code, rec.Body)
	}
	// A session that is not there is refused before anything is written.
	if rec := e.do(http.MethodPost, "/api/sessions/nope/image-settings", wire.ImagesRequest{Attached: intPtr(2)}, nil); rec.Code != http.StatusNotFound {
		t.Errorf("a session that is not there: %d %s", rec.Code, rec.Body)
	}
	// The reply names the configuration path as the page shows it.
	if r.File == "" || r.File != e.svc.display(cfgPath) {
		t.Errorf("the reply names %q, want the configuration path as the page shows it", r.File)
	}
}
