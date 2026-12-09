package settings

import (
	"encoding/json"
	"net/http"
	"os"
	"sort"
	"strconv"
	"strings"

	"github.com/anemos-labs/sleipnir/internal/catalog"
	"github.com/anemos-labs/sleipnir/internal/config"
	"github.com/anemos-labs/sleipnir/internal/provider"
	"github.com/anemos-labs/sleipnir/internal/session"
	"github.com/anemos-labs/sleipnir/internal/web"
	"github.com/anemos-labs/sleipnir/internal/web/wire"
)

// serviceRoles are the session's service roles (session.ServiceRole) in the order the Models page lists them, each with the one line
// it shows of the role.
var serviceRoles = []wire.RoleInfo{
	{Name: session.CompactorRole, Desc: "folds an agent's thread when it grows long (default: each agent's own model)"},
	{Name: session.JudgeRole, Desc: "judges a standing goal's evidence after each turn (default: the session's model)"},
	{Name: session.FallbackRole, Desc: "answers when the session's model fails for good (default: none)"},
	{Name: session.EmbedderRole, Desc: "embeds notes and lessons, so a memory search finds them by meaning (default: keywords only)"},
	{Name: session.RerankerRole, Desc: "orders what a memory search found by relevance (default: none)"},
	{Name: session.VisionRole, Desc: "describes pictures for a model that cannot see them (default: none)"},
}

// serviceRoleOrder is the names of serviceRoles, in order.
func serviceRoleOrder() []string {
	out := make([]string, len(serviceRoles))
	for i, r := range serviceRoles {
		out[i] = r.Name
	}
	return out
}

// roleKind is the service role whose list on the Models page a catalogue entry belongs to: an embedding model the embedder's, a
// reranking model the reranker's, a chat model that takes images the vision role's (a plan's model too: its list says nothing of
// images, its text->text is a stand-in, and unknown counts as yes); "" for any other model.
func roleKind(e catalog.Entry) string {
	switch {
	case e.IsEmbedding():
		return session.EmbedderRole
	case e.IsReranker():
		return session.RerankerRole
	case e.IsChat() && (e.TakesImages() || e.Model.Plan):
		return session.VisionRole
	}
	return ""
}

// kindedRoles are the service roles that take only the models of their own kind (roleKind), with what each takes.
var kindedRoles = map[string]string{
	session.EmbedderRole: "an embedding model",
	session.RerankerRole: "a reranking model",
	session.VisionRole:   "a chat model that takes images",
}

// KindedRole reports whether role takes only the models of its own kind: the embedder, the reranker and the vision role.
func KindedRole(role string) bool {
	_, ok := kindedRoles[role]
	return ok
}

// RoleRefuses says why role cannot run on the model ref, "" when it can. The embedder, reranker and vision roles take only the models
// the Models page lists for them (roleKind), so a model entries show to be another kind is refused (otherKind); every other role
// takes any model, and a model entries do not list, or list without saying what it is, is not refused. refs are the spellings of
// the model to look for (the reference as given and as the session resolves it).
func RoleRefuses(role string, entries []catalog.Entry, refs ...string) string {
	want, ok := kindedRoles[role]
	if !ok {
		return ""
	}
	other := ""
	for _, e := range entries {
		for _, ref := range refs {
			if ref == "" || e.Ref != ref {
				continue
			}
			if roleKind(e) == role {
				return ""
			}
			if otherKind(e) {
				other = ref
			}
		}
	}
	if other == "" {
		return ""
	}
	return "the " + role + " role runs on " + want + ", and the catalogue lists " + other + " as another kind"
}

// otherKind reports whether e shows what kind of model it is, so that a kinded role whose list it is not on may refuse it: its
// modality says so, or, in a catalogue that does not say, its id names an embedding or reranking model. An entry with neither is
// listed on the vision role's page only because unknown counts as yes there; that is no evidence that it cannot embed or rerank.
func otherKind(e catalog.Entry) bool {
	if e.Modality != "" {
		return true
	}
	return e.IsEmbedding() || e.IsReranker()
}

// effortLevels are the reasoning efforts a session accepts, "default" first (provider.NormalizeEffort's levels).
var effortLevels = []string{"default", "none", "minimal", "low", "medium", "high", "xhigh", "max"}

