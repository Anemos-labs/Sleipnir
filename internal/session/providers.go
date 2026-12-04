package session

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/anemos-labs/sleipnir/internal/chatgptauth"
	"github.com/anemos-labs/sleipnir/internal/config"
	"github.com/anemos-labs/sleipnir/internal/core"
	"github.com/anemos-labs/sleipnir/internal/cost"
	"github.com/anemos-labs/sleipnir/internal/events"
	"github.com/anemos-labs/sleipnir/internal/provider"
	"github.com/anemos-labs/sleipnir/internal/provider/anthropic"
	"github.com/anemos-labs/sleipnir/internal/provider/gateway"
	"github.com/anemos-labs/sleipnir/internal/provider/openaichat"
	"github.com/anemos-labs/sleipnir/internal/provider/openairesp"
)

// ErrNoModel is what ResolveModel returns when nothing names a model: no flag, no configuration, no SLEIPNIR_MODEL. The chat answers it
// by asking the provider which models it has (the harness knows no model names: they change too often).
var ErrNoModel = errors.New("no model configured")

// ModelRef names a model on a provider.
type ModelRef struct{ Provider, Model string }

// String formats a model reference as provider/model.
func (m ModelRef) String() string { return m.Provider + "/" + m.Model }

// builtinProviders are the endpoints Sleipnir knows without configuration. Each
// is used only when its key variable is set.
var builtinProviders = map[string]config.Provider{
	// A ChatGPT plan, signed in with `sleipnir login chatgpt` (OpenAI's "Sign in with ChatGPT"): no key, the Responses API, billed to the plan.
	"chatgpt": {Dialect: config.DialectOpenAIResponses, Auth: config.AuthChatGPTPlan, BaseURL: chatgptauth.Resource},
	"heimdallm": {
		Dialect: config.DialectOpenAIChat, BaseURL: "https://api-staging.heimdallm.com/api/v1", APIKeyEnv: "HEIMDALLM_API_KEY",
		// Heimdallm pins a conversation to the engine that served it when it is told
		// the conversation id; prompt_cache_key carries the same id.
		Options: map[string]any{"session_header": true, "cache_key_body": true},
		Headers: map[string]string{"X-Title": "Sleipnir"},
		// the model a new user's picker starts on (the provider's catalogue decides whether it is offered at all)
		SuggestedModel: "meta-models/muse-spark",
	},
	"openrouter": {
		Dialect: config.DialectOpenAIChat, BaseURL: "https://openrouter.ai/api/v1", APIKeyEnv: "OPENROUTER_API_KEY",
		Options: map[string]any{"session_header": true},
		Headers: map[string]string{"X-Title": "Sleipnir"},
	},
	// The OpenCode Go plan. Its endpoint asks for a stable session id per conversation in x-opencode-session
	// and answers a request without one with 400; the key is the one `opencode` (OpenCode Zen) uses.
	"opencode-go": {
		Dialect: config.DialectOpenAIChat, BaseURL: "https://opencode.ai/zen/go/v1", APIKeyEnv: "OPENCODE_API_KEY",
		Options: map[string]any{"session_header_name": "x-opencode-session"},
	},
	"openai": {
		Dialect: config.DialectOpenAIChat, BaseURL: "https://api.openai.com/v1", APIKeyEnv: "OPENAI_API_KEY",
		Options: map[string]any{"cache_key_body": true},
	},
	"anthropic": {
		Dialect: config.DialectAnthropic, BaseURL: "https://api.anthropic.com", APIKeyEnv: "ANTHROPIC_API_KEY",
	},
}

