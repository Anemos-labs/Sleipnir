package settings

import (
	"net/http"
	"path/filepath"
	"strings"

	"github.com/anemos-labs/sleipnir/internal/acpreg"
	"github.com/anemos-labs/sleipnir/internal/provider"
	"github.com/anemos-labs/sleipnir/internal/session"
	"github.com/anemos-labs/sleipnir/internal/web/wire"
)

// handleRegistry is GET /api/agents/registry: the agents of the public ACP registry and how each would start on this machine, as
// `sleipnir acp list` prints them. Programs are looked for on PATH only, and nothing is installed or started.
func (s *service) handleRegistry(w http.ResponseWriter, r *http.Request) {
	agents, err := acpreg.Load(r.Context(), filepath.Join(filepath.Dir(session.SessionsDir(s.o.Home)), "cache"), false)
	if err != nil {
		reply(w, nil, fail(http.StatusBadGateway, "registry", "the ACP registry could not be read: "+provider.SanitizeText(err.Error(), 200)))
		return
	}
	v := wire.AgentRegistry{Agents: make([]wire.RegistryAgent, 0, len(agents))}
	for _, a := range agents {
		e := wire.RegistryAgent{ID: a.ID, Name: a.Name, Description: a.Description, Version: a.Version, Website: a.Website}
		if l, rerr := acpreg.Resolve(a); rerr != nil {
			e.How, e.Why = "no", provider.SanitizeText(rerr.Error(), 300)
		} else {
			e.How, e.Command = l.How, provider.SanitizeText(strings.TrimSpace(filepath.Base(l.Command)+" "+strings.Join(l.Args, " ")), 300)
		}
		v.Agents = append(v.Agents, e)
	}
	reply(w, v, nil)
}