// handleModels is GET /api/models: the catalogue (cached 6 h; refresh=1 asks every provider again), with the favourites, the models of
// the service roles of the active tab (or the tab named by tab=) and its model's effort levels. all=1 also lists models that do not chat; the optional
// filters of `sleipnir models` narrow the rows: q (words), tools=1, reasoning=1, fav=1, max_price (output $/M), min_context (128k).
func (s *service) handleModels(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	f := catalog.Filter{
		Words: strings.Fields(q.Get("q")), Tools: q.Get("tools") == "1", Reasoning: q.Get("reasoning") == "1",
		OnlyFavorite: q.Get("fav") == "1", All: q.Get("all") == "1",
	}
	if v := q.Get("max_price"); v != "" {
		p, err := strconv.ParseFloat(v, 64)
		if err != nil || p < 0 {
			web.WriteError(w, fail(http.StatusBadRequest, "bad_request", "max_price is a number of dollars per million output tokens"))
			return
		}
		f.MaxOut = p
	}
	if v := q.Get("min_context"); v != "" {
		n, err := catalog.ParseTokens(v)
		if err != nil {
			web.WriteError(w, fail(http.StatusBadRequest, "bad_request", "min_context is a token count such as 128k"))
			return
		}
		f.MinContext = n
	}
	var tc *tabCtx
	if id := q.Get("tab"); id != "" || (s.host != nil && s.host.Active() != "") {
		if id == "" {
			id = s.host.Active()
		}
		if t, err := s.tabByID(id); err == nil {
			tc = t
		} else if q.Get("tab") != "" {
			web.WriteError(w, err)
			return
		}
	}
	opts := catalog.Options{Home: s.o.Home, Refresh: q.Get("refresh") == "1"}
	if tc != nil {
		opts.Home, opts.Cwd = s.homeOf(tc), tc.cwd
		if tc.info.Config != nil {
			opts.Config = tc.info.Config
		}
	}
	if opts.Refresh {
		s.fetchMu.Lock()
	}
	res := s.fetch(r.Context(), opts)
	if opts.Refresh {
		s.fetchMu.Unlock()
	}
	cfg := opts.Config
	if cfg == nil {
		cfg, _, _ = config.Load(config.LoadOpts{Home: opts.Home, Cwd: opts.Cwd, UntrustedProject: true})
	}
	v := s.modelsView(res, f, cfg, tc)
	v.Saved, v.SaveFile = s.savedModels(tc, v.RoleOrder), s.display(config.UserConfigPath(s.o.Home))
	v.MemorySemantic = s.semanticMode(tc)
	v.Images = s.imagesView(tc)
	reply(w, modelsReply{ModelsView: v, ConfigNote: s.commentsNote()}, nil)
}

// savedLoad reads the configuration a new session of tc (or, with no tab, of the server's directory) would start from, with the
// report of where each value came from.
func (s *service) savedLoad(tc *tabCtx) (*config.Config, *config.Report, error) {
	if tc != nil {
		return config.Load(s.loadOpts(tc))
	}
	return config.Load(config.LoadOpts{Home: s.o.Home, UntrustedProject: true})
}

// savedModels are the default models a new session reads (models.default, then each service role of order), with where each comes
// from; nil when the configuration does not load (the page then shows nothing rather than a guess).
func (s *service) savedModels(tc *tabCtx, order []string) map[string]wire.SavedModel {
	cfg, rep, err := s.savedLoad(tc)
	if err != nil {
		return nil
	}
	out := map[string]wire.SavedModel{}
	for _, role := range append([]string{"default"}, order...) {
		out[role] = s.savedOf(catalog.DefaultOf(cfg, rep, role))
	}
	if d := out["default"]; s.o.Model != "" {
		out["default"] = wire.SavedModel{Key: d.Key, Ref: s.o.Model, From: "--model", Layer: "flag"}
	}
	return out
}

// savedOf is d as the page shows it: a file in the page's form of paths.
func (s *service) savedOf(d catalog.SavedDefault) wire.SavedModel {
	from := d.Source
	if !strings.HasPrefix(from, "env:") {
		from = s.display(from)
	}
	return wire.SavedModel{Key: d.Key, Ref: d.Ref, From: from, Layer: d.Kind}
}