// hostedOpenWeights are hosts of open-weight models that speak chat completions: a base URL and a key
// variable each, nothing else to know. They are built in so `together/<model>` works with only the key set.
var hostedOpenWeights = map[string][2]string{
	"together":  {"https://api.together.xyz/v1", "TOGETHER_API_KEY"},
	"fireworks": {"https://api.fireworks.ai/inference/v1", "FIREWORKS_API_KEY"},
	"groq":      {"https://api.groq.com/openai/v1", "GROQ_API_KEY"},
	"cerebras":  {"https://api.cerebras.ai/v1", "CEREBRAS_API_KEY"},
	"deepinfra": {"https://api.deepinfra.com/v1/openai", "DEEPINFRA_API_KEY"},
	"mistral":   {"https://api.mistral.ai/v1", "MISTRAL_API_KEY"},
	"gemini":    {"https://generativelanguage.googleapis.com/v1beta/openai", "GEMINI_API_KEY"},
	"xai":       {"https://api.x.ai/v1", "XAI_API_KEY"},
	"deepseek":  {"https://api.deepseek.com/v1", "DEEPSEEK_API_KEY"},
	// Hugging Face's router: one key, the open-weight models of many hosts (a model id is org/name, so a marketplace's id and its own do not clash).
	"huggingface": {"https://router.huggingface.co/v1", "HF_TOKEN"},
	// More hosts of open-weight models. Each base URL answered `GET /models` on 2026-10-02 (a catalogue, or the 401 that says a key is needed).
	"sambanova":    {"https://api.sambanova.ai/v1", "SAMBANOVA_API_KEY"},
	"hyperbolic":   {"https://api.hyperbolic.xyz/v1", "HYPERBOLIC_API_KEY"},
	"nebius":       {"https://api.tokenfactory.nebius.com/v1", "NEBIUS_API_KEY"},
	"novita":       {"https://api.novita.ai/openai/v1", "NOVITA_API_KEY"},
	"nvidia":       {"https://integrate.api.nvidia.com/v1", "NVIDIA_API_KEY"},
	"parasail":     {"https://api.parasail.io/v1", "PARASAIL_API_KEY"},
	"baseten":      {"https://inference.baseten.co/v1", "BASETEN_API_KEY"},
	"chutes":       {"https://llm.chutes.ai/v1", "CHUTES_API_KEY"},
	"siliconflow":  {"https://api.siliconflow.com/v1", "SILICONFLOW_API_KEY"},
	"ollama-cloud": {"https://ollama.com/v1", "OLLAMA_API_KEY"},
	"opencode":     {"https://opencode.ai/zen/v1", "OPENCODE_API_KEY"},
	// The labs' own APIs of open-weight families (Kimi, GLM, MiniMax, Qwen) and Cohere's compatibility route.
	"moonshot":  {"https://api.moonshot.ai/v1", "MOONSHOT_API_KEY"},
	"zai":       {"https://api.z.ai/api/paas/v4", "ZAI_API_KEY"},
	"minimax":   {"https://api.minimax.io/v1", "MINIMAX_API_KEY"},
	"dashscope": {"https://dashscope-intl.aliyuncs.com/compatible-mode/v1", "DASHSCOPE_API_KEY"},
	"cohere":    {"https://api.cohere.ai/compatibility/v1", "COHERE_API_KEY"},
}

// localServers run on this machine and need no key: `ollama/qwen3:8b` is enough. They are never picked
// as the default provider for a bare model id (nothing says one is running); name them.
var localServers = map[string]string{
	"ollama":   "http://localhost:11434/v1",
	"lmstudio": "http://localhost:1234/v1",
	"llamacpp": "http://localhost:8080/v1",
	"vllm":     "http://localhost:8000/v1",
	"sglang":   "http://localhost:30000/v1",
	"jan":      "http://localhost:1337/v1",
}

// init registers built-in hosted and local OpenAI-compatible provider endpoints.
func init() {
	for n, v := range hostedOpenWeights {
		builtinProviders[n] = config.Provider{Dialect: config.DialectOpenAIChat, BaseURL: v[0], APIKeyEnv: v[1]}
	}
	for n, u := range localServers {
		builtinProviders[n] = config.Provider{Dialect: config.DialectOpenAIChat, BaseURL: u}
	}
}

