package main

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/anemos-labs/sleipnir/internal/plugin"
	"github.com/anemos-labs/sleipnir/internal/web"
	"github.com/anemos-labs/sleipnir/internal/web/plugweb"
	"github.com/anemos-labs/sleipnir/internal/web/seam"
)

// plugwebBySrv is the web parts service of each server, for its shutdown.
var plugwebBySrv sync.Map

// init links the plugins' web parts (internal/web/plugweb) into `sleipnir web`: the parts of the installed plugins that are on in a
// live tab, and those an agent loads through the sleipnir tool's ui action.
func init() {
	webRoutePackages = append(webRoutePackages, webRoutePackage{name: "plugweb", order: 65,
		register: func(srv *web.Server, h seam.Host, _ webRouteEnv) {
			o, ctx := plugweb.Options{Publish: h.Publish}, context.Background()
			hi, ok := h.(*webHostImpl)
			if ok {
				o.Sources, ctx = hi.webPartSources, hi.ctx
			}
			svc := plugweb.New(o)
			if ok {
				hi.plugweb = svc
			}
			svc.Register(srv)
			svc.Start(ctx)
			plugwebBySrv.Store(srv, svc)
		},
		shutdown: func(_ context.Context, srv *web.Server) {
			if v, ok := plugwebBySrv.LoadAndDelete(srv); ok {
				v.(*plugweb.Service).Stop()
			}
		},
	})
}

// webPartSources are the installed plugins with a web part that are on in a live tab's session, each once.
func (h *webHostImpl) webPartSources() []plugweb.Source {
	var out []plugweb.Source
	seen := map[string]bool{}
	for _, t := range h.tabList() {
		s := t.session()
		if s == nil {
			continue
		}
		for _, st := range s.Plugins().List() {
			if st.State != plugin.StateOn || !st.External || st.Web == nil || seen[st.ID] {
				continue
			}
			seen[st.ID] = true
			out = append(out, plugweb.Source{ID: st.ID, Dir: st.Dir})
		}
	}
	return out
}

// webPartSettle is how long a loaded part runs before it is looked at, and webPartWait how long a look waits for an open page.
const (
	webPartSettle = 800 * time.Millisecond
	webPartWait   = 3 * time.Second
)

// errNoWebParts is the answer of a server built without the web parts.
var errNoWebParts = errors.New("this server shows no plugin web parts")

// WebPartLoad shows the part of the plugin in dir and, once it ran for a moment, says what it did on an open page.
func (h webHarnessHost) WebPartLoad(ctx context.Context, dir string) (string, error) {
	svc := h.t.h.plugweb
	if svc == nil {
		return "", errNoWebParts
	}
	p, err := svc.Load(dir)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	fmt.Fprintf(&b, "loaded %s: the open pages show it in the %s slot now, and each change of its files (plugin.json, web/) is swapped in place within a second, without a reload. ", p.ID, p.Slot)
	b.WriteString("ui op inspect with its id looks again; ui op unload takes it back. Install it (plugins op install, then enable) to keep it after this server stops.\n")
	select {
	case <-ctx.Done():
		return b.String(), nil
	case <-time.After(webPartSettle):
	}
	look, err := svc.Inspect(ctx, p.ID, webPartWait)
	if err != nil {
		return b.String() + err.Error(), nil
	}
	return b.String() + look, nil
}

// WebPartInspect says what the part id drew on an open page and what it logged.
func (h webHarnessHost) WebPartInspect(ctx context.Context, id string) (string, error) {
	if h.t.h.plugweb == nil {
		return "", errNoWebParts
	}
	return h.t.h.plugweb.Inspect(ctx, id, webPartWait)
}

// WebPartUnload takes back a loaded part.
func (h webHarnessHost) WebPartUnload(id string) (string, error) {
	if h.t.h.plugweb == nil {
		return "", errNoWebParts
	}
	if !h.t.h.plugweb.Unload(id) {
		return "", fmt.Errorf("no web part %q was loaded (ui op list names those shown)", id)
	}
	return "took " + id + " off the page (an installed plugin of that id that is on shows again).", nil
}

// WebPartList lists the parts the page shows.
func (h webHarnessHost) WebPartList() string {
	if h.t.h.plugweb == nil {
		return errNoWebParts.Error()
	}
	return h.t.h.plugweb.List()
}