// handleDefault is POST /api/models/default: keep a model as the default of the session (role "" or "default") or of a service role in
// the user's configuration, so that a start of the harness, a restarted session and a new session read it. It answers with the default the next start reads for that role and, when a
// layer above the user's file (a project's file, SLEIPNIR_MODEL) still outranks it, a sentence that says so. Repeating it changes nothing.
func (s *service) handleDefault(w http.ResponseWriter, r *http.Request) {
	var req wire.DefaultRequest
	if !web.DecodeJSON(w, r, &req) {
		return
	}
	req.Ref, req.Role = strings.TrimSpace(req.Ref), strings.TrimSpace(req.Role)
	if _, _, ok := config.SplitModelRef(req.Ref); !ok || len(req.Ref) > 300 || strings.ContainsAny(req.Ref, " \t\n\x00") {
		web.WriteError(w, fail(http.StatusBadRequest, "bad_request", "a model is named provider/model (see the catalogue)"))
		return
	}
	if req.Role == "" {
		req.Role = "default"
	}
	if req.Role != "default" && !session.ServiceRole(req.Role) {
		web.WriteError(w, fail(http.StatusBadRequest, "bad_request", "a role is default or a service role: "+strings.Join(serviceRoleOrder(), ", ")))
		return
	}
	var tc *tabCtx
	if s.host != nil && s.host.Active() != "" {
		tc, _ = s.tabByID(s.host.Active())
	}
	note := s.commentsNote()
	path, err := catalog.SaveDefault(s.o.Home, req.Role, req.Ref)
	if err != nil {
		web.Logf(r, "default model not saved")
		web.WriteError(w, fail(http.StatusUnprocessableEntity, "rejected", "your configuration file could not be changed (it does not load: see `sleipnir config`)"))
		return
	}
	web.Logf(r, "default model of %s saved", req.Role)
	if s.commentsNote() != "" {
		note = "" // nothing was written: the comments are still there
	}
	out := wire.DefaultReply{OK: true, Role: req.Role, File: s.display(path), Note: note}
	if cfg, rep, err := s.savedLoad(tc); err == nil {
		out.Saved = s.savedOf(catalog.DefaultOf(cfg, rep, req.Role))
		switch {
		case out.Saved.Ref != req.Ref:
			out.Over = "saved, but " + firstNonEmpty(out.Saved.From, "another layer") + " sets " + out.Saved.Key + " to " + out.Saved.Ref + ", and it wins over your file: change or remove it there"
		case s.o.Model != "" && s.o.Model != req.Ref && out.Saved.Key == "models.default":
			out.Over = "saved; this server was started with --model " + s.o.Model + ", which its new sessions start on: start it without --model to use your file"
		}
	}
	reply(w, out, nil)
}

// imagesView reads the image-retention knobs of the configuration a new session of tc (or, with no tab, of the server's directory)
// would start from, with the layer each comes from; the zero view when the configuration does not load.
func (s *service) imagesView(tc *tabCtx) wire.ImagesView {
	v := wire.ImagesView{Describe: true}
	cfg, rep, err := s.savedLoad(tc)
	if err != nil || cfg == nil {
		return v
	}
	v.Attached, v.Describe = cfg.Cache.AttachedImages, cfg.Cache.DescribeImages == nil || *cfg.Cache.DescribeImages
	if rep != nil {
		v.AttachedFrom, v.DescribeFrom = s.display(rep.Origins["cache.attached_images"]), s.display(rep.Origins["cache.describe_images"])
	}
	if tc != nil && tc.info.Config != nil {
		d := tc.info.Config.Cache.DescribeImages == nil || *tc.info.Config.Cache.DescribeImages
		if tc.info.Config.Cache.AttachedImages == v.Attached && d == v.Describe {
			v.Applied = "the session runs on these already"
		} else {
			v.Applied = "the session runs on what it started with; a change is kept for the sessions that start after it"
		}
	}
	return v
}