// providerNames lists configured and built-in providers, sorted.
func providerNames(cfg *config.Config) []string {
	set := map[string]bool{}
	for n := range builtinProviders {
		set[n] = true
	}
	if cfg != nil {
		for n := range cfg.Providers {
			set[config.CanonicalProvider(n)] = true
		}
	}
	var out []string
	for n := range set {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

// ProviderNames lists the configured and built-in providers, sorted.
func ProviderNames(cfg *config.Config) []string { return providerNames(cfg) }

// lookupProvider resolves configured and built-in providers; a configured endpoint replaces the
// built-in definition, while an entry without its own endpoint extends it. A renamed provider is found by its former
// name too (config.CanonicalProvider).
func lookupProvider(cfg *config.Config, name string) (config.Provider, bool) {
	name = config.CanonicalProvider(name)
	b, isBuiltin := builtinProviders[name]
	if cfg != nil {
		if p, ok := cfg.ProviderEntry(name); ok {
			if isBuiltin && p.BaseURL == "" {
				// An entry that names no endpoint of its own only tunes the built-in
				// provider (options, a header, an allowance such as allow_hosts): it
				// extends it instead of replacing it with a provider that has nowhere
				// to send requests. An entry with its own base_url defines the
				// provider outright and inherits nothing, in particular not the
				// built-in key variable: a key issued for one host is not sent to
				// another because a configuration forgot to say otherwise.
				p = extendBuiltin(b, p)
			}
			return p, true
		}
	}
	return b, isBuiltin
}

// extendBuiltin lays a configured entry over the built-in provider it names.
func extendBuiltin(b, p config.Provider) config.Provider {
	p.BaseURL = b.BaseURL
	if p.Dialect == "" {
		p.Dialect = b.Dialect
	}
	if p.APIKeyEnv == "" {
		p.APIKeyEnv = b.APIKeyEnv
	}
	if p.Auth == "" {
		p.Auth = b.Auth
	}
	if p.SuggestedModel == "" {
		p.SuggestedModel = b.SuggestedModel
	}
	p.Headers = mergeMaps(b.Headers, p.Headers)
	p.Options = mergeMaps(b.Options, p.Options)
	return p
}

// mergeMaps returns base overlaid with over, as a new map (nil when both are empty).
func mergeMaps[V any](base, over map[string]V) map[string]V {
	if len(base)+len(over) == 0 {
		return nil
	}
	out := make(map[string]V, len(base)+len(over))
	for k, v := range base {
		out[k] = v
	}
	for k, v := range over {
		out[k] = v
	}
	return out
}

// ResolveModel turns a user-supplied model string into a provider and model id.
// The forms are "provider/model", a bare model id (routed to the default
// provider, which is how marketplace ids such as "deepseek/deepseek-v4.1-flash"
// work), or empty (the configured default).
func ResolveModel(cfg *config.Config, ref string) (ModelRef, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" && cfg != nil {
		ref = strings.TrimSpace(cfg.Models.Default)
	}
	// A model id is printed in banners and reports: one a project's file chose must not carry terminal controls or
	// invisible characters, and no model's id holds any.
	if strings.IndexFunc(ref, func(r rune) bool { return unicode.IsControl(r) || unicode.Is(unicode.Cf, r) }) >= 0 {
		return ModelRef{}, fmt.Errorf("the model %q holds a control or invisible character", ref)
	}
	if ref == "" {
		return ModelRef{}, fmt.Errorf("%w. Recommended start: run `sleipnir login` (Heimdallm is the recommended provider), then `sleipnir`, which asks the provider which models it has.\nOr pass --model provider/model, set SLEIPNIR_MODEL, or write a model into your config with `sleipnir init --user --model provider/model`", ErrNoModel)
	}
	if i := strings.IndexByte(ref, '/'); i > 0 {
		if p, ok := lookupProvider(cfg, ref[:i]); ok {
			if n := config.CanonicalProvider(ref[:i]); n != ref[:i] { // a renamed provider's former name
				ref, i = n+ref[i:], len(n)
			}
			// "anthropic/claude-x" is also a marketplace id: with no key for that provider and a
			// default provider that has one, the whole string is the marketplace's model id.
			if d, derr := defaultProvider(cfg); derr == nil && d != ref[:i] && (ref[:i] == "anthropic" || ref[:i] == "openai" || ref[:i] == "deepseek") && p.APIKey() == "" {
				return ModelRef{Provider: d, Model: ref}, nil
			}
			return ModelRef{Provider: ref[:i], Model: ref[i+1:]}, nil
		}
	}
	p, err := defaultProvider(cfg)
	if err != nil {
		return ModelRef{}, err
	}
	return ModelRef{Provider: p, Model: ref}, nil
}

// SuggestedModel is the first of refs (provider/model references, in the order a picker shows them) that its provider suggests
// (config.Provider.SuggestedModel: the model id, or its start), or "" when none is.
func SuggestedModel(cfg *config.Config, refs []string) string {
	for _, ref := range refs {
		prov, id, ok := config.SplitModelRef(ref)
		if !ok {
			continue
		}
		if p, ok := lookupProvider(cfg, prov); ok && p.SuggestedModel != "" && strings.HasPrefix(id, p.SuggestedModel) {
			return ref
		}
	}
	return ""
}

// LookupProvider returns a configured or built-in provider by name.
func LookupProvider(cfg *config.Config, name string) (config.Provider, bool) {
	return lookupProvider(cfg, name)
}

// ProviderInfo returns a provider's base URL and API-key variable, from the
// configuration or the built-ins, with the <NAME>_BASE_URL override applied where
// BuildProvider would honour it. An override that would carry the provider's key to
// a host it is not known to use (see provider.CheckEndpoint) is ignored here and
// refused, with an explanation, by BuildProvider: callers such as the RL policy
// setup turn this URL into a client that sends the key, so it must not be the
// attacker's.
func ProviderInfo(cfg *config.Config, name string) (baseURL, keyEnv string, ok bool) {
	p, ok := lookupProvider(cfg, name)
	if !ok {
		return "", "", false
	}
	base := p.BaseURL
	if env := envBaseURL(name); env != "" {
		if _, err := endpointOf(name, p, p.APIKey()); err == nil {
			base = env
		}
	}
	return base, p.APIKeyEnv, true
}

// envBaseURLVar is the environment variable that overrides a provider's base URL.
func envBaseURLVar(name string) string {
	return strings.ToUpper(strings.ReplaceAll(name, "-", "_")) + "_BASE_URL"
}

// envBaseURL reads and trims the provider-specific base URL environment override.
func envBaseURL(name string) string { return strings.TrimSpace(os.Getenv(envBaseURLVar(name))) }

// endpointOf resolves where provider name's requests go and checks that its API key
// (key, "" when none is sent) may be sent there. The base URL is the provider's
// configured one unless <NAME>_BASE_URL overrides it; an override from the
// environment, and a URL that a project file supplied, may not carry the key to a
// host the provider is not known to use unless the user's own configuration lists
// it (allow_hosts), and a key never travels over plain http to another machine
// unless the user allowed that too (allow_insecure_http). The returned error says
// what was refused and how to allow it deliberately.
func endpointOf(name string, p config.Provider, key string) (string, error) {
	base, src := p.BaseURL, provider.SourceConfigured
	if p.BaseURLFromProject {
		src = provider.SourceProject
	}
	if env := envBaseURL(name); env != "" {
		base, src = env, provider.SourceEnv
	}
	if base == "" {
		return "", fmt.Errorf("provider %q has no base_url", name)
	}
	ep := provider.Endpoint{
		Name: name, BaseURL: base, Source: src, EnvVar: envBaseURLVar(name),
		Anchors: trustedBaseURLs(name, p), AllowHosts: p.AllowHosts, AllowInsecureHTTP: p.AllowInsecureHTTP,
		// A header such as Authorization or X-Api-Key goes wherever the key goes.
		CredentialHeaders: provider.CredentialHeaders(p.Headers),
	}
	if key != "" {
		ep.KeyEnv = p.APIKeyEnv
	}
	if err := provider.CheckEndpoint(ep); err != nil {
		return "", err
	}
	return base, nil
}

// trustedBaseURLs are the base URLs a provider may always use: the compiled-in
// default of a built-in provider of that name, and the URL the user's own
// configuration (or the code that built the provider) gives it. A URL that came
// from a project file is not among them.
func trustedBaseURLs(name string, p config.Provider) []string {
	var out []string
	if b, ok := builtinProviders[config.CanonicalProvider(name)]; ok && b.BaseURL != "" {
		out = append(out, b.BaseURL)
	}
	if p.BaseURL != "" && !p.BaseURLFromProject {
		out = append(out, p.BaseURL)
	}
	return out
}

// DefaultProvider is the provider a bare model id is sent to.
func DefaultProvider(cfg *config.Config) (string, error) { return defaultProvider(cfg) }

// defaultProvider picks the provider a bare model id is sent to: the only
// configured one, else the first built-in whose key is set (the usual ones in a
// fixed order, then any other by name), else a ChatGPT plan that is signed in.
func defaultProvider(cfg *config.Config) (string, error) {
	if cfg != nil && len(cfg.Providers) == 1 {
		for n := range cfg.Providers {
			return config.CanonicalProvider(n), nil
		}
	}
	for _, n := range []string{"heimdallm", "openrouter", "openai", "anthropic", "together", "fireworks", "groq", "cerebras", "deepinfra", "mistral", "gemini", "xai", "deepseek", "huggingface"} {
		if p, ok := lookupProvider(cfg, n); ok && ProviderReady(p) {
			return n, nil
		}
	}
	for _, n := range providerNames(cfg) { // any other that takes a key and has one, in alphabetical order
		if p, ok := lookupProvider(cfg, n); ok && p.APIKeyEnv != "" && ProviderReady(p) {
			return n, nil
		}
	}
	if p, ok := lookupProvider(cfg, "chatgpt"); ok && ProviderReady(p) { // a plan is the last resort: a key someone set says more
		return "chatgpt", nil
	}
	return "", fmt.Errorf("no provider has a key: run `sleipnir login` (Heimdallm is the recommended provider), or set HEIMDALLM_API_KEY or the key of another provider (OPENROUTER_API_KEY, OPENAI_API_KEY, ANTHROPIC_API_KEY, ...), name a local server (ollama/<model>), or define a provider under \"providers\" in your config")
}

// ProviderReady says whether a provider can be used now: its key is set, or (a ChatGPT plan) there is a sign-in on this machine.
func ProviderReady(p config.Provider) bool {
	if p.Auth == config.AuthChatGPTPlan {
		return chatgptauth.Connected(chatgptPath())
	}
	return p.APIKey() != ""
}

// chatgptPath is where this machine's ChatGPT sign-in is kept.
func chatgptPath() string {
	home, _ := os.UserHomeDir()
	return chatgptauth.Path(home)
}

// ProviderOptions are per-session knobs for building a client.
type ProviderOptions struct {
	// CaptureTokens marks the endpoint as able to return token ids and logprobs
	// (a self-hosted vLLM/SGLang-style policy server). RL rollouts set it.
	CaptureTokens bool
	HTTPClient    *http.Client
	OnHeaders     func(http.Header)
	// Media resolves the blob references of image blocks (a screenshot an agent read, an MCP tool's picture) to their
	// bytes, so that every wire format sends the image itself. A session sets it to its blob store (BlobMedia).
	Media core.MediaFunc
}

// BlobMedia resolves an image block's blob reference from blobs, refusing an image larger than any provider takes.
func BlobMedia(blobs events.Blobs) core.MediaFunc {
	if blobs == nil {
		return nil
	}
	return func(ref, _ string) ([]byte, error) { return blobs.GetMax(core.Hash(ref), core.MaxInlineImageBytes) }
}

// optBool reads a boolean option, returning false for absent keys or other value types.
func optBool(m map[string]any, k string) bool {
	b, _ := m[k].(bool)
	return b
}

// optString reads a string option, returning empty for absent keys or other value types.
func optString(m map[string]any, k string) string {
	s, _ := m[k].(string)
	return s
}

// optInt accepts int and float64 options, truncating fractional values, and returns zero for other
// types.
func optInt(m map[string]any, k string) int {
	switch v := m[k].(type) {
	case float64:
		return int(v)
	case int:
		return v
	}
	return 0
}

// optSeconds reads a whole number of seconds from provider options as a duration:
// 0 (unset) unless it is positive, and at most a day.
func optSeconds(m map[string]any, k string) time.Duration {
	f, _ := m[k].(float64)
	if i, ok := m[k].(int); ok {
		f = float64(i)
	}
	if !(f > 0) {
		return 0
	}
	return time.Duration(min(f, 86400)) * time.Second
}

// optStrings reads a string slice option or filters strings from a mixed slice; a stored string
// slice is returned without copying.
func optStrings(m map[string]any, k string) []string {
	var out []string
	switch v := m[k].(type) {
	case []any:
		for _, x := range v {
			if s, ok := x.(string); ok {
				out = append(out, s)
			}
		}
	case []string:
		out = v
	}
	return out
}

// buildChat constructs an OpenAI-style chat-completions client.
func buildChat(ref ModelRef, p config.Provider, base, key string, o ProviderOptions) provider.Provider {
	oo := openaichat.Options{
		SessionHeader:        optBool(p.Options, "session_header"),
		SessionHeaderName:    optString(p.Options, "session_header_name"),
		CacheKeyBody:         optBool(p.Options, "cache_key_body"),
		SystemRole:           optString(p.Options, "system_role"),
		MaxTokensField:       optString(p.Options, "max_tokens_field"),
		ReasoningEffortField: optString(p.Options, "reasoning_effort_field"),
		CacheControlParts:    optBool(p.Options, "cache_control_parts"),
		Media:                o.Media,
	}
	if _, configured := p.Options["reasoning_effort_field"]; !configured {
		// No field is sent until the user chooses an effort. An explicit empty
		// option still disables it for endpoints without this control.
		oo.ReasoningEffortField = "reasoning_effort"
	}
	oo.ExtraBody = extraBodyFor(p, ref.Model)
	client := openaichat.New(openaichat.Config{
		Name: ref.Provider, BaseURL: base, APIKey: key, Headers: p.Headers, Options: oo,
		HTTPClient: o.HTTPClient, OnHeaders: o.OnHeaders, AllowInsecureHTTP: p.AllowInsecureHTTP,
		FirstByteTimeout:  optSeconds(p.Options, "first_byte_timeout_sec"),
		StreamIdleTimeout: optSeconds(p.Options, "stream_idle_timeout_sec"),
		RequestTimeout:    optSeconds(p.Options, "request_timeout_sec"),
		Limits:            provider.StreamLimits{MaxDuration: optSeconds(p.Options, "stream_timeout_sec")},
	})
	if o.CaptureTokens || optBool(p.Options, "capture_tokens") {
		prof := client.Profile()
		prof.CaptureTokens = true
		client.SetProfile(prof)
	}
	return client
}

// planEndpoint is where a ChatGPT sign-in is sent: the provider's own address, and nowhere an environment variable or a project file
// names, because the token that goes there is the person's plan.
func planEndpoint(p config.Provider) (string, error) {
	if p.BaseURLFromProject || p.AuthFromProject {
		return "", errors.New("a project file cannot say where a ChatGPT sign-in is sent, nor choose to send it")
	}
	if p.BaseURL == "" {
		return "", errors.New("the ChatGPT provider has no base_url")
	}
	return p.BaseURL, nil
}

// buildResponses constructs a Responses-API client: OpenAI's own with a key, or with a ChatGPT plan's sign-in. Options:
//
//	reasoning_summary   "auto", "concise" or "detailed": ask for the readable summary of the reasoning (some models need the organisation verified)
//	extra_body          members merged into every request
//	first_byte_timeout_sec, stream_idle_timeout_sec, request_timeout_sec, stream_timeout_sec  as for the other dialects
func buildResponses(ref ModelRef, p config.Provider, base, key string, o ProviderOptions) (provider.Provider, error) {
	var auth openairesp.Authorizer = openairesp.StaticKey(key)
	plan := p.Auth == config.AuthChatGPTPlan
	if plan {
		st, err := chatgptauth.Open(chatgptauth.Options{Path: chatgptPath()})
		if err != nil {
			return nil, err
		}
		auth = st
	}
	oo := openairesp.Options{Plan: plan, ReasoningSummary: optString(p.Options, "reasoning_summary"), Media: o.Media}
	oo.ExtraBody = extraBodyFor(p, ref.Model)
	return openairesp.New(openairesp.Config{
		Name: ref.Provider, BaseURL: base, Auth: auth, Headers: p.Headers, Options: oo,
		HTTPClient: o.HTTPClient, OnHeaders: o.OnHeaders, AllowInsecureHTTP: p.AllowInsecureHTTP,
		FirstByteTimeout:  optSeconds(p.Options, "first_byte_timeout_sec"),
		StreamIdleTimeout: optSeconds(p.Options, "stream_idle_timeout_sec"),
		RequestTimeout:    optSeconds(p.Options, "request_timeout_sec"),
		Limits:            provider.StreamLimits{MaxDuration: optSeconds(p.Options, "stream_timeout_sec")},
	}), nil
}

// buildAnthropic constructs a Messages-API client: Anthropic itself, or a
// gateway that speaks its wire format (a marketplace's /messages route). What a
// gateway does not forward is declared in the provider's options:
//
//	auth_style             "x-api-key" (default) or "bearer"
//	cache_control          false when the gateway drops cache_control markers
//	no_turn_scoped_system  the gateway has no mid-conversation system messages
//	no_thinking_replay     the gateway cannot take thinking blocks back
//	no_zero_max_tokens     the gateway rejects max_tokens 0 (warm-ups use 1)
//	session_header_name    header that carries the routing key, if any
//	version, betas, default_max_tokens, thinking_display, thinking_budget,
//	max_breakpoints, extra_body
//
// Both dialects take first_byte_timeout_sec (how long a request may get no response
// at all; default 120, or stream_idle_timeout_sec when only that is set),
// stream_idle_timeout_sec (silence once a stream has started; default 60),
// stream_timeout_sec (the whole of one streamed response, however lively; default
// 1800: raise it for a slow self-hosted model that writes very long answers) and
// request_timeout_sec (a non-streaming call; default 600).
func buildAnthropic(ref ModelRef, p config.Provider, base, key string, o ProviderOptions) provider.Provider {
	ao := anthropic.Options{
		NoTurnScopedSystem: optBool(p.Options, "no_turn_scoped_system"),
		NoThinkingReplay:   optBool(p.Options, "no_thinking_replay"),
		NoZeroMaxTokens:    optBool(p.Options, "no_zero_max_tokens"),
		DefaultMaxTokens:   optInt(p.Options, "default_max_tokens"),
		ThinkingDisplay:    optString(p.Options, "thinking_display"),
		ThinkingBudget:     optInt(p.Options, "thinking_budget"),
		MaxBreakpoints:     optInt(p.Options, "max_breakpoints"),
		Media:              o.Media,
	}
	ao.ExtraBody = extraBodyFor(p, ref.Model)
	client := anthropic.New(anthropic.Config{
		Name: ref.Provider, BaseURL: base, APIKey: key, Headers: p.Headers, Model: ref.Model,
		AuthStyle: optString(p.Options, "auth_style"), Version: optString(p.Options, "version"),
		Betas: optStrings(p.Options, "betas"), SessionHeader: optString(p.Options, "session_header_name"),
		Options: ao, HTTPClient: o.HTTPClient, OnHeaders: o.OnHeaders, AllowInsecureHTTP: p.AllowInsecureHTTP,
		FirstByteTimeout:  optSeconds(p.Options, "first_byte_timeout_sec"),
		StreamIdleTimeout: optSeconds(p.Options, "stream_idle_timeout_sec"),
		RequestTimeout:    optSeconds(p.Options, "request_timeout_sec"),
		Limits:            provider.StreamLimits{MaxDuration: optSeconds(p.Options, "stream_timeout_sec")},
	})
	prof := client.Profile()
	if v, ok := p.Options["cache_control"].(bool); ok && !v {
		// A gateway that drops cache_control has no explicit breakpoints to plan.
		prof.Cache.MaxBreakpoints = 0
	}
	if ao.NoTurnScopedSystem {
		prof.TurnScopedSystem = false
	}
	if ao.NoThinkingReplay {
		prof.ReplayThinking = false
	}
	client.SetProfile(prof)
	return client
}

// BuildProvider constructs the client for ref together with the harness's model
// description (prices and cache behaviour, from the built-in table or a
// conservative fallback).
func BuildProvider(cfg *config.Config, ref ModelRef, o ProviderOptions) (provider.Provider, cost.Model, error) {
	p, ok := lookupProvider(cfg, ref.Provider)
	if !ok {
		return nil, cost.Model{}, fmt.Errorf("unknown provider %q (known: %s)", ref.Provider, strings.Join(providerNames(cfg), ", "))
	}
	key := p.APIKey()
	// Where the requests go, and whether the key may go there: an override from the
	// environment or a project file cannot point a key at a host the provider is not
	// known to use, and no key crosses the network unencrypted, unless the user's own
	// configuration says so. A refusal explains how to allow it; it never downgrades.
	var base string
	var err error
	if p.Auth == config.AuthChatGPTPlan {
		base, err = planEndpoint(p)
	} else {
		base, err = endpointOf(ref.Provider, p, key)
	}
	if err != nil {
		return nil, cost.Model{}, err
	}
	if p.APIKeyEnv != "" && key == "" {
		msg := fmt.Sprintf("provider %q needs %s to be set (`sleipnir login %s` keeps a key; in the chat, /login %s)", ref.Provider, p.APIKeyEnv, ref.Provider, ref.Provider)
		// A marketplace model id can start with a provider's name (openai/gpt-oss-20b on a marketplace is
		// not the OpenAI API): say how to reach it through the default provider.
		if d, err := defaultProvider(cfg); err == nil && d != ref.Provider {
			full := ref.Provider + "/" + ref.Model
			msg += fmt.Sprintf(" (if %q is a model id of your default provider %s, write it as %s/%s)", full, d, d, full)
		}
		return nil, cost.Model{}, errors.New(msg)
	}

	var client provider.Provider
	switch p.EffectiveDialect() {
	case config.DialectOpenAIChat:
		client = buildChat(ref, p, base, key, o)
	case config.DialectAnthropic:
		if o.CaptureTokens || optBool(p.Options, "capture_tokens") {
			return nil, cost.Model{}, fmt.Errorf("provider %q speaks the %s dialect, which returns no token ids or logprobs; RL capture needs a self-hosted chat-completions server (vLLM, SGLang)", ref.Provider, config.DialectAnthropic)
		}
		client = buildAnthropic(ref, p, base, key, o)
	case config.DialectOpenAIResponses:
		if o.CaptureTokens || optBool(p.Options, "capture_tokens") {
			return nil, cost.Model{}, fmt.Errorf("provider %q speaks the %s dialect, which returns no token ids or logprobs; RL capture needs a self-hosted chat-completions server (vLLM, SGLang)", ref.Provider, config.DialectOpenAIResponses)
		}
		if client, err = buildResponses(ref, p, base, key, o); err != nil {
			return nil, cost.Model{}, err
		}
	default:
		return nil, cost.Model{}, fmt.Errorf("provider %q: unknown dialect %q", ref.Provider, p.Dialect)
	}
	prof := client.Profile()

	m, ok := cost.Defaults().Lookup(ref.Model)
	if ok {
		// The table prices the model; the request names it as the reference does (a marketplace's "openai/gpt-6-luna" is not the
		// API's "gpt-6-luna").
		m.ID = ref.Model
	} else {
		m = cost.Fallback(ref.Model)
		// An unknown model on a chat endpoint gets the endpoint's own cache
		// behaviour; prices stay an estimate until the catalogue supplies them.
		m.Cache = prof.Cache
	}
	if p.Auth == config.AuthChatGPTPlan {
		// A plan is paid for by the month: the tokens bill nothing and no budget counts them. The API's list price of the same model
		// (the table's, when it knows the model) is kept to show what the usage would cost on the API.
		m = m.OnPlan(ok)
	}
	if !ok && p.APIKeyEnv == "" && localBase(base) {
		// A server on this machine (Ollama, LM Studio, llama.cpp, vLLM) costs nothing per token, and its catalogue has no price to show. The
		// window is a cautious one (Ollama serves a few thousand tokens unless told otherwise, and cuts the rest off without a word), so that
		// compaction keeps the prompt inside what the server gives, until the session learns the one it serves (describe, servedWindow) or
		// options.context_window says it.
		m.Price = cost.Price{}
		m.ContextTokens, m.WindowGuessed = localContextWindow, false // cautious on purpose: compaction keeps the prompt inside it
	}
	if n := optInt(p.Options, "context_window"); n > 0 {
		m.ContextTokens, m.WindowGuessed = n, false
	}
	if m.ContextTokens == 0 {
		m.ContextTokens, m.WindowGuessed = 200_000, true
	}
	return client, m, nil
}

// localContextWindow is the window assumed for a model on a server of this machine that does not say (tokens).
const localContextWindow = 8192

// localBase reports whether a base URL is this machine.
func localBase(base string) bool {
	u, err := url.Parse(base)
	return err == nil && provider.IsLoopbackHost(u.Hostname())
}

// catalogTTL is how long a downloaded model catalogue is trusted.
const catalogTTL = 6 * time.Hour

// EnrichModel replaces the fallback description of a model with the endpoint's
// own catalogue entry (exact prices, context window, cache behaviour) when the
// endpoint publishes one. Marketplaces serve hundreds of models the built-in
// table cannot know, and a wrong context window would either waste the window or
// overflow it before compaction starts. Failures are silent: the fallback stands
// and gateway-reported costs still make the bill exact.
func EnrichModel(ctx context.Context, cacheDir, baseURL string, m cost.Model) cost.Model {
	out, _ := enrichModel(ctx, cacheDir, baseURL, m)
	return out
}

// enrichModel is EnrichModel that also says whether the catalogue had the model.
func enrichModel(ctx context.Context, cacheDir, baseURL string, m cost.Model) (cost.Model, bool) {
	if m.Provider != "unknown" || m.Plan || !catalogueReadable(baseURL) {
		return m, false // a plan's model is billed nothing per token, whatever a catalogue says
	}
	return enrichFrom(loadCatalog(ctx, cacheDir, baseURL, m.ID), m)
}

// catalogueReadable reports whether the catalogue of baseURL may be read. It decides the
// prices a budget is computed from and the window compaction keeps to: over plain http
// it could be rewritten on the way, so it is only read over https or from this machine.
func catalogueReadable(baseURL string) bool {
	return baseURL != "" && provider.CheckKeyTransport(baseURL) == nil
}

// enrichFrom replaces the description of m with its entry in entries (exact prices and
// window, the window m had when the entry gives none); ok is false when entries have no
// entry for m, or one that knows nothing about it. An entry that gives a window and no
// prices (vLLM's, SGLang's) gives m its window only: prices a catalogue did not publish
// are not zero.
func enrichFrom(entries []gateway.Entry, m cost.Model) (cost.Model, bool) {
	e, found := findEntry(entries, m.ID)
	if !found {
		return m, false
	}
	p := e.Model.Price
	if e.Model.ContextTokens == 0 && p.InputPerM == 0 && p.OutputPerM == 0 {
		// a catalogue that lists ids only (OpenAI's own, Ollama's, LM Studio's) knows nothing about the model: what is known stands
		return m, false
	}
	if e.Unpriced {
		if e.Model.ContextTokens == 0 {
			return m, false
		}
		m.ContextTokens, m.WindowGuessed = e.Model.ContextTokens, false
		return m, true
	}
	out := e.Model // every entry has passed cost.Model.Validate (gateway.Parse, gateway.Vet)
	out.ID = m.ID
	if out.ContextTokens == 0 {
		out.ContextTokens, out.WindowGuessed = m.ContextTokens, m.WindowGuessed // no window of its own: m's stands, guess or not
	}
	return out, true
}

// findEntry is the entry of entries for model id: the one with that exact id, else the
// first whose id is the same once normalised (cost.Normalize: no vendor prefix, no
// date or version suffix).
func findEntry(entries []gateway.Entry, id string) (gateway.Entry, bool) {
	for _, e := range entries {
		if e.Model.ID == id {
			return e, true
		}
	}
	n := cost.Normalize(id)
	for _, e := range entries {
		if cost.Normalize(e.Model.ID) == n {
			return e, true
		}
	}
	return gateway.Entry{}, false
}

// keptCatalog is the copy of baseURL's catalogue kept under cacheDir, whatever its age; nil when there is none.
func keptCatalog(cacheDir, baseURL string) []gateway.Entry {
	sum := sha256.Sum256([]byte(baseURL))
	b, err := os.ReadFile(filepath.Join(cacheDir, "catalog-"+hex.EncodeToString(sum[:6])+".json"))
	var es []gateway.Entry
	if err != nil || json.Unmarshal(b, &es) != nil {
		return nil
	}
	return gateway.Vet(es)
}

// loadCatalog is the catalogue of baseURL: the copy kept under cacheDir when it is younger
// than catalogTTL and passes gateway.Vet, else a download (six seconds at most), which is
// then kept. nil when there is neither. A kept copy that does not list model id (non-empty)
// and is older than catalogRecheck is downloaded again: an endpoint whose list left a model
// out for a moment, or that added one since, kept it described as an unknown model (a 200k
// window guessed, a 16000-token output limit, estimated prices) for the six hours the copy
// was trusted. An expired copy that passes gateway.Vet stands in for a download that fails:
// it is what the endpoint last said, and better than the fallback's guesses.
func loadCatalog(ctx context.Context, cacheDir, baseURL, id string) []gateway.Entry {
	var path string
	var kept []gateway.Entry
	if cacheDir != "" {
		sum := sha256.Sum256([]byte(baseURL))
		path = filepath.Join(cacheDir, "catalog-"+hex.EncodeToString(sum[:6])+".json")
		if st, err := os.Stat(path); err == nil {
			if b, err := os.ReadFile(path); err == nil {
				var es []gateway.Entry
				// The copy on disk is not trusted more than the network: the same
				// checks apply, so an edited file cannot smuggle in a price that a
				// download could not.
				if json.Unmarshal(b, &es) == nil {
					if es = gateway.Vet(es); len(es) > 0 {
						age := time.Since(st.ModTime())
						_, listed := findEntry(es, id)
						if age < catalogTTL && (id == "" || listed || age < catalogRecheck) || recheckedLately(path) {
							return es
						}
						// An expired copy is still what the endpoint last said: when it cannot be downloaded again, its
						// windows and output limits are better than the fallback's guesses (a 200k window, 16000 tokens out).
						kept = es
					}
				}
			}
		}
	}
	fctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	es, err := gateway.Fetch(fctx, nil, baseURL)
	if err != nil || len(es) == 0 {
		if kept != nil {
			catalogRechecks.Store(path, time.Now()) // the kept copy keeps its age: only the next recheck waits
		}
		return kept
	}
	if path != "" {
		if b, err := json.Marshal(es); err == nil {
			_ = os.MkdirAll(cacheDir, 0o700)
			_ = os.WriteFile(path, b, 0o600)
		}
	}
	return es
}

// catalogRecheck is how old a kept catalogue must be before a model it does not list makes it be downloaded again: the
// models of one session start are looked up within seconds of each other, and one download answers them all.
const catalogRecheck = time.Minute

// catalogRechecks holds, by kept catalogue path, when downloading it again for a model it does not list last failed. Until
// catalogRecheck has passed since then, the kept copy is used as it is: each model it does not list would otherwise wait out
// another six-second download from an endpoint that is down.
var catalogRechecks sync.Map

// recheckedLately reports whether a download of the catalogue kept at path failed within catalogRecheck.
func recheckedLately(path string) bool {
	at, ok := catalogRechecks.Load(path)
	return ok && time.Since(at.(time.Time)) < catalogRecheck
}

// extraBodyFor is what a request for model is given beside the adapter's own members: the provider's extra_body, with the members
// of model_extra_body[model] put over it (one gateway, a routing preference for one of its models: Heimdallm's provider.only for
// minimaxai/minimax-m3, while deepseek keeps the default routing). nil when there is neither.
func extraBodyFor(p config.Provider, model string) map[string]any {
	base, _ := p.Options["extra_body"].(map[string]any)
	per, _ := p.Options["model_extra_body"].(map[string]any)
	over, _ := per[model].(map[string]any)
	if len(over) == 0 {
		return base
	}
	out := make(map[string]any, len(base)+len(over))
	for k, v := range base {
		out[k] = v
	}
	for k, v := range over {
		out[k] = v
	}
	return out
}
