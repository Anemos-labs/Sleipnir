package settings

import (
	"net/http"
	"sort"
	"strings"

	"github.com/anemos-labs/sleipnir/internal/config"
	"github.com/anemos-labs/sleipnir/internal/machine"
	"github.com/anemos-labs/sleipnir/internal/session"
	"github.com/anemos-labs/sleipnir/internal/web"
	"github.com/anemos-labs/sleipnir/internal/web/wire"
)

// registerMachine adds the routes of the machine card of Settings › Defaults: what the agents are told about the machine, and the
// resources settings, kept in the user's configuration for the sessions started afterwards.
func (s *service) registerMachine() {
	s.srv.HandleFunc("GET /api/machine", s.handleMachine, web.RouteOpts{})
	s.srv.HandleFunc("POST /api/machine", s.handleMachineSave, web.RouteOpts{MaxBody: 8 << 10})
}

// machineKeys are the resources settings the card edits, by their configuration keys.
var machineKeys = []string{"resources.cpus", "resources.heavy_slots", "resources.memory_reserve_mb", "resources.memory_limit", "resources.priority", "resources.unlimited"}

// handleMachine is GET /api/machine.
func (s *service) handleMachine(w http.ResponseWriter, r *http.Request) {
	v, err := s.machineView()
	if err != nil {
		reply(w, nil, fail(http.StatusUnprocessableEntity, "rejected", "the configuration does not load: see `sleipnir config`"))
		return
	}
	reply(w, v, nil)
}

// machineView is the machine and the resources settings as a new session of the active tab (or, with none, of the server's
// directory) reads them. It asks the system nothing that changes it: the memory ceiling is the planned one.
func (s *service) machineView() (wire.MachineView, error) {
	var tc *tabCtx
	if s.host != nil && s.host.Active() != "" {
		tc, _ = s.tabByID(s.host.Active())
	}
	cfg, rep, err := s.savedLoad(tc)
	if err != nil {
		return wire.MachineView{}, err
	}
	dir := s.o.Home
	if tc != nil && tc.root != "" {
		dir = tc.root
	}
	f := machine.Detect(dir)
	res := cfg.Resources
	v := wire.MachineView{
		Facts: wire.MachineFacts{OS: f.OS, Arch: f.Arch, OSName: f.OSName, CPU: f.CPU, Threads: f.Threads, Memory: f.Memory, GPUs: append([]string{}, f.GPUs...), DiskFree: f.DiskFree},
		Resources: wire.MachineResources{CPUs: res.CPUs, HeavySlots: res.HeavySlots, MemoryReserveMB: res.MemoryReserveMB,
			MemoryLimit: firstNonEmpty(res.MemoryLimit, "on"), Priority: firstNonEmpty(res.Priority, "low"), Unlimited: res.Unlimited},
		Sources: map[string]string{},
		File:    s.display(config.UserConfigPath(s.o.Home)),
	}
	for _, k := range machineKeys {
		if src := sourceOf(rep, k); src != "" {
			if !strings.HasPrefix(src, "env:") {
				src = s.display(src)
			}
			v.Sources[k] = src
		}
	}
	b := machine.New(session.MachineSettings(res), "")
	if b != nil {
		v.Share = wire.MachineShare{CPUs: b.CPUs(), Slots: b.Slots(), Jobs: b.Jobs(), Reserve: b.Reserve()}
		if c, per, ok := b.PlannedMemoryLimits(); ok {
			v.Share.Ceiling, v.Share.PerCommand = c, per
		}
	}
	v.Context = b.Context(f)
	return v, nil
}

// handleMachineSave is POST /api/machine: keep the resources settings given in the user's configuration. A number below 0, an
// unknown word or a body that changes nothing is refused; the answer is the view as a new session now reads it.
func (s *service) handleMachineSave(w http.ResponseWriter, r *http.Request) {
	var req wire.MachineSave
	if !web.DecodeJSON(w, r, &req) {
		return
	}
	patch := map[string]any{}
	num := func(key string, p *int, max int) bool {
		if p == nil {
			return true
		}
		if *p < 0 || *p > max {
			return false
		}
		if *p == 0 {
			patch[key] = nil // the automatic value
		} else {
			patch[key] = *p
		}
		return true
	}
	word := func(key string, p *string, ok ...string) bool {
		if p == nil {
			return true
		}
		v := strings.ToLower(strings.TrimSpace(*p))
		for _, o := range ok {
			if v == o {
				patch[key] = v
				return true
			}
		}
		return false
	}
	if !num("cpus", req.CPUs, 4096) || !num("heavy_slots", req.HeavySlots, 4096) || !num("memory_reserve_mb", req.MemoryReserveMB, 1<<24) ||
		!word("memory_limit", req.MemoryLimit, "on", "off") || !word("priority", req.Priority, "low", "normal") {
		reply(w, nil, fail(http.StatusBadRequest, "bad_request", "cores, builds at once and the reserve are whole numbers (0: automatic); the memory ceiling is on or off; the priority low or normal"))
		return
	}
	if req.Unlimited != nil {
		if *req.Unlimited {
			patch["unlimited"] = true
		} else {
			patch["unlimited"] = nil
		}
	}
	if len(patch) == 0 {
		reply(w, nil, fail(http.StatusBadRequest, "bad_request", "nothing to save"))
		return
	}
	path := config.UserConfigPath(s.o.Home)
	if err := config.Save(path, map[string]any{"resources": patch}); err != nil {
		web.Logf(r, "resources not saved")
		reply(w, nil, fail(http.StatusUnprocessableEntity, "rejected", "your configuration file could not be changed (it does not load: see `sleipnir config`)"))
		return
	}
	web.Logf(r, "resources saved")
	v, err := s.machineView()
	if err != nil {
		reply(w, nil, fail(http.StatusUnprocessableEntity, "rejected", "saved, but the configuration no longer loads: see `sleipnir config`"))
		return
	}
	out := wire.MachineSaved{OK: true, View: v}
	var over []string
	for k := range patch {
		if src := v.Sources["resources."+k]; src != "" && src != v.File {
			over = append(over, "resources."+k+" ("+src+")")
		}
	}
	if len(over) > 0 {
		sort.Strings(over)
		out.Over = "saved, but another layer sets " + strings.Join(over, ", ") + ", and it wins over your file: change or remove it there"
	}
	reply(w, out, nil)
}