// handleImages is POST /api/sessions/{id}/image-settings: keep the image-retention knobs (cache.attached_images, cache.describe_images) in
// the user's configuration, so that the sessions that start after it read them. A running session's agents hold their image policy
// from the start: the answer says when a change takes. A field left out is not changed. Repeating it changes nothing.
func (s *service) handleImages(w http.ResponseWriter, r *http.Request) {
	var req wire.ImagesRequest
	if !web.DecodeJSON(w, r, &req) {
		return
	}
	if req.Attached != nil && (*req.Attached < -1 || *req.Attached > 20) {
		web.WriteError(w, fail(http.StatusBadRequest, "bad_request", "the number of images a request carries is between -1 (none attached) and 20"))
		return
	}
	tc, err := s.tabOf(r)
	if err != nil {
		web.WriteError(w, err)
		return
	}
	cache := map[string]any{}
	if req.Attached != nil {
		cache["attached_images"] = *req.Attached
	}
	if req.Describe != nil {
		cache["describe_images"] = *req.Describe
	}
	if len(cache) == 0 {
		web.WriteError(w, fail(http.StatusBadRequest, "bad_request", "name a number of images or a description switch"))
		return
	}
	note := s.commentsNote()
	path := config.UserConfigPath(s.o.Home)
	if err := config.Save(path, map[string]any{"cache": cache}); err != nil {
		web.Logf(r, "image settings not saved")
		web.WriteError(w, fail(http.StatusUnprocessableEntity, "rejected", "your configuration file could not be changed (it does not load: see `sleipnir config`)"))
		return
	}
	web.Logf(r, "image settings saved")
	if s.commentsNote() != "" {
		note = "" // nothing was written: the comments are still there
	}
	v := s.imagesView(tc)
	out := wire.ImagesReply{OK: true, File: s.display(path), Attached: v.Attached, Describe: v.Describe, Applied: v.Applied, Note: note}
	// A layer above the user's file (the project's own file, an environment variable) keeps a value the save could not take:
	// say so, or the person reads the saved value as the one in force.
	if req.Attached != nil && v.Attached != *req.Attached && v.AttachedFrom != "" {
		out.Over = "saved, but " + v.AttachedFrom + " sets cache.attached_images to " + strconv.Itoa(v.Attached) + ", and it wins over your file: change or remove it there"
	} else if req.Describe != nil && v.Describe != *req.Describe && v.DescribeFrom != "" {
		out.Over = "saved, but " + v.DescribeFrom + " sets cache.describe_images, and it wins over your file: change or remove it there"
	}
	reply(w, out, nil)
}

// modelsReply is wire.ModelsView with ConfigNote: when the user's configuration file has comments, the sentence that warns that a
// change made from this page (a star) rewrites the file without them.
type modelsReply struct {
	wire.ModelsView
	ConfigNote string `json:"configNote,omitempty"`
}

// commentsNote warns that config.Save does not keep the comments of the user's configuration file, when it has any; "" otherwise.
func (s *service) commentsNote() string {
	path := config.UserConfigPath(s.o.Home)
	b, err := os.ReadFile(path)
	if err != nil || len(b) == 0 || json.Valid(b) {
		return ""
	}
	return s.display(path) + " has comments (or trailing commas); a change made from this page rewrites it as plain JSON, without them"
}

// modelsView builds the page's view of a catalogue read: the rows the filter keeps (favourites first, then by reference), the
// favourites, why some catalogues could not be read, and the service roles, their models and the effort levels of the tab.
func (s *service) modelsView(res catalog.Result, f catalog.Filter, cfg *config.Config, tc *tabCtx) wire.ModelsView {
	fav := catalog.Favorites(cfg)
	v := wire.ModelsView{Models: []wire.ModelRow{}, Favs: []string{}, RoleModels: map[string]string{}, Embedders: []string{}, Rerankers: []string{}, Vision: []string{}, FetchedAt: res.AsOf.UnixMilli()}
	if cfg != nil {
		v.Favs = append(v.Favs, cfg.Models.Favorites...)
	}
	keyless := map[string]bool{}
	for i, e := range res.Entries {
		row := res.Rows[i]
		if s.needsKey(cfg, row.Provider, keyless) {
			continue
		}
		switch roleKind(e) {
		case session.EmbedderRole:
			v.Embedders = append(v.Embedders, row.Ref)
		case session.RerankerRole:
			v.Rerankers = append(v.Rerankers, row.Ref)
		case session.VisionRole:
			v.Vision = append(v.Vision, row.Ref)
		}
		if !f.Keep(e, fav) {
			continue
		}
		v.Models = append(v.Models, wire.ModelRow{
			Ref: row.Ref, Provider: row.Provider, Ctx: row.Context, In: row.In, Out: row.Out, Cached: row.Cached,
			Tools: row.Tools, Reasoning: row.Reasoning, Fav: fav[row.Ref], PriceKnown: row.PriceKnown(), Plan: row.Plan,
		})
	}
	sort.SliceStable(v.Models, func(i, j int) bool {
		a, b := v.Models[i], v.Models[j]
		return catalog.MenuLess(a.Provider, a.Ref, a.Fav, b.Provider, b.Ref, b.Fav)
	})
	for _, l := range [][]string{v.Embedders, v.Rerankers, v.Vision} {
		sort.SliceStable(l, func(i, j int) bool { return catalog.MenuLess("", l[i], false, "", l[j], false) })
	}
	refs := make([]string, 0, len(v.Models))
	for _, m := range v.Models {
		refs = append(refs, m.Ref)
	}
	v.Suggested = session.SuggestedModel(cfg, refs)
	for _, err := range res.Errors {
		v.Errors = append(v.Errors, cleanError(err))
	}
	for _, name := range sortedKeys(keyless) {
		if keyless[name] {
			v.Errors = append(v.Errors, name+": no key, so its models are not offered; add one in Settings › Providers")
		}
	}
	v.Roles, v.RoleOrder = append([]wire.RoleInfo(nil), serviceRoles...), serviceRoleOrder()
	model := ""
	if tc != nil && tc.sess != nil {
		for _, rm := range tc.sess.RoleModels() {
			if strings.HasPrefix(rm.Model, "(") {
				continue // what stands in for a role with no model ("(each agent's own)"): the page's list names that case itself
			}
			v.RoleModels[rm.Role] = rm.Model
		}
		model = tc.sess.ModelRef()
	} else if cfg != nil {
		for role, m := range cfg.Models.Roles {
			if session.ServiceRole(role) {
				v.RoleModels[role] = m
			}
		}
		if cfg.Models.Default != "" {
			v.RoleModels["default"] = cfg.Models.Default
		}
		model = cfg.Models.Default
	}
	v.Efforts = effortsFor(model)
	return v
}

