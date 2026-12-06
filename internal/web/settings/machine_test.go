package settings

import (
	"net/http"
	"os"
	"runtime"
	"strings"
	"testing"

	"github.com/anemos-labs/sleipnir/internal/config"
	"github.com/anemos-labs/sleipnir/internal/web/wire"
)

// The machine card: the machine and what the agents are told of it, the resources settings with their automatic values, and a save
// that writes them to the user's configuration (0 gives the automatic value back), refuses what it does not know, and names a layer
// above the user's file that still wins.
func TestMachineSettingsAreShownAndSaved(t *testing.T) {
	e := memEnv(t)
	var v wire.MachineView
	e.ok(http.MethodGet, "/api/machine", nil, nil, &v)
	if v.Facts.OS == "" || v.Facts.Threads < 1 || v.Resources.MemoryLimit != "on" || v.Resources.Priority != "low" || v.Share.CPUs < 1 ||
		!strings.Contains(v.Context, "The machine: ") || v.File == "" {
		t.Fatalf("view = %+v", v)
	}
	four, two, on := 4, 2, "Off"
	var r wire.MachineSaved
	e.ok(http.MethodPost, "/api/machine", wire.MachineSave{CPUs: &four, HeavySlots: &two, MemoryLimit: &on}, nil, &r)
	if !r.OK || r.Over != "" || r.View.Resources.CPUs != 4 || r.View.Resources.HeavySlots != 2 || r.View.Resources.MemoryLimit != "off" {
		t.Fatalf("saved = %+v", r)
	}
	total := runtime.NumCPU() // the cores the budget sees (machine.cpuCount): fewer under a GOMAXPROCS a runtime set from a CPU limit
	if os.Getenv("GOMAXPROCS") == "" {
		total = min(total, runtime.GOMAXPROCS(0))
	}
	cpus := min(4, total) // a machine of fewer cores (a CI runner of 3) gives the commands what it has
	if slots := min(2, cpus); r.View.Share.CPUs != cpus || r.View.Share.Slots != slots || r.View.Share.Jobs != max(1, cpus/slots) ||
		r.View.Share.Ceiling != 0 || r.View.Sources["resources.cpus"] != r.View.File {
		t.Errorf("the share after the save: %+v, sources %v", r.View.Share, r.View.Sources)
	}
	cfg, _, _ := config.Load(config.LoadOpts{Home: e.home, Cwd: e.home, UntrustedProject: true})
	if cfg.Resources.CPUs != 4 || cfg.Resources.MemoryLimit != "off" {
		t.Errorf("the configuration holds %+v", cfg.Resources)
	}
	zero := 0
	e.ok(http.MethodPost, "/api/machine", wire.MachineSave{CPUs: &zero}, nil, &r)
	if cfg, _, _ = config.Load(config.LoadOpts{Home: e.home, Cwd: e.home, UntrustedProject: true}); cfg.Resources.CPUs != 0 || cfg.Resources.HeavySlots != 2 {
		t.Errorf("0 gives the automatic value back and leaves the rest: %+v", cfg.Resources)
	}
	bad, word := -1, "turbo"
	for _, body := range []wire.MachineSave{{CPUs: &bad}, {Priority: &word}, {}} {
		if rec := e.do(http.MethodPost, "/api/machine", body, nil); rec.Code != http.StatusBadRequest {
			t.Errorf("%+v: %d", body, rec.Code)
		}
	}
	t.Setenv("SLEIPNIR_RESOURCES_HEAVY_SLOTS", "3")
	e.ok(http.MethodPost, "/api/machine", wire.MachineSave{HeavySlots: &two}, nil, &r)
	if r.View.Resources.HeavySlots != 3 || !strings.Contains(r.Over, "SLEIPNIR_RESOURCES_HEAVY_SLOTS") {
		t.Errorf("a variable above the file: %+v", r)
	}
}