// needsKey reports whether provider takes a key and none is held, so that its models (a public catalogue lists them all the same)
// are not offered for a session that could not use them. seen caches the answer per provider; a provider left out is marked true.
func (s *service) needsKey(cfg *config.Config, provider string, seen map[string]bool) bool {
	if v, ok := seen[provider]; ok {
		return v
	}
	missing := false
	if cfg != nil && provider != "" {
		if p, ok := session.LookupProvider(cfg, provider); ok && p.Auth != config.AuthChatGPTPlan {
			if _, env, _ := session.ProviderInfo(cfg, provider); env != "" {
				missing = !catalog.StatusOf(s.o.Home, catalog.KeyProvider{Name: provider, Env: env}).Present
			}
		}
	}
	seen[provider] = missing
	return missing
}

// sortedKeys returns the keys of m in order.
func sortedKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// firstNonEmpty returns a when it is not empty, else b.
func firstNonEmpty(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// effortsFor lists the effort levels the page offers for a model: "default" and the levels the model is known to accept
// (provider.ModelEfforts), or every level when that is not known (the harness then maps a level to the closest the endpoint takes).
func effortsFor(ref string) []string {
	_, id, ok := config.SplitModelRef(ref)
	if !ok {
		id = ref
	}
	if lv, known := provider.ModelEfforts(id); known {
		return append([]string{"default"}, lv...)
	}
	return append([]string(nil), effortLevels...)
}

// cleanError is an error of a catalogue or a server as one line the page can show: credentials withheld, control characters removed,
// at most 300 characters.
func cleanError(err error) string {
	if err == nil {
		return ""
	}
	return provider.SanitizeText(config.ScrubText(err.Error()), 300)
}

// favReply is the answer of POST /api/models/fav: the model, its state now and the favourites.
type favReply struct {
	OK   bool     `json:"ok"`
	Ref  string   `json:"ref"`
	On   bool     `json:"on"`
	Favs []string `json:"favs"`
	// Note says that the change rewrote the configuration file without the comments it had.
	Note string `json:"note,omitempty"`
}

// handleFav is POST /api/models/fav: star (on) or unstar a model in the user's configuration. Repeating a request changes nothing.
func (s *service) handleFav(w http.ResponseWriter, r *http.Request) {
	var req wire.FavRequest
	if !web.DecodeJSON(w, r, &req) {
		return
	}
	if _, _, ok := config.SplitModelRef(req.Ref); !ok || len(req.Ref) > 300 {
		web.WriteError(w, fail(http.StatusBadRequest, "bad_request", "a model is named provider/model (see the catalogue)"))
		return
	}
	note := s.commentsNote()
	favs, err := catalog.SetFavorite(s.o.Home, req.Ref, req.On)
	if err != nil {
		web.Logf(r, "favourites not saved")
		web.WriteError(w, fail(http.StatusUnprocessableEntity, "rejected", "your configuration file could not be changed (it does not load: see `sleipnir config`)"))
		return
	}
	if favs == nil {
		favs = []string{}
	}
	if s.commentsNote() != "" {
		note = "" // nothing was written: the comments are still there
	}
	reply(w, favReply{OK: true, Ref: req.Ref, On: req.On, Favs: favs, Note: note}, nil)
}
